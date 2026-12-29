package install

import (
	"crypto/subtle"
	"errors"
	"sync"
	"time"
)

var ErrBackoff = errors.New("too many unsuccessful claims")

// Gate owns the single short-lived installation session. The persisted consumed
// record prevents replay after a restart. Reissuing changes its generation.
type Gate struct {
	Store       Store
	now         func() time.Time
	mu          sync.Mutex
	failures    int
	retryAt     time.Time
	generation  string
	sessionHash string
	csrf        string
	expires     time.Time
}

func NewGate(store Store) *Gate { return &Gate{Store: store, now: time.Now} }

func (g *Gate) Claim(code string) (session, csrf string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.now().Before(g.retryAt) {
		return "", "", ErrBackoff
	}
	generation, err := g.Store.consume(code, g.now)
	if err != nil {
		if errors.Is(err, ErrCode) {
			g.failures++
			if g.failures >= 3 {
				g.retryAt = g.now().Add(time.Second << min(g.failures-3, 5))
			}
		}
		return "", "", err
	}
	g.failures = 0
	g.generation = generation
	session = token()
	g.sessionHash = digest([]byte(session))
	g.csrf = token()
	g.expires = g.now().Add(Lifetime)
	return session, g.csrf, nil
}

// Status also supports restoring the CSRF token on a same-origin page reload.
func (g *Gate) Status(session string) (phase, csrf string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, err := g.Store.load()
	if err != nil {
		return Closed, ""
	}
	now := g.now()
	phase = r.phase(now)
	if phase == Consumed && g.generation == r.CodeDigest && now.Before(g.expires) &&
		subtle.ConstantTimeCompare([]byte(digest([]byte(session))), []byte(g.sessionHash)) == 1 {
		return "checking", g.csrf
	}
	return phase, ""
}

func (g *Gate) Authorized(session, csrf string) bool {
	_, expected := g.Status(session)
	return expected != "" && subtle.ConstantTimeCompare([]byte(expected), []byte(csrf)) == 1
}
