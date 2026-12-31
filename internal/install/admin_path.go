package install

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"ds-panel/internal/adminpath"
)

func (s Store) openRuntimeDB(ctx context.Context) (*pool, error) {
	if !s.evidence() || !s.validGuard() || exists(s.state(pendingFile)) || exists(s.state("bootstrap.json")) {
		return nil, ErrMaintenance
	}
	c, _, err := s.readConfig(configFile)
	if err != nil {
		return nil, ErrMaintenance
	}
	marker, _ := json.Marshal(c.Marker)
	actual, err := readPrivate(s.state(markerFile))
	if err != nil || !bytes.Equal(actual, marker) {
		return nil, ErrMaintenance
	}
	run, err := c.Connection.open()
	if err != nil {
		return nil, ErrMaintenance
	}
	if !c.matches(ctx, run) || schemaVersion(ctx, run) != latestSchema {
		run.close()
		return nil, ErrMaintenance
	}
	return run, nil
}

// GetAdminPath reads the active admin path prefix from the installed database.
func (s Store) GetAdminPath(ctx context.Context) (string, error) {
	run, err := s.openRuntimeDB(ctx)
	if err != nil {
		return "", err
	}
	defer run.close()
	var val string
	err = run.QueryRowContext(ctx, "SELECT value FROM admin_path_setting").Scan(&val)
	if errors.Is(err, sql.ErrNoRows) || val == "" {
		return adminpath.Default, nil
	}
	if err != nil {
		return "", err
	}
	normalized, err := adminpath.Validate(val)
	if err != nil {
		return adminpath.Default, nil
	}
	return normalized, nil
}

// SetAdminPath validates and updates the active admin path prefix in the
// installed database, writing an immutable CLI audit entry.
func (s Store) SetAdminPath(ctx context.Context, raw string) (string, error) {
	normalized, err := adminpath.Validate(raw)
	if err != nil {
		return "", err
	}
	run, err := s.openRuntimeDB(ctx)
	if err != nil {
		return "", err
	}
	defer run.close()
	tx, err := run.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var prev string
	if err := tx.QueryRowContext(ctx, "SELECT value FROM admin_path_setting FOR UPDATE").Scan(&prev); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE admin_path_setting SET value=$1,revision=revision+1", normalized); err != nil {
		return "", err
	}
	meta, _ := json.Marshal(map[string]any{"previous": prev, "path": normalized})
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES('cli.admin_path','site','success',gen_random_uuid(),$1::jsonb)`, string(meta)); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return normalized, nil
}
