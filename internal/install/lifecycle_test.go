package install

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/testpg"
)

func reviewed(t *testing.T) (*testpg.Fixture, *Flow, string, string, string) {
	t.Helper()
	pg, db := fixture(t)
	store := testStore(t)
	code, err := store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f := &Flow{Gate: NewGate(store), Origin: "http://127.0.0.1", External: ExternalTarget{Address: pg.Address, Name: pg.Name}}
	session, csrf, request := reviewClaim(t, f, code, db)
	return pg, f, session, csrf, request
}

func reviewClaim(t *testing.T, f *Flow, code string, target target) (string, string, string) {
	t.Helper()
	session, csrf, err := f.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	m, r := target.migration, target.runtime
	cfg, _ := r.config()
	ref, err := f.CheckDatabase(t.Context(), session, csrf, DatabaseInput{Kind: "external", Host: m.Host, Port: int(cfg.Port), Name: m.Name, Schema: r.Schema, MigrationUser: m.User, MigrationPassword: m.Password, RuntimeUser: r.User, RuntimePassword: r.Password, TLS: r.TLS})
	if err != nil {
		t.Fatal(err)
	}
	password := rand.Text() + "!8xZ"
	f.Domains = acmetest.NewInstallManager(t)
	if _, err := f.BindDomain(t.Context(), session, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	review, err := f.Prepare(t.Context(), session, csrf, ref, SiteInput{Settings: Settings{Domain: acmetest.Host, Name: "Test", Origin: f.Origin, Timezone: "UTC", Currency: "USD", Mode: "demo"}, Email: "Admin@example.invalid", Password: password, Confirm: password})
	if err != nil {
		t.Fatal(err)
	}
	return session, csrf, review.RequestID
}

func TestConcurrentInstall(t *testing.T) {
	pg, f, s, c, id := reviewed(t)
	ctx := t.Context()
	store := f.Gate.Store
	dep := Deployment{Store: store, Origin: f.Origin}
	defer dep.Close()
	if err := f.Submit(ctx, s, c, newUUID()); err != conflict {
		t.Fatal("accepted different review")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { results <- f.Submit(ctx, s, c, id) })
	}
	wg.Wait()
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || (a != nil && a != conflict) || (b != nil && b != conflict) {
		t.Fatalf("results %v %v", a, b)
	}
	if f.Gate.Authorized(s, c) || f.Submit(ctx, s, c, id) == nil {
		t.Fatal("replayed")
	}
	if _, err := store.Reissue(time.Now()); err == nil {
		t.Fatal("reissued")
	}
	run, err := dep.Current(ctx)
	if err != nil || run == nil {
		t.Fatalf("runtime %v", err)
	}
	if _, err := run.DB.Exec("CREATE TABLE panel.illegal(id int)"); err == nil {
		t.Fatal("runtime has DDL")
	}
	if _, err := run.DB.Exec("UPDATE site_settings SET value='production' WHERE key='environment'"); err == nil {
		t.Fatal("mode switch")
	}
	for _, file := range []string{configFile, markerFile} {
		b, err := readLimited(store.state(file), 256<<10)
		if err != nil || bytes.Contains(b, []byte(pg.MigrationPassword)) || bytes.Contains(b, []byte(pg.RuntimePassword)) {
			t.Fatal("unsafe file")
		}
	}
	for _, path := range []string{store.state(markerFile), store.state(configFile), store.KeyFile} {
		if err := os.Rename(path, path+".bak"); err != nil {
			t.Fatal(err)
		}
		if _, err := dep.Current(ctx); err != ErrMaintenance || store.Recover(ctx) == nil || store.Phase(time.Now()) != Closed {
			t.Fatal("opened with missing evidence")
		}
		if err := os.Rename(path+".bak", path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pg.DB.Exec("UPDATE panel.installation SET install_id=gen_random_uuid()"); err != nil {
		t.Fatal(err)
	}
	if _, err := dep.Current(ctx); err != ErrMaintenance {
		t.Fatal("ignored database batch change")
	}
	if _, err := pg.DB.Exec("DELETE FROM panel.installation"); err != nil {
		t.Fatal(err)
	}
	if _, err := dep.Current(ctx); err != ErrMaintenance {
		t.Fatal("ignored missing database marker")
	}
}

func TestRecover(t *testing.T) {
	for _, stage := range []string{"beforeCommit", "afterCommit", configFile, markerFile} {
		t.Run(stage, func(t *testing.T) {
			pg, f, s, c, id := reviewed(t)
			ctx := t.Context()
			store := f.Gate.Store
			dep := Deployment{Store: store, Origin: f.Origin}
			defer dep.Close()
			originalTarget := f.draft.db
			hit := false
			f.checkpoint = func(name string) error {
				if name == stage {
					hit = true
					return errors.New("interrupted")
				}
				return nil
			}
			if err := f.Submit(ctx, s, c, id); err != ErrRecovery || !hit {
				t.Fatalf("checkpoint not reached %v", err)
			}
			if _, err := dep.Current(ctx); err != ErrMaintenance || f.Gate.Authorized(s, c) {
				t.Fatal("pending not sealed")
			}
			r, err := store.bootstrap()
			if err != nil {
				t.Fatal(err)
			}
			original := r
			r.PendingID = newUUID()
			if store.save(r) != nil || store.Recover(ctx) != ErrMaintenance || store.save(original) != nil {
				t.Fatal("accepted different batch")
			}
			if err := store.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if f.Gate.Authorized(s, c) || store.Recover(ctx) == nil {
				t.Fatal("replayed recovery")
			}
			if stage == "beforeCommit" {
				if empty(ctx, pg.DB, "panel") != nil {
					t.Fatal("did not roll back")
				}
				code, err := store.Reissue(time.Now())
				if err != nil {
					t.Fatal(err)
				}
				retry := &Flow{Gate: NewGate(store), Origin: f.Origin, External: f.External}
				session, csrf, request := reviewClaim(t, retry, code, originalTarget)
				if request == id || retry.Submit(ctx, session, csrf, id) != conflict {
					t.Fatal("previous request reused")
				}
				if err := retry.Submit(ctx, session, csrf, request); err != nil {
					t.Fatal("retry failed", err)
				}
			}
			run, err := dep.Current(ctx)
			if err != nil || run == nil {
				t.Fatal(err)
			}
			var good bool
			err = pg.DB.QueryRow(`SELECT (SELECT count(*) FROM panel.users)=1 AND
     (SELECT count(*) FROM panel.user_roles)=1 AND (SELECT count(*) FROM panel.audit_logs)=1 AND
     (SELECT count(*) FROM panel.installation)=1 AND
     (SELECT email_norm='admin@example.invalid' AND password_hash LIKE '$argon2id$%' FROM panel.users)`).Scan(&good)
			if err != nil || !good {
				t.Fatal("invalid seed", err)
			}
		})
	}
}

func TestRejectChangedDatabase(t *testing.T) {
	pg, f, s, c, id := reviewed(t)
	ctx := t.Context()
	store := f.Gate.Store
	dep := Deployment{Store: store, Origin: f.Origin}
	defer dep.Close()
	if _, err := pg.DB.Exec("CREATE TABLE public.unrelated(id integer)"); err != nil {
		t.Fatal(err)
	}
	if err := f.Submit(ctx, s, c, id); err != ErrOccupied {
		t.Fatal("unexpected submit", err)
	}
	if _, err := dep.Current(ctx); err != ErrOccupied || f.Gate.Authorized(s, c) {
		t.Fatal("unsafe claim survived")
	}
	if _, err := pg.DB.Exec("SELECT * FROM public.unrelated"); err != nil || store.evidence() {
		t.Fatal("changed foreign data")
	}
	if _, err := store.Reissue(time.Now()); err != nil {
		t.Fatal(err)
	}
	if f.Gate.Authorized(s, c) {
		t.Fatal("old session survived reissue")
	}
}

func TestDatabaseAndDirectoryContention(t *testing.T) {
	pg, target := fixture(t)
	ctx := t.Context()
	store := testStore(t)
	if _, err := store.Init(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.guarded(func() error { return store.guarded(func() error { return nil }) }); err != conflict {
		t.Fatal("overlapping directory locks")
	}
	tx, err := pg.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if lockDatabase(ctx, tx, target.runtime.Schema) != nil {
		t.Fatal("database lock")
	}
	if _, err := target.validated(ctx, nil); err != conflict {
		t.Fatal("overlapping database locks")
	}
}
