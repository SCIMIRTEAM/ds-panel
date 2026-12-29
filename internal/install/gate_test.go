package install

import (
	"errors"
	"testing"
	"time"
)

func TestGateLifecycle(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	code, err := s.Init(now)
	if err != nil {
		t.Fatal(err)
	}
	g := NewGate(s)
	g.now = func() time.Time { return now }
	for range 3 {
		if _, _, err := g.Claim(token()); !errors.Is(err, ErrCode) {
			t.Fatal(err)
		}
	}
	if _, _, err := g.Claim(code); !errors.Is(err, ErrBackoff) {
		t.Fatal("missing backoff")
	}
	now = now.Add(2 * time.Second)
	session, csrf, err := g.Claim(code)
	if err != nil || !g.Authorized(session, csrf) || g.Authorized(session, token()) || g.Authorized("", csrf) {
		t.Fatal("invalid session binding")
	}
	restart := NewGate(s)
	if _, _, err := restart.Claim(code); err == nil || restart.Authorized(session, csrf) {
		t.Fatal("replay after restart")
	}
	code, err = s.Reissue(now)
	if err != nil || g.Authorized(session, csrf) {
		t.Fatal("reissue did not revoke session")
	}
	session, csrf, err = g.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(Lifetime)
	if g.Authorized(session, csrf) {
		t.Fatal("expired session accepted")
	}
}
