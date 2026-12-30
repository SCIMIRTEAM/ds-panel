// Package install owns bootstrap, installation, verification and local recovery.
package install

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const Lifetime = 15 * time.Minute

const (
	Closed   = "closed"
	Ready    = "ready"
	Expired  = "expired"
	Consumed = "consumed"
)

var (
	ErrClosed  = errors.New("no valid bootstrap state")
	ErrCode    = errors.New("invalid or expired installation code")
	ErrStorage = errors.New("cannot persist bootstrap state")
)

type Store struct {
	Data    string
	KeyFile string
}

type record struct {
	Blocked    bool      `json:"blocked,omitempty"`
	SiteID     string    `json:"siteId"`
	KeyDigest  string    `json:"keyDigest"`
	CodeDigest string    `json:"codeDigest"`
	Issued     time.Time `json:"issuedAt"`
	Expires    time.Time `json:"expiresAt"`
	ClaimID    string    `json:"claimId,omitempty"`
	PendingID  string    `json:"pendingId,omitempty"`
}

func (s Store) state(name string) string { return filepath.Join(s.Data, "state", name) }
func token() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func digest(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func newUUID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func directory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// Init is only called by the explicit local command. Creating state exclusively
// arbitrates simultaneous initializers. Interrupted setup fails closed.
func (s Store) Init(now time.Time) (string, error) {
	data, err := filepath.Abs(s.Data)
	if err != nil {
		return "", err
	}
	key, err := filepath.Abs(s.KeyFile)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(data, key); err == nil && filepath.IsLocal(rel) {
		return "", errors.New("root key must be outside the data directory")
	}
	if err := os.MkdirAll(data, 0700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(data)
	if err != nil || !directory(data) || len(entries) != 0 {
		return "", errors.New("initialization requires a new empty data directory")
	}
	if _, err := os.Lstat(key); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("root key already exists or is inaccessible")
	}
	if err := os.MkdirAll(filepath.Dir(key), 0700); err != nil {
		return "", err
	}
	if err := os.Mkdir(s.state(""), 0700); err != nil {
		return "", err
	}
	if err := protectDirectory(s.state("")); err != nil {
		return "", err
	}
	var secret [32]byte
	rand.Read(secret[:])
	if err := writeNew(key, secret[:]); err != nil {
		return "", err
	}
	if err := syncDir(filepath.Dir(key)); err != nil {
		return "", err
	}
	if err := writeNew(s.state("bootstrap.guard"), nil); err != nil {
		return "", err
	}
	return s.issue(record{SiteID: newUUID(), KeyDigest: digest(secret[:])}, now)
}

func writeNew(path string, value []byte) error {
	f, err := createPrivate(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(value); err != nil {
		return err
	}
	return f.Sync()
}

func (s Store) issue(r record, now time.Time) (string, error) {
	code := token()
	r.Blocked = false
	r.CodeDigest = digest([]byte(code))
	r.Issued = now.UTC()
	r.Expires = r.Issued.Add(Lifetime)
	r.ClaimID = ""
	if err := s.save(r); err != nil {
		return "", err
	}
	return code, nil
}

func (s Store) save(r record) error {
	bytes, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.atomic("bootstrap.json", bytes)
}

func validDigest(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == sha256.Size
}

func (s Store) validGuard() bool {
	path := s.state("bootstrap.guard")
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && private(path, info)
}

func (s Store) load() (record, error) {
	var r record
	if s.Data == "" || !directory(s.Data) || !directory(s.state("")) || !s.validGuard() {
		return r, ErrClosed
	}
	if s.evidence() {
		return r, ErrClosed
	}
	r, err := s.bootstrap()
	if r.PendingID != "" {
		return r, ErrClosed
	}
	return r, err
}

func (s Store) bootstrap() (record, error) {
	var r record
	b, err := readPrivate(s.state("bootstrap.json"))
	if err != nil || json.Unmarshal(b, &r) != nil || !uuidPattern.MatchString(r.SiteID) || !validDigest(r.KeyDigest) ||
		r.Issued.IsZero() || !r.Expires.Equal(r.Issued.Add(Lifetime)) {
		return r, ErrClosed
	}
	// Exactly one of the two states must be present. A partially written or
	// inconsistent record never grants access or permits a local reissue.
	pending := validDigest(r.CodeDigest) && r.ClaimID == ""
	consumed := uuidPattern.MatchString(r.ClaimID) && r.CodeDigest == ""
	if !consumed && (!pending || r.Blocked) {
		return r, ErrClosed
	}
	return r, nil
}

func readPrivate(path string) ([]byte, error) { return readLimited(path, 4096) }
func readLimited(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !private(path, info) {
		return nil, ErrClosed
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, info) || opened.Size() > limit {
		return nil, ErrClosed
	}
	return io.ReadAll(io.LimitReader(f, limit+1))
}

func (r record) phase(now time.Time) string {
	if r.Blocked {
		return Closed
	}
	if r.ClaimID != "" {
		return Consumed
	}
	if now.Before(r.Issued) || !now.Before(r.Expires) {
		return Expired
	}
	return Ready
}

func (s Store) Phase(now time.Time) string {
	r, err := s.load()
	if err != nil {
		return Closed
	}
	return r.phase(now)
}

// Installed reports whether installation evidence files exist locally.
func (s Store) Installed() bool {
	return s.evidence()
}

// The guard's inode stays fixed across atomic replacements of bootstrap.json.
// The OS releases the lock on close, including on process exit.
func (s Store) exclusive(fn func(*record) error) error {
	if !s.validGuard() {
		return ErrClosed
	}
	f, err := os.Open(s.state("bootstrap.guard"))
	if err != nil {
		return ErrClosed
	}
	defer f.Close()
	if err := lock(f); err != nil {
		return ErrStorage
	}
	r, err := s.load()
	if err != nil {
		return err
	}
	return fn(&r)
}

func (s Store) Reissue(now time.Time) (string, error) {
	var code string
	err := s.exclusive(func(r *record) error {
		key, err := readPrivate(s.KeyFile)
		if err != nil || digest(key) != r.KeyDigest {
			return ErrMaintenance
		}
		code, err = s.issue(*r, now)
		return err
	})
	return code, err
}

func (s Store) consume(code string, clock func() time.Time) (string, error) {
	var generation string
	err := s.exclusive(func(r *record) error {
		match := subtle.ConstantTimeCompare([]byte(r.CodeDigest), []byte(digest([]byte(code))))
		if match != 1 || r.phase(clock()) != Ready {
			return ErrCode
		}
		// Remove the verifier before granting a session. The claim identifier
		// binds that session to this consumption, and cannot redeem the code.
		r.CodeDigest = ""
		r.ClaimID = newUUID()
		if err := s.save(*r); err != nil {
			return ErrStorage
		}
		generation = r.ClaimID
		return nil
	})
	return generation, err
}
