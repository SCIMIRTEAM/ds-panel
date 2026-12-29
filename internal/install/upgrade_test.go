package install

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestUpgradeFrom001(t *testing.T) {
	pg, f, _, _, _ := reviewed(t)
	s := f.Gate.Store
	r, err := s.load()
	if err != nil {
		t.Fatal(err)
	}
	key, err := readPrivate(s.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	d := f.draft
	c := runtimeConfig{Marker{r.SiteID, newUUID(), d.identity, time.Now().UTC().Truncate(time.Microsecond)}, d.db.runtime, d.review.Settings, r.ClaimID}
	ctx := t.Context()
	if _, err := d.db.validated(ctx, func(tx *sql.Tx, _ string) error { return migrateInitial(ctx, tx, c, d.admin, d.review.RequestID) }); err != nil {
		t.Fatal("initial schema failed")
	}
	b, err := seal(key, c)
	if err != nil || s.publish(c, b, nil) != nil {
		t.Fatal("fixture publication failed")
	}
	dep := Deployment{Store: s, Origin: f.Origin}
	defer dep.Close()
	if _, err := dep.Current(ctx); err != ErrMaintenance {
		t.Fatal("old schema served")
	}
	file := filepath.Join(t.TempDir(), "credential")
	if writeNew(file, []byte(pg.MigrationPassword)) != nil {
		t.Fatal("private file")
	}
	for range 2 {
		if err := s.Upgrade(ctx, pg.Migration, file); err != nil {
			t.Fatal(err)
		}
	}
	run, err := dep.Current(ctx)
	if err != nil || run == nil {
		t.Fatal("upgrade unavailable")
	}
	var count int
	if pg.DB.QueryRow("SELECT count(*) FROM panel.users").Scan(&count) != nil || count != 1 {
		t.Fatal("existing account changed")
	}
	if _, err := pg.DB.Exec("UPDATE panel.schema_migrations SET checksum='' WHERE version=2"); err != nil {
		t.Fatal(err)
	}
	if s.Upgrade(ctx, pg.Migration, file) == nil {
		t.Fatal("changed migration accepted")
	}
}
