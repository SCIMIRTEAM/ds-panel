package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testStore(t *testing.T) Store {
	t.Helper()
	base := t.TempDir()
	return Store{Data: filepath.Join(base, "data"), KeyFile: filepath.Join(base, "keys", "root.key")}
}

func TestExplicitInit(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	if s.Phase(now) != Closed {
		t.Fatal("opened without init")
	}
	if _, err := s.Reissue(now); !errors.Is(err, ErrClosed) {
		t.Fatal("created missing state")
	}
	if _, err := os.Stat(s.Data); !os.IsNotExist(err) {
		t.Fatal("created data directory")
	}
	code, err := s.Init(now)
	if err != nil || len(code) != 43 {
		t.Fatalf("init: %v", err)
	}
	if _, err := s.Init(now); err == nil {
		t.Fatal("accepted second initialization")
	}
	r, err := s.load()
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(r.SiteID) {
		t.Fatal("invalid state")
	}
	if r.CodeDigest != digest([]byte(code)) || r.Expires.Sub(r.Issued) != 15*time.Minute {
		t.Fatal("invalid issuance")
	}
	key, err := readPrivate(s.KeyFile)
	if err != nil || len(key) != 32 || digest(key) != r.KeyDigest {
		t.Fatal("invalid root key")
	}
	if err := filepath.WalkDir(s.Data, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := readPrivate(path)
		if bytes.Contains(b, []byte(code)) || bytes.Contains(b, key) {
			t.Error("plaintext secret in data directory")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if s.Phase(now.Add(15*time.Minute)) != Expired {
		t.Fatal("expiry boundary")
	}
	if _, err := s.consume(code, func() time.Time { return now.Add(15 * time.Minute) }); !errors.Is(err, ErrCode) {
		t.Fatal("accepted expired code")
	}
	next, err := s.Reissue(now.Add(time.Hour))
	current, _ := s.load()
	if err != nil || next == code || current.SiteID != r.SiteID || current.KeyDigest != r.KeyDigest {
		t.Fatal("reissue changed identity")
	}
	if _, err := s.consume(code, func() time.Time { return now.Add(time.Hour) }); !errors.Is(err, ErrCode) {
		t.Fatal("accepted old code")
	}
}

func TestRefuseExistingOrDamagedData(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	if err := os.MkdirAll(s.state(""), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Init(now); err == nil {
		t.Fatal("accepted nonempty directory")
	}
	s = testStore(t)
	if _, err := s.Init(now); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.state("install.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reissue(now); err == nil || s.Phase(now) != Closed {
		t.Fatal("opened marked installation")
	}
	if err := os.Remove(s.state("install.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.state("bootstrap.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reissue(now); err == nil || s.Phase(now) != Closed {
		t.Fatal("opened corrupt state")
	}
}

func TestOneConsumerAcrossStores(t *testing.T) {
	s := testStore(t)
	code, err := s.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var wins atomic.Int32
	for range 16 {
		wg.Go(func() {
			copy := s
			if _, err := copy.consume(code, time.Now); err == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || s.Phase(time.Now()) != Consumed {
		t.Fatal("one-time consumption failed")
	}
}

func TestConsumptionErasesVerifierAndMissingGuardCloses(t *testing.T) {
	s := testStore(t)
	code, err := s.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.consume(code, time.Now); err != nil {
		t.Fatal(err)
	}
	state, err := readPrivate(s.state("bootstrap.json"))
	if err != nil || bytes.Contains(state, []byte(digest([]byte(code)))) {
		t.Fatal("redeemed verifier remains on disk")
	}
	if _, err = s.Reissue(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(s.state("bootstrap.guard")); err != nil {
		t.Fatal(err)
	}
	if s.Phase(time.Now()) != Closed {
		t.Fatal("incomplete state opened installation")
	}
	if _, err = s.Reissue(time.Now()); !errors.Is(err, ErrClosed) {
		t.Fatal("reissued from incomplete state")
	}
}
