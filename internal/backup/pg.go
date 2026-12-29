package backup

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

var (
	identifierPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	dbNamePattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`)
	uuidPattern       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	hexSumPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

var (
	errInvalidTarget = errors.New("invalid database target configuration")
	errPGTool        = errors.New("PostgreSQL client tool failed")
)

// DBTarget describes one database endpoint for dump/restore and runtime access.
// Passwords are held in memory only and never placed on process command lines.
type DBTarget struct {
	Address         string // IP:port
	Host            string // optional TLS server name (defaults to address IP)
	Name            string
	Schema          string
	User            string // migration / dump user
	Password        string
	RuntimeUser     string
	RuntimePassword string
	TLS             string // "disable", "verify-full", or "" for auto
	CAFile          string
	CA              string // CA PEM (read from CAFile when empty)
}

func (d DBTarget) prepare(needRuntime bool) (DBTarget, error) {
	address, err := netip.ParseAddrPort(d.Address)
	ip := address.Addr().Unmap()
	if err != nil || address.Port() == 0 || ip.Zone() != "" ||
		!(ip.IsLoopback() || ip.IsGlobalUnicast()) || !dbNamePattern.MatchString(d.Name) ||
		!identifierPattern.MatchString(d.Schema) || strings.HasPrefix(d.Schema, "pg_") ||
		d.Schema == "public" || d.Schema == "information_schema" ||
		!identifierPattern.MatchString(d.User) || d.Password == "" ||
		strings.ContainsRune(d.Password, 0) {
		return d, errInvalidTarget
	}
	if d.Host != "" {
		if strings.ContainsAny(d.Host, " \t\r\n\x00/") {
			return d, errInvalidTarget
		}
	}
	if needRuntime && (!identifierPattern.MatchString(d.RuntimeUser) || d.RuntimePassword == "" || strings.ContainsRune(d.RuntimePassword, 0)) {
		return d, errInvalidTarget
	}
	if d.CA == "" && d.CAFile != "" {
		pem, err := readSecretFile(d.CAFile, 64<<10)
		if err != nil || len(pem) == 0 {
			return d, errInvalidTarget
		}
		d.CA = string(pem)
	}
	if d.TLS == "" {
		if ip.IsLoopback() && d.CA == "" && d.Host == "" {
			d.TLS = "disable"
		} else {
			d.TLS = "verify-full"
		}
	}
	if d.TLS != "disable" && d.TLS != "verify-full" {
		return d, errInvalidTarget
	}
	if d.TLS == "disable" && (!ip.IsLoopback() || d.CA != "") {
		return d, errInvalidTarget
	}
	return d, nil
}

func (d DBTarget) hostName() string {
	if d.Host != "" {
		return d.Host
	}
	address, _ := netip.ParseAddrPort(d.Address)
	return address.Addr().Unmap().String()
}

func (d DBTarget) tlsSSLMode() pq.SSLMode {
	if d.TLS == "disable" {
		return pq.SSLModeDisable
	}
	return pq.SSLModeVerifyFull
}

func validSchemaName(schema string) bool {
	return identifierPattern.MatchString(schema) && !strings.HasPrefix(schema, "pg_") &&
		schema != "public" && schema != "information_schema"
}

func validRoleName(role string) bool {
	return len(role) > 0 && len(role) <= 63 && !strings.ContainsAny(role, "\x00\r\n") &&
		identifierPattern.MatchString(role)
}

func openPQ(cfg pq.Config, caPEM string) (*sql.DB, func(), error) {
	cleanup := func() {}
	if caPEM != "" && cfg.SSLMode != pq.SSLModeDisable {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(caPEM)) || strings.Contains(caPEM, "PRIVATE KEY") {
			return nil, nil, errInvalidTarget
		}
		id := "ds-backup-" + randomToken()
		if err := pq.RegisterTLSConfig(id, &tls.Config{RootCAs: pool, ServerName: cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return nil, nil, errInvalidTarget
		}
		cfg.SSLRootCert = ""
		cfg.SSLMode = pq.SSLMode("pqgo-" + id)
		cleanup = func() { pq.RegisterTLSConfig(id, nil) }
	}
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		cleanup()
		return nil, nil, errInvalidTarget
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(4)
	db.SetConnMaxLifetime(5 * time.Minute)
	return db, func() { db.Close(); cleanup() }, nil
}

func (d DBTarget) openSQL(runtime bool) (*sql.DB, func(), error) {
	cfg := pq.Config{
		Host: d.hostName(), Hostaddr: mustAddr(d.Address).Addr().Unmap(), Port: mustAddr(d.Address).Port(),
		Database: d.Name, User: d.User, Password: d.Password,
		SSLMode: d.tlsSSLMode(), SSLRootCert: "system", SSLSNI: true,
		ConnectTimeout: 5 * time.Second, ApplicationName: "ds-panel-backup",
		Runtime: map[string]string{"search_path": "pg_catalog," + pq.QuoteIdentifier(d.Schema), "statement_timeout": "30000", "lock_timeout": "10000"},
	}
	if runtime {
		cfg.User, cfg.Password = d.RuntimeUser, d.RuntimePassword
	}
	if cfg.SSLMode == pq.SSLModeDisable {
		cfg.SSLRootCert = ""
	}
	return openPQ(cfg, d.CA)
}

func mustAddr(s string) netip.AddrPort {
	ap, _ := netip.ParseAddrPort(s)
	return ap
}

func randomToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func findPGTool(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	matches, _ := filepath.Glob(filepath.Join("/usr/lib/postgresql", "*", "bin", name))
	sort.Strings(matches)
	if len(matches) > 0 {
		return matches[len(matches)-1], nil
	}
	return "", errors.New("PostgreSQL client tool not found: " + name)
}

type cappedWriter struct {
	buf bytes.Buffer
	max int
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if rem := w.max - w.buf.Len(); rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		w.buf.Write(p)
	}
	return n, nil
}

func runPGTool(ctx context.Context, tool string, d DBTarget, args []string, workDir string) error {
	bin, err := findPGTool(tool)
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(workDir, ".pg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0700); err != nil {
		return err
	}
	pgHost := d.hostName()
	if d.TLS == "disable" {
		pgHost = mustAddr(d.Address).Addr().Unmap().String()
	}
	passFile := filepath.Join(tmpDir, "pgpass")
	var lines strings.Builder
	seenHosts := map[string]bool{}
	for _, h := range []string{pgHost, mustAddr(d.Address).Addr().Unmap().String()} {
		if seenHosts[h] {
			continue
		}
		seenHosts[h] = true
		fmt.Fprintf(&lines, "%s:%d:%s:%s:%s\n", pgpassEscape(h), int(dPort(d.Address)), pgpassEscape(d.Name), pgpassEscape(d.User), pgpassEscape(d.Password))
	}
	if err := writePrivateNew(passFile, []byte(lines.String())); err != nil {
		return err
	}

	env := []string{}
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(key), "PG") {
			continue
		}
		env = append(env, kv)
	}
	port := strconv.Itoa(int(dPort(d.Address)))
	env = append(env,
		"PGHOST="+pgHost,
		"PGHOSTADDR="+mustAddr(d.Address).Addr().Unmap().String(),
		"PGPORT="+port,
		"PGDATABASE="+d.Name,
		"PGUSER="+d.User,
		"PGPASSFILE="+passFile,
		"PGAPPNAME=ds-panel-backup",
		"PGCONNECT_TIMEOUT=5",
		"PGSSLMODE="+string(d.tlsSSLMode()),
		"PGCLIENTENCODING=UTF8",
		"LC_ALL=C",
	)
	if d.tlsSSLMode() != pq.SSLModeDisable {
		if d.CAFile != "" {
			env = append(env, "PGSSLROOTCERT="+d.CAFile)
		} else {
			caPath := filepath.Join(tmpDir, "ca.pem")
			if err := writePrivateNew(caPath, []byte(d.CA)); err != nil {
				return err
			}
			env = append(env, "PGSSLROOTCERT="+caPath)
		}
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Stdout = io.Discard
	cmd.Stderr = &cappedWriter{max: 16 << 10}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w (%s)", errPGTool, tool)
	}
	return nil
}

func dPort(address string) uint16 {
	ap, _ := netip.ParseAddrPort(address)
	return ap.Port()
}

func pgpassEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `:`, `\:`)
}

func pgDump(ctx context.Context, d DBTarget, schema, dest, workDir string) error {
	args := []string{
		"--format=custom", "--compress=6", "--no-owner", "--no-privileges",
		"--schema=" + schema, "--dbname=" + d.Name, "--file=" + dest,
	}
	if err := runPGTool(ctx, "pg_dump", d, args, workDir); err != nil {
		return err
	}
	if err := os.Chmod(dest, 0600); err != nil {
		return err
	}
	info, err := os.Stat(dest)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errPGTool
	}
	return nil
}

func pgRestore(ctx context.Context, d DBTarget, dumpPath, workDir string) error {
	args := []string{
		"--exit-on-error", "--single-transaction", "--no-owner", "--no-privileges",
		"--dbname=" + d.Name, dumpPath,
	}
	return runPGTool(ctx, "pg_restore", d, args, workDir)
}

// grantsSpec preserves the exact table/column privilege surface of the runtime
// principal without depending on cluster role names surviving a restore.
type grantsSpec struct {
	SchemaGrants   []string                       `json:"schemaGrants"`
	TableGrants    map[string][]string            `json:"tableGrants"`
	ColumnGrants   map[string]map[string][]string `json:"columnGrants"`
	SequenceGrants map[string][]string            `json:"sequenceGrants,omitempty"`
}

var tablePrivs = map[string]bool{"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true, "TRUNCATE": true, "REFERENCES": true, "TRIGGER": true}
var colPrivs = map[string]bool{"SELECT": true, "INSERT": true, "UPDATE": true, "REFERENCES": true}
var seqPrivs = map[string]bool{"USAGE": true, "SELECT": true, "UPDATE": true}
var schemaPrivs = map[string]bool{"USAGE": true, "CREATE": true}

func collectGrants(ctx context.Context, db *sql.DB, schema, runtimeUser string) (grantsSpec, error) {
	g := grantsSpec{
		TableGrants:  map[string][]string{},
		ColumnGrants: map[string]map[string][]string{},
	}
	if !validRoleName(runtimeUser) || !validSchemaName(schema) {
		return g, errInvalidTarget
	}
	var roleExists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM pg_roles WHERE rolname=$1)", runtimeUser).Scan(&roleExists); err != nil || !roleExists {
		return g, errors.New("source runtime role not found")
	}
	rows, err := db.QueryContext(ctx, `SELECT v.p FROM unnest(ARRAY['USAGE','CREATE']) AS v(p)
 WHERE has_schema_privilege($1, $2, v.p)`, runtimeUser, schema)
	if err != nil {
		return g, errors.New("cannot inspect schema privileges")
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return g, err
		}
		if !schemaPrivs[p] {
			rows.Close()
			return g, errors.New("unsupported schema privilege")
		}
		g.SchemaGrants = append(g.SchemaGrants, p)
	}
	rows.Close()

	relRows, err := db.QueryContext(ctx, `SELECT c.relname, c.relkind::text
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=$1 AND c.relkind IN ('r','p','v','m','S') ORDER BY c.relname`, schema)
	if err != nil {
		return g, errors.New("cannot list schema relations")
	}
	type relInfo struct{ name, kind string }
	var rels []relInfo
	for relRows.Next() {
		var r relInfo
		if err := relRows.Scan(&r.name, &r.kind); err != nil {
			relRows.Close()
			return g, err
		}
		if strings.ContainsRune(r.name, 0) {
			relRows.Close()
			return g, errors.New("unsupported relation name")
		}
		rels = append(rels, r)
	}
	relRows.Close()
	if err := relRows.Err(); err != nil {
		return g, err
	}

	for _, r := range rels {
		qualified := pq.QuoteIdentifier(schema) + "." + pq.QuoteIdentifier(r.name)
		if r.kind == "S" {
			rows, err := db.QueryContext(ctx, `SELECT v.p FROM unnest(ARRAY['USAGE','SELECT','UPDATE']) AS v(p)
 WHERE has_sequence_privilege($1, $2, v.p)`, runtimeUser, qualified)
			if err != nil {
				return g, errors.New("cannot inspect sequence privileges")
			}
			for rows.Next() {
				var p string
				if err := rows.Scan(&p); err != nil {
					rows.Close()
					return g, err
				}
				if !seqPrivs[p] {
					rows.Close()
					return g, errors.New("unsupported sequence privilege")
				}
				if g.SequenceGrants == nil {
					g.SequenceGrants = map[string][]string{}
				}
				g.SequenceGrants[r.name] = append(g.SequenceGrants[r.name], p)
			}
			rows.Close()
			continue
		}

		rows, err := db.QueryContext(ctx, `SELECT v.p FROM unnest(ARRAY['SELECT','INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER']) AS v(p)
 WHERE has_table_privilege($1, $2, v.p)`, runtimeUser, qualified)
		if err != nil {
			return g, errors.New("cannot inspect table privileges")
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return g, err
			}
			if !tablePrivs[p] {
				rows.Close()
				return g, errors.New("unsupported table privilege")
			}
			g.TableGrants[r.name] = append(g.TableGrants[r.name], p)
		}
		rows.Close()

		rows, err = db.QueryContext(ctx, `SELECT a.attname, v.p FROM pg_attribute a,
 unnest(ARRAY['SELECT','INSERT','UPDATE','REFERENCES']) AS v(p)
 WHERE a.attrelid=$1::regclass AND a.attnum>0 AND NOT a.attisdropped
   AND has_column_privilege($2, $1, a.attname, v.p)
   AND NOT has_table_privilege($2, $1, v.p) ORDER BY a.attname`, qualified, runtimeUser)
		if err != nil {
			return g, errors.New("cannot inspect column privileges")
		}
		for rows.Next() {
			var col, p string
			if err := rows.Scan(&col, &p); err != nil {
				rows.Close()
				return g, err
			}
			if !colPrivs[p] || strings.ContainsRune(col, 0) {
				rows.Close()
				return g, errors.New("unsupported column privilege")
			}
			if g.ColumnGrants[r.name] == nil {
				g.ColumnGrants[r.name] = map[string][]string{}
			}
			g.ColumnGrants[r.name][col] = append(g.ColumnGrants[r.name][col], p)
		}
		rows.Close()
	}
	sort.Strings(g.SchemaGrants)
	return g, nil
}

func applyGrants(ctx context.Context, db *sql.DB, schema, runtimeUser string, g grantsSpec) error {
	if !validRoleName(runtimeUser) || !validSchemaName(schema) {
		return errInvalidTarget
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qs := pq.QuoteIdentifier(schema)
	qr := pq.QuoteIdentifier(runtimeUser)
	exec := func(stmt string, args ...any) error {
		_, err := tx.ExecContext(ctx, stmt, args...)
		return err
	}
	if err := exec("REVOKE ALL ON SCHEMA " + qs + " FROM PUBLIC"); err != nil {
		return err
	}
	if err := exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + qs + " FROM PUBLIC"); err != nil {
		return err
	}
	for _, p := range dedupSorted(g.SchemaGrants) {
		if !schemaPrivs[p] {
			return errors.New("invalid schema privilege in archive")
		}
		if err := exec("GRANT " + p + " ON SCHEMA " + qs + " TO " + qr); err != nil {
			return err
		}
	}
	applyRel := func(rel, kind string, privs []string, allowed map[string]bool) error {
		if rel == "" || strings.ContainsRune(rel, 0) || len(privs) == 0 {
			return nil
		}
		parts := dedupSorted(privs)
		for _, p := range parts {
			if !allowed[p] {
				return errors.New("invalid relation privilege in archive")
			}
		}
		return exec("GRANT " + strings.Join(parts, ", ") + " ON " + kind + " " + qs + "." + pq.QuoteIdentifier(rel) + " TO " + qr)
	}
	tableNames := make([]string, 0, len(g.TableGrants))
	for rel := range g.TableGrants {
		tableNames = append(tableNames, rel)
	}
	sort.Strings(tableNames)
	for _, rel := range tableNames {
		if err := applyRel(rel, "TABLE", g.TableGrants[rel], tablePrivs); err != nil {
			return err
		}
	}
	seqNames := make([]string, 0, len(g.SequenceGrants))
	for rel := range g.SequenceGrants {
		seqNames = append(seqNames, rel)
	}
	sort.Strings(seqNames)
	for _, rel := range seqNames {
		if err := applyRel(rel, "SEQUENCE", g.SequenceGrants[rel], seqPrivs); err != nil {
			return err
		}
	}
	colTables := make([]string, 0, len(g.ColumnGrants))
	for rel := range g.ColumnGrants {
		colTables = append(colTables, rel)
	}
	sort.Strings(colTables)
	for _, rel := range colTables {
		// Group columns by single privilege type so column lists bind unambiguously.
		byPriv := map[string][]string{}
		for col, privs := range g.ColumnGrants[rel] {
			if col == "" || strings.ContainsRune(col, 0) {
				return errors.New("invalid column name in archive")
			}
			for _, p := range privs {
				if !colPrivs[p] {
					return errors.New("invalid column privilege in archive")
				}
				byPriv[p] = append(byPriv[p], col)
			}
		}
		privNames := make([]string, 0, len(byPriv))
		for p := range byPriv {
			privNames = append(privNames, p)
		}
		sort.Strings(privNames)
		for _, p := range privNames {
			cols := dedupSorted(byPriv[p])
			quoted := make([]string, 0, len(cols))
			for _, c := range cols {
				quoted = append(quoted, pq.QuoteIdentifier(c))
			}
			if err := exec("GRANT " + p + " (" + strings.Join(quoted, ", ") + ") ON TABLE " + qs + "." + pq.QuoteIdentifier(rel) + " TO " + qr); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func dedupSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	res := out[:1]
	for _, s := range out[1:] {
		if s != res[len(res)-1] {
			res = append(res, s)
		}
	}
	return res
}

// JSON layout mirrors install's sealed runtime configuration so Deployment
// and Vault can consume restored state without weakening any checks.
type markerJSON struct {
	SiteID      string    `json:"siteId"`
	InstallID   string    `json:"installId"`
	DBIdentity  string    `json:"dbIdentity"`
	InstalledAt time.Time `json:"installedAt"`
}

type connectionJSON struct {
	Address  string
	Host     string
	Name     string
	Schema   string
	User     string
	Password string
	TLS      string
	CA       string
}

type settingsJSON struct {
	Name     string `json:"name"`
	Origin   string `json:"origin"`
	Timezone string `json:"timezone"`
	Currency string `json:"currency"`
	Mode     string `json:"mode"`
}

type runtimeConfigJSON struct {
	Marker     markerJSON
	Connection connectionJSON
	Settings   settingsJSON
	ClaimID    string
}

type envelopeJSON struct {
	Version             int
	SiteID, InstallID   string
	WrappedKey, Payload []byte
}

func (e envelopeJSON) aad(use string) []byte {
	return []byte(fmt.Sprintf("ds-panel/%s/%s/%s/v%d", e.SiteID, e.InstallID, use, e.Version))
}

func envelopeAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("root key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func sealRuntimeEnvelope(root []byte, cfg runtimeConfigJSON) ([]byte, error) {
	wrapping, err := envelopeAEAD(root)
	if err != nil {
		return nil, err
	}
	dek := make([]byte, 32)
	defer clear(dek)
	if _, err := rand.Read(dek); err != nil {
		return nil, err
	}
	data, err := envelopeAEAD(dek)
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	e := envelopeJSON{Version: 1, SiteID: cfg.Marker.SiteID, InstallID: cfg.Marker.InstallID}
	e.WrappedKey = wrapping.Seal(nil, nil, dek, e.aad("runtime-dek"))
	e.Payload = data.Seal(nil, nil, plain, e.aad("runtime-config"))
	return json.Marshal(e)
}

func unsealRuntimeEnvelope(root, b []byte) (runtimeConfigJSON, error) {
	var cfg runtimeConfigJSON
	var e envelopeJSON
	if json.Unmarshal(b, &e) != nil || e.Version != 1 || !uuidPattern.MatchString(e.SiteID) || !uuidPattern.MatchString(e.InstallID) {
		return cfg, errors.New("invalid runtime configuration envelope")
	}
	wrapping, err := envelopeAEAD(root)
	if err != nil {
		return cfg, err
	}
	dek, err := wrapping.Open(nil, nil, e.WrappedKey, e.aad("runtime-dek"))
	if err != nil {
		return cfg, errors.New("cannot open runtime configuration")
	}
	defer clear(dek)
	data, err := envelopeAEAD(dek)
	if err != nil {
		return cfg, err
	}
	plain, err := data.Open(nil, nil, e.Payload, e.aad("runtime-config"))
	if err != nil {
		return cfg, errors.New("cannot open runtime configuration")
	}
	defer clear(plain)
	if json.Unmarshal(plain, &cfg) != nil || cfg.Marker.SiteID != e.SiteID || cfg.Marker.InstallID != e.InstallID ||
		!uuidPattern.MatchString(cfg.ClaimID) || !hexSumPattern.MatchString(cfg.Marker.DBIdentity) || !validSchemaName(cfg.Connection.Schema) {
		return cfg, errors.New("invalid runtime configuration payload")
	}
	return cfg, nil
}

func openConnectionSQL(c connectionJSON) (*sql.DB, func(), error) {
	d := DBTarget{
		Address: c.Address, Host: c.Host, Name: c.Name, Schema: c.Schema,
		User: c.User, Password: c.Password, RuntimeUser: c.User, RuntimePassword: c.Password,
		TLS: c.TLS, CA: c.CA,
	}
	dp, err := d.prepare(true)
	if err != nil {
		return nil, nil, err
	}
	return dp.openSQL(true)
}

func secureCompareHex(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(a)), []byte(strings.ToLower(b))) == 1
}

func writePrivateNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

func writePrivateAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-private-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

func validOrigin(origin string) bool {
	if origin == "" || len(origin) > 256 || strings.ContainsAny(origin, " \t\r\n\x00") {
		return false
	}
	return strings.HasPrefix(origin, "http://") || strings.HasPrefix(origin, "https://")
}
