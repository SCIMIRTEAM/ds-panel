package install

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/lib/pq"
)

// ExternalTarget is configured locally. Host is only a label/certificate name.
// The driver always dials Address, including during recovery.
type ExternalTarget struct{ Address, Host, Name string }
type DatabaseInput struct {
	Kind              string `json:"kind"`
	Host              string `json:"host"`
	Port              int    `json:"port"`
	Name              string `json:"name"`
	Schema            string `json:"schema"`
	MigrationUser     string `json:"migrationUser"`
	MigrationPassword string `json:"migrationPassword"`
	RuntimeUser       string `json:"runtimeUser"`
	RuntimePassword   string `json:"runtimePassword"`
	TLS               string `json:"tls"`
	CA                string `json:"ca"`
}

// connection contains exactly one principal. Only the runtime instance may be sealed.
type connection struct {
	Address, Host, Name, Schema, User, Password, TLS, CA string
}
type target struct{ migration, runtime connection }

var identifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func (d Database) resolve(in DatabaseInput, ext ExternalTarget) (target, error) {
	var conn connection
	var user, pass string
	switch in.Kind {
	case "bundled":
		if in != (DatabaseInput{Kind: "bundled"}) {
			return target{}, ErrInput("bad_target")
		}
		cfg, err := d.config()
		if err != nil {
			return target{}, ErrInput("bad_target")
		}
		migration, err := readPrivate(d.PasswordFile)
		if err != nil {
			return target{}, ErrInput("missing_credentials")
		}
		runtime, err := readPrivate(d.RuntimePasswordFile)
		if err != nil {
			return target{}, ErrInput("missing_credentials")
		}
		conn = connection{Address: d.Address, Host: cfg.Host, Name: d.Name, Schema: d.Schema, User: d.RuntimeUser, Password: strings.TrimRight(string(runtime), "\r\n"), TLS: string(cfg.SSLMode)}
		if conn.Schema == "" {
			conn.Schema = "ds_panel"
		}
		if d.CAFile != "" {
			ca, err := os.ReadFile(d.CAFile)
			if err != nil {
				return target{}, ErrInput("bad_tls")
			}
			conn.CA = string(ca)
		}
		user, pass = d.User, strings.TrimRight(string(migration), "\r\n")
	case "external":
		addr, err := netip.ParseAddrPort(ext.Address)
		if err != nil {
			return target{}, ErrInput("bad_target")
		}
		host := ext.Host
		if host == "" {
			host = addr.Addr().String()
		}
		if host != in.Host || int(addr.Port()) != in.Port || ext.Name == "" || in.Name != ext.Name {
			return target{}, ErrInput("bad_target")
		}
		conn = connection{Address: ext.Address, Host: host, Name: in.Name, Schema: in.Schema, User: in.RuntimeUser, Password: in.RuntimePassword, TLS: in.TLS, CA: in.CA}
		user, pass = in.MigrationUser, in.MigrationPassword
	default:
		return target{}, ErrInput("bad_target")
	}
	if !identifier.MatchString(conn.Schema) || strings.HasPrefix(conn.Schema, "pg_") || conn.Schema == "public" || conn.Schema == "information_schema" {
		return target{}, ErrInput("bad_schema")
	}
	if !identifier.MatchString(user) || !identifier.MatchString(conn.User) || user == conn.User || conn.Password == "" || pass == "" || conn.Password == pass ||
		len(pass) > 4096 || len(conn.Password) > 4096 || strings.ContainsRune(pass+conn.Password, 0) {
		return target{}, ErrInput("missing_credentials")
	}
	if _, err := conn.config(); err != nil {
		return target{}, err
	}
	migration := conn
	migration.User, migration.Password = user, pass
	return target{migration, conn}, nil
}

func (c connection) config() (pq.Config, error) {
	cfg, err := (Database{Address: c.Address, Name: c.Name, User: c.User, TLSName: c.Host}).config()
	if err != nil {
		return pq.Config{}, ErrInput("bad_target")
	}
	if c.TLS == "disable" && cfg.Hostaddr.IsLoopback() && c.CA == "" {
		cfg.SSLMode = pq.SSLModeDisable
	} else if c.TLS != "verify-full" || len(c.CA) > 64<<10 {
		return pq.Config{}, ErrInput("bad_tls")
	}
	cfg.Password = c.Password
	cfg.ApplicationName = "ds-panel"
	cfg.Runtime = map[string]string{"search_path": "pg_catalog," + pq.QuoteIdentifier(c.Schema), "statement_timeout": "6000", "lock_timeout": "3000"}
	return cfg, nil
}

type pool struct {
	*sql.DB
	tlsID string
}

func (p *pool) close() {
	p.DB.Close()
	if p.tlsID != "" {
		pq.RegisterTLSConfig(p.tlsID, nil)
	}
}
func (c connection) open() (*pool, error) {
	cfg, err := c.config()
	if err != nil {
		return nil, err
	}
	var id string
	if c.CA != "" {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(c.CA)) || strings.Contains(c.CA, "PRIVATE KEY") {
			return nil, ErrInput("bad_tls")
		}
		id = newUUID()
		if err := pq.RegisterTLSConfig(id, &tls.Config{RootCAs: roots, ServerName: c.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return nil, ErrInput("bad_tls")
		}
		// pq applies SSLRootCert after cloning a registered TLS configuration.
		// "system" would silently replace the uploaded trust anchors.
		cfg.SSLRootCert = ""
		cfg.SSLMode = pq.SSLMode("pqgo-" + id)
	}
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		if id != "" {
			pq.RegisterTLSConfig(id, nil)
		}
		return nil, ErrInput("bad_target")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(4)
	db.SetConnMaxLifetime(10 * time.Minute)
	return &pool{db, id}, nil
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func connectionError(err error) error {
	var dbErr *pq.Error
	if errors.As(err, &dbErr) && dbErr.Code == "53300" {
		return ErrInput("db_quota")
	}
	return ErrInput("db_unavailable")
}

func (c connection) identity(ctx context.Context, q queryer) (string, error) {
	var oid, role string
	var version int
	var encoding, user, database string
	var quota bool
	err := q.QueryRowContext(ctx, `SELECT d.oid::text, r.oid::text, current_user, current_database(),
  current_setting('server_version_num')::int,current_setting('server_encoding'),
  (d.datconnlimit=-1 OR d.datconnlimit>=2) AND (r.rolconnlimit=-1 OR r.rolconnlimit>=1)
  AND current_setting('max_connections')::int-current_setting('superuser_reserved_connections')::int>=2
  FROM pg_database d,pg_roles r WHERE d.datname=current_database() AND r.rolname=current_user`).Scan(&oid, &role, &user, &database, &version, &encoding, &quota)
	if err != nil || user != c.User || database != c.Name {
		return "", connectionError(err)
	}
	if version < 150000 || encoding != "UTF8" {
		return "", ErrInput("db_version")
	}
	if !quota {
		return "", ErrInput("db_quota")
	}
	return digest([]byte(fmt.Sprintf("%s/%s/%s/%s/%s/%s", c.Address, c.Host, c.Name, oid, c.Schema, role))), nil
}

func runtimePermissions(ctx context.Context, q queryer) error {
	var safe bool
	err := q.QueryRowContext(ctx, `SELECT NOT (current_setting('default_transaction_read_only')::boolean
  OR rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls
  OR has_database_privilege(current_database(),'CREATE,TEMP')
  OR EXISTS(SELECT FROM pg_database WHERE datdba=r.oid)
  OR EXISTS(SELECT FROM pg_namespace WHERE nspowner=r.oid OR has_schema_privilege(oid,'CREATE'))
  OR EXISTS(SELECT FROM pg_auth_members WHERE member=r.oid)
  OR EXISTS(SELECT FROM pg_class WHERE relowner=r.oid)
  OR EXISTS(SELECT FROM pg_proc WHERE proowner=r.oid))
  FROM pg_roles r WHERE rolname=current_user`).Scan(&safe)
	if err != nil || !safe {
		return ErrInput("runtime_privileges")
	}
	return nil
}

// pg_depend also sees types and routines with no corresponding table.
func empty(ctx context.Context, q queryer, schema string) error {
	var occupied bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM pg_namespace n JOIN pg_depend d ON d.refobjid=n.oid AND d.refclassid='pg_namespace'::regclass
 WHERE n.nspname=$1) OR EXISTS(
 SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=$1 OR (n.nspname !~ '^pg_' AND n.nspname<>'information_schema'
   AND (c.relname='installation' OR c.relkind IN ('r','p','f','m'))))`, schema).Scan(&occupied)
	if err != nil {
		return ErrInput("db_unavailable")
	}
	if occupied {
		return ErrInput("not_empty")
	}
	return nil
}

func lockDatabase(ctx context.Context, tx *sql.Tx, schema string) error {
	var acquired bool
	// Also serialize different schema names in the same database. One environment per database.
	for _, key := range []string{"ds-panel", "ds-panel/" + schema} {
		if err := tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", key).Scan(&acquired); err != nil || !acquired {
			return ErrInput("conflict")
		}
	}
	return nil
}

// validated holds both real connections at once and runs fn under the migration
// transaction. Validation without a callback always rolls back.
func (t target) validated(ctx context.Context, fn func(*sql.Tx, string) error) (string, error) {
	m, err := t.migration.open()
	if err != nil {
		return "", err
	}
	defer m.close()
	run, err := t.runtime.open()
	if err != nil {
		return "", err
	}
	defer run.close()
	tx, err := m.BeginTx(ctx, nil)
	if err != nil {
		return "", connectionError(err)
	}
	defer tx.Rollback()
	if err := lockDatabase(ctx, tx, t.runtime.Schema); err != nil {
		return "", err
	}
	if _, err := t.migration.identity(ctx, tx); err != nil {
		return "", err
	}
	var allowed bool
	err = tx.QueryRowContext(ctx, `SELECT NOT current_setting('transaction_read_only')::boolean AND
 CASE WHEN exists(select from pg_namespace where nspname=$1)
 THEN (SELECT pg_has_role(nspowner,'USAGE') AND has_schema_privilege(oid,'USAGE') AND has_schema_privilege(oid,'CREATE')
       FROM pg_namespace WHERE nspname=$1)
 ELSE has_database_privilege(current_database(),'CREATE') END`, t.runtime.Schema).Scan(&allowed)
	if err != nil || !allowed {
		return "", ErrInput("migration_privileges")
	}
	id, err := t.runtime.identity(ctx, run)
	if err != nil {
		return "", err
	}
	if err := runtimePermissions(ctx, run); err != nil {
		return "", err
	}
	if err := empty(ctx, tx, t.runtime.Schema); err != nil {
		return "", err
	}
	if fn != nil {
		if err := fn(tx, id); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", ErrInput("recovery_required")
		}
	}
	return id, nil
}
