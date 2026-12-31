package install

import (
	"context"
	"database/sql"
	"time"

	"ds-panel/db/migrations"
	"ds-panel/internal/adminpath"
	"github.com/lib/pq"
)

type Marker struct {
	SiteID      string    `json:"siteId"`
	InstallID   string    `json:"installId"`
	DBIdentity  string    `json:"dbIdentity"`
	InstalledAt time.Time `json:"installedAt"`
}
type runtimeConfig struct {
	Marker           Marker
	Connection       connection
	Settings         Settings
	ClaimID          string
	DeploymentOrigin string `json:",omitempty"`
}

func migrate(ctx context.Context, tx *sql.Tx, c runtimeConfig, admin owner, requestID string) error {
	if err := migrateInitial(ctx, tx, c, admin, requestID); err != nil {
		return err
	}
	if err := applyIdentity(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyCatalog(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyLedger(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyUpstream(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyPlugins(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyPayments(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyGenericRest(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applySupportContent(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyThemesMarket(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyDomains(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyCatalogImport(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyMofang(ctx, tx); err != nil {
		return err
	}
	if err := applyOperationCheckpoint(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyCatalogDiagnostics(ctx, tx); err != nil {
		return err
	}
	if err := applyInstanceDisplay(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applySiteSettings(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyThemeAreas(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if err := applyAdminPath(ctx, tx, c.Connection.User); err != nil {
		return err
	}
	if c.Settings.AdminPath != "" && c.Settings.AdminPath != adminpath.Default {
		if _, err := tx.ExecContext(ctx, "UPDATE site_settings SET value=$1 WHERE key='admin_path'", c.Settings.AdminPath); err != nil {
			return err
		}
	}
	return nil
}

func migrateInitial(ctx context.Context, tx *sql.Tx, c runtimeConfig, admin owner, requestID string) error {
	schema := pq.QuoteIdentifier(c.Connection.Schema)
	role := pq.QuoteIdentifier(c.Connection.User)
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM pg_namespace WHERE nspname=$1)", c.Connection.Schema).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		"SET LOCAL search_path TO " + schema + ",pg_catalog",
		"REVOKE ALL ON SCHEMA " + schema + " FROM PUBLIC",
		migrations.Initial,
		"REVOKE ALL ON ALL TABLES IN SCHEMA " + schema + " FROM PUBLIC, " + role,
		"GRANT USAGE ON SCHEMA " + schema + " TO " + role,
		"GRANT SELECT ON installation,schema_migrations,site_settings,users,sessions,roles,permissions,user_roles,role_permissions TO " + role,
		"GRANT INSERT ON sessions,audit_logs TO " + role,
		"GRANT UPDATE(theme_mode) ON users TO " + role,
		"GRANT UPDATE(last_seen_at,revoked_at) ON sessions TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(1,$1)", digest([]byte(migrations.Initial))); err != nil {
		return err
	}
	s := c.Settings
	if _, err := tx.ExecContext(ctx, `INSERT INTO site_settings(key,value) VALUES
  ('name',$1),('origin',$2),('timezone',$3),('currency',$4),('environment',$5),('theme','builtin')`,
		s.Name, s.Origin, s.Timezone, s.Currency, s.Mode); err != nil {
		return err
	}
	var id string
	if err := tx.QueryRowContext(ctx, "INSERT INTO users(email_norm,password_hash) VALUES($1,$2) RETURNING id", admin.email, admin.hash).Scan(&id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO user_roles SELECT $1,id FROM roles WHERE code='owner'", id); err != nil {
		return err
	}
	m := c.Marker
	if _, err := tx.ExecContext(ctx, `INSERT INTO installation(site_id,install_id,db_identity,installed_at,environment) VALUES($1,$2,$3,$4,$5)`, m.SiteID, m.InstallID, m.DBIdentity, m.InstalledAt, s.Mode); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id) VALUES($1,'site.install',$2,'success',$3)`, id, m.SiteID, requestID)
	return err
}

func (c runtimeConfig) matches(ctx context.Context, q queryer) bool {
	id, err := c.Connection.identity(ctx, q)
	if err != nil || id != c.Marker.DBIdentity || runtimePermissions(ctx, q) != nil {
		return false
	}
	var marker Marker
	var mode, checksum, setting string
	err = q.QueryRowContext(ctx, `SELECT site_id,install_id,db_identity,installed_at,environment,
 (SELECT checksum FROM schema_migrations WHERE version=1),
 (SELECT value FROM site_settings WHERE key='environment') FROM installation WHERE singleton`).
		Scan(&marker.SiteID, &marker.InstallID, &marker.DBIdentity, &marker.InstalledAt, &mode, &checksum, &setting)
	marker.InstalledAt = marker.InstalledAt.UTC()
	return err == nil && marker == c.Marker && mode == c.Settings.Mode && setting == mode && checksum == digest([]byte(migrations.Initial))
}
