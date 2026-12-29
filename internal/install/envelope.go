package install

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	pendingFile = "install.pending"
	configFile  = "runtime.enc"
	markerFile  = "install.lock"
)

var ErrMaintenance = errors.New("DS-I301: installation evidence incomplete or inconsistent")
var ErrRecovery = errors.New("DS-I302: authenticated pending installation required")

// The file header is authenticated with both ciphertexts. No database lookup
// or migration credential is required to unlock the runtime connection.
type envelope struct {
	Version             int
	SiteID, InstallID   string
	WrappedKey, Payload []byte
}

func (e envelope) aad(use string) []byte {
	return []byte(fmt.Sprintf("ds-panel/%s/%s/%s/v%d", e.SiteID, e.InstallID, use, e.Version))
}
func aead(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrMaintenance
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func seal(root []byte, c runtimeConfig) ([]byte, error) {
	key, err := aead(root)
	if err != nil {
		return nil, err
	}
	dek := make([]byte, 32)
	rand.Read(dek)
	defer clear(dek)
	data, err := aead(dek)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	e := envelope{Version: 1, SiteID: c.Marker.SiteID, InstallID: c.Marker.InstallID}
	e.WrappedKey = key.Seal(nil, nil, dek, e.aad("runtime-dek"))
	e.Payload = data.Seal(nil, nil, b, e.aad("runtime-config"))
	return json.Marshal(e)
}
func unseal(root, b []byte) (runtimeConfig, error) {
	var e envelope
	bad := runtimeConfig{}
	if json.Unmarshal(b, &e) != nil || e.Version != 1 || !uuidPattern.MatchString(e.SiteID) || !uuidPattern.MatchString(e.InstallID) {
		return bad, ErrMaintenance
	}
	key, err := aead(root)
	if err != nil {
		return bad, ErrMaintenance
	}
	dek, err := key.Open(nil, nil, e.WrappedKey, e.aad("runtime-dek"))
	if err != nil {
		return bad, ErrMaintenance
	}
	defer clear(dek)
	data, err := aead(dek)
	if err != nil {
		return bad, ErrMaintenance
	}
	plain, err := data.Open(nil, nil, e.Payload, e.aad("runtime-config"))
	if err != nil {
		return bad, ErrMaintenance
	}
	defer clear(plain)
	var c runtimeConfig
	if json.Unmarshal(plain, &c) != nil || c.Marker.SiteID != e.SiteID || c.Marker.InstallID != e.InstallID || !validDigest(c.Marker.DBIdentity) ||
		!uuidPattern.MatchString(c.ClaimID) || c.Settings.validate(c.Settings.Origin) != nil {
		return bad, ErrMaintenance
	}
	return c, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}
func (s Store) evidence() bool {
	return exists(s.state(markerFile)) || exists(s.state(configFile)) || exists(s.state(pendingFile)) || exists(filepath.Join(s.Data, markerFile))
}
func (s Store) atomic(name string, content []byte) error {
	path := s.state(name)
	tmp := s.state(".tmp-" + token())
	defer os.Remove(tmp)
	if err := writeNew(tmp, content); err != nil {
		return err
	}
	if err := replace(tmp, path); err != nil {
		return err
	}
	return syncDir(s.state(""))
}
