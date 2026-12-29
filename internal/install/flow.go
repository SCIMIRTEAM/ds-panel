package install

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"time"
)

const conflict = ErrInput("conflict")

var ErrOccupied = errors.New("DS-I305: unknown database contents")

// An occupied database invalidates the entire claim, not just one form.
// Only a local reissue after reviewing the target can enable a new attempt.
func (s Store) blockOccupied(claim string) error {
	return s.exclusive(func(r *record) error {
		if r.ClaimID != claim {
			return conflict
		}
		r.Blocked = true
		if s.save(*r) != nil {
			return ErrMaintenance
		}
		return ErrOccupied
	})
}

// The browser receives opaque references, never the server-side draft.
// Only the current claim can edit or submit it.
type Flow struct {
	Gate       *Gate
	Bundled    Database
	External   ExternalTarget
	Origin     string
	mu         sync.Mutex
	draft      draft
	timer      *time.Timer
	checkpoint func(string) error
}
type draft struct {
	claim, ref, identity string
	expiry               time.Time
	db                   target
	review               Review
	admin                owner
}
type Review struct {
	RequestID string   `json:"requestId"`
	Settings  Settings `json:"settings"`
}

func (f *Flow) permit(session, csrf string) (string, time.Time, error) {
	g := f.Gate
	if !g.Authorized(session, csrf) {
		return "", time.Time{}, conflict
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.csrf != csrf || !g.now().Before(g.expires) {
		return "", time.Time{}, conflict
	}
	return g.generation, g.expires, nil
}

func (f *Flow) CheckDatabase(ctx context.Context, session, csrf string, in DatabaseInput) (string, error) {
	if !f.mu.TryLock() {
		return "", conflict
	}
	defer f.mu.Unlock()
	claim, expiry, err := f.permit(session, csrf)
	if err != nil {
		return "", err
	}
	f.draft = draft{}
	db, err := f.Bundled.resolve(in, f.External)
	if err != nil {
		return "", err
	}
	id, err := db.validated(ctx, nil)
	if err == ErrInput("not_empty") {
		return "", f.Gate.Store.blockOccupied(claim)
	}
	if err != nil {
		return "", err
	}
	ref := newUUID()
	f.draft = draft{claim: claim, ref: ref, identity: id, expiry: expiry, db: db}
	if f.timer != nil {
		f.timer.Stop()
	}
	f.timer = time.AfterFunc(expiry.Sub(f.Gate.now()), func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.draft.ref == ref {
			f.draft = draft{}
		}
	})
	return ref, nil
}

func (f *Flow) Prepare(ctx context.Context, session, csrf, ref string, in SiteInput) (Review, error) {
	if !f.mu.TryLock() {
		return Review{}, conflict
	}
	defer f.mu.Unlock()
	claim, _, err := f.permit(session, csrf)
	if err != nil || f.draft.claim != claim || ref != f.draft.ref {
		return Review{}, conflict
	}
	f.draft.review = Review{}
	settings, admin, err := in.prepare(ctx, f.Origin)
	if err != nil {
		return Review{}, err
	}
	f.draft.admin = admin
	f.draft.review = Review{newUUID(), settings}
	return f.draft.review, nil
}

func (f *Flow) stopAt(stage string) error {
	if f.checkpoint != nil {
		return f.checkpoint(stage)
	}
	return nil
}

func (s Store) guarded(fn func() error) error {
	if !s.validGuard() {
		return ErrMaintenance
	}
	file, err := os.Open(s.state("bootstrap.guard"))
	if err != nil {
		return ErrMaintenance
	}
	defer file.Close()
	if tryLock(file) != nil {
		return conflict
	}
	return fn()
}

func (f *Flow) Submit(ctx context.Context, session, csrf, requestID string) error {
	if !f.mu.TryLock() {
		return conflict
	}
	defer f.mu.Unlock()
	claim, _, err := f.permit(session, csrf)
	d := f.draft
	if err != nil || claim != d.claim || requestID == "" || requestID != d.review.RequestID {
		return conflict
	}
	f.draft = draft{}
	f.timer.Stop()
	g := f.Gate
	s := g.Store
	err = s.guarded(func() error {
		r, err := s.load()
		if err != nil || r.Blocked || r.ClaimID != d.claim {
			return conflict
		}
		access, disk, atomic := dataChecks(s.Data)
		for _, check := range []Check{access, disk, atomic, s.keyCheck(), clockCheck(g.now())} {
			if check.Status == Block {
				return ErrInput("environment")
			}
		}
		var sealed []byte
		var cfg runtimeConfig
		_, err = d.db.validated(ctx, func(tx *sql.Tx, id string) error {
			current, err := s.load()
			now := g.now()
			if err != nil || current != r || id != d.identity || !now.Before(d.expiry) {
				return conflict
			}
			key, err := readPrivate(s.KeyFile)
			if err != nil || digest(key) != r.KeyDigest {
				return ErrMaintenance
			}
			defer clear(key)
			cfg = runtimeConfig{Marker{r.SiteID, newUUID(), id, now.UTC().Truncate(time.Microsecond)}, d.db.runtime, d.review.Settings, d.claim}
			sealed, err = seal(key, cfg)
			if err != nil || s.atomic(pendingFile, sealed) != nil {
				return ErrMaintenance
			}
			r.PendingID = cfg.Marker.InstallID
			if s.save(r) != nil {
				return ErrRecovery
			}
			if err = migrate(ctx, tx, cfg, d.admin, requestID); err != nil {
				return ErrRecovery
			}
			return f.stopAt("beforeCommit")
		})
		if err != nil {
			if exists(s.state(pendingFile)) {
				return ErrRecovery
			}
			return err
		}
		if f.stopAt("afterCommit") != nil {
			return ErrRecovery
		}
		return s.publish(cfg, sealed, f.stopAt)
	})
	if err == ErrInput("not_empty") {
		err = s.blockOccupied(claim)
	}
	if err == nil || errors.Is(err, ErrRecovery) {
		g.mu.Lock()
		g.csrf, g.sessionHash, g.generation = "", "", ""
		g.mu.Unlock()
	}
	return err
}
