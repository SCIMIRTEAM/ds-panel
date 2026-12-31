package install

import (
	"context"
	"database/sql"

	"ds-panel/db/migrations"
	"github.com/lib/pq"
)

func applySiteSettings(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.SiteSettings,
		"REVOKE ALL ON site_profile FROM PUBLIC, " + role,
		"GRANT SELECT,UPDATE ON site_profile TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(15,$1)", digest([]byte(migrations.SiteSettings)))
	return err
}
