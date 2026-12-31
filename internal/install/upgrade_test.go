package install

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestUpgradeFrom001(t *testing.T) { testUpgrade(t, 1) }
func TestUpgradeFrom002(t *testing.T) { testUpgrade(t, 2) }
func TestUpgradeFrom003(t *testing.T) { testUpgrade(t, 3) }
func TestUpgradeFrom004(t *testing.T) { testUpgrade(t, 4) }
func TestUpgradeFrom005(t *testing.T) { testUpgrade(t, 5) }
func TestUpgradeFrom006(t *testing.T) { testUpgrade(t, 6) }
func TestUpgradeFrom007(t *testing.T) { testUpgrade(t, 7) }
func TestUpgradeFrom008(t *testing.T) { testUpgrade(t, 8) }
func TestUpgradeFrom009(t *testing.T) { testUpgrade(t, 9) }
func TestUpgradeFrom011(t *testing.T) { testUpgrade(t, 11) }
func TestUpgradeFrom010(t *testing.T) { testUpgrade(t, 10) }
func TestUpgradeFrom012(t *testing.T) { testUpgrade(t, 12) }
func TestUpgradeFrom013(t *testing.T) { testUpgrade(t, 13) }
func TestUpgradeFrom014(t *testing.T) { testUpgrade(t, 14) }
func TestUpgradeFrom015(t *testing.T) { testUpgrade(t, 15) }
func TestUpgradeFrom016(t *testing.T) { testUpgrade(t, 16) }
func testUpgrade(t *testing.T, version int) {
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
	c := runtimeConfig{Marker{r.SiteID, newUUID(), d.identity, time.Now().UTC().Truncate(time.Microsecond)}, d.db.runtime, d.review.Settings, r.ClaimID, f.Origin}
	ctx := t.Context()
	if _, err := d.db.validated(ctx, func(tx *sql.Tx, _ string) error {
		if err := migrateInitial(ctx, tx, c, d.admin, d.review.RequestID); err != nil {
			return err
		}
		if version >= 2 {
			if err := applyIdentity(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 3 {
			if err := applyCatalog(ctx, tx, c.Connection.User); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO products(sku,name,options_schema,purchase_limit) VALUES('LEGACY','通用计算','{}',0)"); err != nil {
				return err
			}
		}
		if version >= 4 {
			if err := applyLedger(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 5 {
			if err := applyUpstream(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 6 {
			if err := applyPlugins(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 7 {
			if err := applyPayments(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 8 {
			if err := applyGenericRest(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 9 {
			if err := applySupportContent(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 10 {
			if err := applyThemesMarket(ctx, tx, c.Connection.User); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO plugins(plugin_id,name,kind,publisher,license,state)
 VALUES('org.example.legacy-theme','旧主题','theme','Example','Apache-2.0','installed');
 INSERT INTO plugin_versions(plugin_id,version,digest,manifest,package_size,storage_path,entry_path)
 VALUES('org.example.legacy-theme','1.0.0',repeat('a',64),'{}'::jsonb,64,'plugins/legacy/1.0.0/package.zip','theme.json');
 UPDATE plugins SET state='enabled',active_version='1.0.0' WHERE plugin_id='org.example.legacy-theme';
 UPDATE theme_bindings SET plugin_id='org.example.legacy-theme' WHERE audience='portal'`); err != nil {
				return err
			}
		}
		if version >= 11 {
			if err := applyDomains(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 12 {
			if err := applyCatalogImport(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 13 {
			if err := applyMofang(ctx, tx); err != nil {
				return err
			}
		}
		if version >= 14 {
			if err := applyOperationCheckpoint(ctx, tx, c.Connection.User); err != nil {
				return err
			}
		}
		if version >= 15 {
			if err := applyCatalogDiagnostics(ctx, tx); err != nil {
				return err
			}
		}
		if version >= 16 {
			return applyInstanceDisplay(ctx, tx, c.Connection.User)
		}
		return nil
	}); err != nil {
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
	if err != nil || run == nil || schemaVersion(ctx, run.DB) != latestSchema {
		t.Fatal("upgrade unavailable")
	}
	var adminPathVal string
	if err := run.DB.QueryRowContext(ctx, "SELECT value FROM admin_path_setting").Scan(&adminPathVal); err != nil || adminPathVal != "/admin" {
		t.Fatalf("upgraded admin_path = %q (err=%v), want /admin", adminPathVal, err)
	}
	var count int
	if pg.DB.QueryRow("SELECT count(*) FROM panel.users").Scan(&count) != nil || count != 1 {
		t.Fatal("existing account changed")
	}
	if version >= 3 {
		var ok bool
		if run.DB.QueryRow("SELECT (SELECT count(*) FROM accounts)=4 AND EXISTS(SELECT FROM products WHERE sku='LEGACY')").Scan(&ok) != nil || !ok {
			t.Fatal("legacy catalog or wallets lost")
		}
	}
	var hasCheckpointPriv bool
	if err := run.DB.QueryRow("SELECT has_column_privilege(current_user, 'service_operations', 'checkpoint', 'UPDATE')").Scan(&hasCheckpointPriv); err != nil || !hasCheckpointPriv {
		t.Fatalf("service_operations.checkpoint update privilege missing after upgrade from %d: ok=%v err=%v", version, hasCheckpointPriv, err)
	}
	var profileName, profileTZ, siteCurrency string
	var profileRev int64
	if err := run.DB.QueryRow("SELECT p.name, p.timezone, p.revision, (SELECT value FROM site_settings WHERE key='currency') FROM site_profile p WHERE p.singleton").
		Scan(&profileName, &profileTZ, &profileRev, &siteCurrency); err != nil {
		t.Fatalf("site_profile unavailable after upgrade from %d: %v", version, err)
	}
	if profileName != c.Settings.Name || profileTZ != c.Settings.Timezone || siteCurrency != c.Settings.Currency || profileRev != 1 {
		t.Fatalf("existing site settings not preserved: name=%q tz=%q currency=%q rev=%d", profileName, profileTZ, siteCurrency, profileRev)
	}
	if _, err := run.DB.Exec("UPDATE site_settings SET value='production' WHERE key='environment'"); err == nil {
		t.Fatal("runtime role unexpectedly gained UPDATE on site_settings")
	}
	if version >= 10 {
		var ok bool
		if run.DB.QueryRow(`SELECT
 (SELECT count(*) FROM theme_bindings)=3
 AND EXISTS(SELECT FROM theme_bindings WHERE audience='portal' AND plugin_id='org.example.legacy-theme')
 AND EXISTS(SELECT FROM theme_bindings WHERE audience='home' AND plugin_id IS NULL)`).Scan(&ok) != nil || !ok {
			t.Fatal("theme bindings upgrade failed to preserve portal or default home")
		}
	}
	if _, err := pg.DB.Exec("UPDATE panel.schema_migrations SET checksum='' WHERE version=$1", version+1); err != nil {
		t.Fatal(err)
	}
	if s.Upgrade(ctx, pg.Migration, file) == nil {
		t.Fatal("changed migration accepted")
	}
}
