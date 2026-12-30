package install

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

func (s Store) remove(name string) error {
	if err := os.Remove(s.state(name)); err != nil && !os.IsNotExist(err) {
		return ErrRecovery
	}
	if syncDir(s.state("")) != nil {
		return ErrRecovery
	}
	return nil
}

// Never replace an existing final file with a different batch.
func (s Store) publish(c runtimeConfig, sealed []byte, checkpoint func(string) error) error {
	marker, _ := json.Marshal(c.Marker)
	for _, item := range []struct {
		name    string
		content []byte
	}{{configFile, sealed}, {markerFile, marker}} {
		if exists(s.state(item.name)) {
			b, err := readLimited(s.state(item.name), 256<<10)
			if err != nil || !bytes.Equal(b, item.content) {
				return ErrMaintenance
			}
		} else if s.atomic(item.name, item.content) != nil {
			return ErrRecovery
		}
		if checkpoint != nil && checkpoint(item.name) != nil {
			return ErrRecovery
		}
	}
	if err := s.remove("bootstrap.json"); err != nil {
		return err
	}
	return s.remove(pendingFile)
}

func (s Store) readConfig(name string) (runtimeConfig, []byte, error) {
	key, e1 := readPrivate(s.KeyFile)
	defer clear(key)
	b, e2 := readLimited(s.state(name), 256<<10)
	if e1 != nil || e2 != nil {
		return runtimeConfig{}, nil, ErrMaintenance
	}
	c, err := unseal(key, b)
	return c, b, err
}

func (s Store) Recover(ctx context.Context) error {
	return s.guarded(func() error {
		if !exists(s.state(pendingFile)) {
			return ErrRecovery
		}
		c, b, err := s.readConfig(pendingFile)
		if err != nil || exists(filepath.Join(s.Data, markerFile)) {
			return ErrMaintenance
		}
		marker, _ := json.Marshal(c.Marker)
		hasConfig, hasLock := exists(s.state(configFile)), exists(s.state(markerFile))
		for name, expected := range map[string][]byte{configFile: b, markerFile: marker} {
			if exists(s.state(name)) {
				actual, err := readLimited(s.state(name), 256<<10)
				if err != nil || !bytes.Equal(expected, actual) {
					return ErrMaintenance
				}
			}
		}
		if hasLock && !hasConfig {
			return ErrMaintenance
		}
		r, err := s.bootstrap()
		if err != nil {
			if exists(s.state("bootstrap.json")) || !hasLock {
				return ErrMaintenance
			}
		} else {
			key, err := readPrivate(s.KeyFile)
			if err != nil || digest(key) != r.KeyDigest || r.SiteID != c.Marker.SiteID ||
				(r.PendingID != "" && r.PendingID != c.Marker.InstallID) ||
				(r.ClaimID != c.ClaimID && r.ClaimID != c.Marker.InstallID) {
				return ErrMaintenance
			}
		}
		run, err := c.Connection.open()
		if err != nil {
			return ErrMaintenance
		}
		defer run.close()
		tx, err := run.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return ErrMaintenance
		}
		defer tx.Rollback()
		if err := lockDatabase(ctx, tx, c.Connection.Schema); err != nil {
			return err
		}
		id, err := c.Connection.identity(ctx, tx)
		if err != nil || id != c.Marker.DBIdentity || runtimePermissions(ctx, tx) != nil {
			return ErrMaintenance
		}
		// Inspect catalogs before selecting installation. A missing relation would abort the transaction.
		if empty(ctx, tx, c.Connection.Schema) == nil {
			if hasConfig || hasLock {
				return ErrMaintenance
			}
			r.PendingID = ""
			r.ClaimID = c.Marker.InstallID // invalidate even a still-running server's session
			if s.save(r) != nil {
				return ErrRecovery
			}
			return s.remove(pendingFile)
		}
		if r.SiteID != "" && (r.PendingID != c.Marker.InstallID || r.ClaimID != c.ClaimID) {
			return ErrMaintenance
		}
		if !c.matches(ctx, tx) {
			return ErrMaintenance
		}
		return s.publish(c, b, nil)
	})
}

type Runtime struct {
	Vault    Vault
	DB       *sql.DB
	Settings Settings
	SiteID   string
	DataDir  string
}

// The configured listener origin may be loopback while the site origin is
// the verified HTTPS domain. Legacy configurations have only the latter field.
func (c runtimeConfig) matchesOrigin(origin string) bool {
	if c.DeploymentOrigin != "" {
		return c.DeploymentOrigin == origin
	}
	return c.Settings.Origin == origin
}

type Deployment struct {
	Store       Store
	Origin      string
	mu          sync.Mutex
	fingerprint string
	run         *pool
}

func (d *Deployment) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil {
		d.run.close()
		d.run = nil
	}
}

// Check both markers even on a warm process. Never fall back to installation
// on connection errors, mismatched environments or missing files.
func (d *Deployment) Current(ctx context.Context) (*Runtime, error) {
	s := d.Store
	if !s.evidence() {
		if exists(s.state("bootstrap.json")) {
			if r, err := s.load(); err != nil {
				return nil, ErrMaintenance
			} else if r.Blocked {
				return nil, ErrOccupied
			}
		} else if s.validGuard() || exists(s.KeyFile) {
			return nil, ErrMaintenance
		}
		return nil, nil
	}
	if !s.validGuard() || exists(s.state(pendingFile)) || exists(s.state("bootstrap.json")) || exists(filepath.Join(s.Data, markerFile)) {
		return nil, ErrMaintenance
	}
	c, b, err := s.readConfig(configFile)
	if err != nil || !c.matchesOrigin(d.Origin) {
		return nil, ErrMaintenance
	}
	marker, _ := json.Marshal(c.Marker)
	actual, err := readPrivate(s.state(markerFile))
	if err != nil || !bytes.Equal(actual, marker) {
		return nil, ErrMaintenance
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	fingerprint := digest(b)
	if d.run == nil {
		d.run, err = c.Connection.open()
		if err != nil {
			return nil, ErrMaintenance
		}
		d.fingerprint = fingerprint
	}
	if fingerprint != d.fingerprint || !c.matches(ctx, d.run) || schemaVersion(ctx, d.run) != latestSchema {
		return nil, ErrMaintenance
	}
	return &Runtime{DB: d.run.DB, Settings: c.Settings, Vault: Vault{s, c.Marker.SiteID}, SiteID: c.Marker.SiteID, DataDir: s.Data}, nil
}

// DBInfo exposes the sealed runtime database connection parameters to internal
// local maintenance subsystems (such as pre-upgrade backup). Callers must never
// log, serialize, or expose Password.
type DBInfo struct {
	Address  string
	Host     string
	Name     string
	Schema   string
	User     string
	Password string
	TLS      string
	CA       string
}

func (s Store) RuntimeDBInfo() (DBInfo, error) {
	c, _, err := s.readConfig(configFile)
	if err != nil {
		return DBInfo{}, err
	}
	return DBInfo{
		Address:  c.Connection.Address,
		Host:     c.Connection.Host,
		Name:     c.Connection.Name,
		Schema:   c.Connection.Schema,
		User:     c.Connection.User,
		Password: c.Connection.Password,
		TLS:      c.Connection.TLS,
		CA:       c.Connection.CA,
	}, nil
}

// SchemaVersion returns the currently applied database schema version using the
// sealed runtime connection.
func (s Store) SchemaVersion(ctx context.Context) (int, error) {
	c, _, err := s.readConfig(configFile)
	if err != nil {
		return 0, err
	}
	run, err := c.Connection.open()
	if err != nil {
		return 0, err
	}
	defer run.close()
	return schemaVersion(ctx, run), nil
}

// NeedsMigration reports whether the installation is intact and reachable, but
// its database schema is older than this binary's required version.
func (d *Deployment) NeedsMigration(ctx context.Context) bool {
	s := d.Store
	if !s.evidence() || !s.validGuard() || exists(s.state(pendingFile)) || exists(s.state("bootstrap.json")) {
		return false
	}
	c, _, err := s.readConfig(configFile)
	if err != nil || !c.matchesOrigin(d.Origin) {
		return false
	}
	marker, _ := json.Marshal(c.Marker)
	actual, err := readPrivate(s.state(markerFile))
	if err != nil || !bytes.Equal(actual, marker) {
		return false
	}
	run, err := c.Connection.open()
	if err != nil {
		return false
	}
	defer run.close()
	if !c.matches(ctx, run) {
		return false
	}
	v := schemaVersion(ctx, run)
	return v > 0 && v < latestSchema
}
