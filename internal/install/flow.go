package install

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"time"

	"ds-panel/internal/adminpath"
	"ds-panel/internal/domains"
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
	Domains    *domains.Manager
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
	binding              *domains.InstallBinding
	verified             bool
	adminPath            string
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
	f.draft.binding.Close()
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
			f.draft.binding.Close()
			f.draft = draft{}
		}
	})
	return ref, nil
}

func (f *Flow) BindDomain(ctx context.Context, session, csrf, ref, raw string) (string, error) {
	if !f.mu.TryLock() {
		return "", conflict
	}
	defer f.mu.Unlock()
	claim, _, err := f.permit(session, csrf)
	d := &f.draft
	if err != nil || d.claim != claim || ref != d.ref {
		return "", conflict
	}
	d.review = Review{}
	d.verified = false
	host, _, err := domains.NormalizeHost(raw)
	if err != nil {
		return "", ErrInput("bad_domain")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var reason string
	d.binding, reason = f.Domains.BindInstall(ctx, host, d.binding)
	if reason != "" {
		return "", ErrInput(reason)
	}
	if _, _, err = f.permit(session, csrf); err != nil {
		d.binding.Close()
		d.binding = nil
		return "", conflict
	}
	d.verified = true
	return d.binding.Origin(), nil
}

func (f *Flow) CheckAdminPath(session, csrf, ref, raw string) (string, error) {
	if !f.mu.TryLock() {
		return "", conflict
	}
	defer f.mu.Unlock()
	claim, _, err := f.permit(session, csrf)
	d := &f.draft
	if err != nil || d.claim != claim || ref != d.ref {
		return "", conflict
	}
	if !d.verified {
		return "", ErrInput("domain_unverified")
	}
	normalized, err := adminpath.Validate(raw)
	if err != nil {
		return "", ErrInput(err.Error())
	}
	d.review = Review{}
	d.adminPath = normalized
	return normalized, nil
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
	host, _, err := domains.NormalizeHost(in.Domain)
	if err != nil {
		return Review{}, ErrInput("bad_domain")
	}
	if !f.draft.verified || !f.draft.binding.ValidFor(host) {
		return Review{}, ErrInput("domain_unverified")
	}
	if in.AdminPath == "" && f.draft.adminPath != "" {
		in.AdminPath = f.draft.adminPath
	}
	settings, admin, err := in.prepare(ctx, f.Origin)
	if err != nil {
		return Review{}, err
	}
	settings.Origin = f.draft.binding.Origin()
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
	host, _, err := domains.NormalizeHost(d.review.Settings.Domain)
	if err != nil || !d.verified || !d.binding.ValidFor(host) {
		return ErrInput("domain_unverified")
	}
	if reason := d.binding.CheckDNS(ctx); reason != "" {
		return ErrInput(reason)
	}
	defer d.binding.Close()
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
			cfg = runtimeConfig{Marker{r.SiteID, newUUID(), id, now.UTC().Truncate(time.Microsecond)}, d.db.runtime, d.review.Settings, d.claim, f.Origin}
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
			if err = d.binding.Save(ctx, tx, Vault{s, r.SiteID}); err != nil {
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
