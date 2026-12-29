package backup

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ds-panel/internal/install"
	"github.com/lib/pq"
)

type RestoreOptions struct {
	ArchivePath      string
	DataDir          string
	TargetKeyFile    string // site root key for target (created 0600 outside DataDir if absent)
	PassphraseFile   string
	KeyFile          string // decryption key file when backup used --key-file
	AllowUnencrypted bool
	DB               DBTarget
	Origin           string // optional origin override; default keeps source origin
	Now              time.Time
}

func Restore(ctx context.Context, opts RestoreOptions) (*Manifest, error) {
	km := keyMaterial{passphraseFile: opts.PassphraseFile, keyFile: opts.KeyFile, allowUnencrypted: opts.AllowUnencrypted}
	if km.passphraseFile != "" && km.keyFile != "" {
		return nil, errors.New("specify either passphrase-file or key-file, not both")
	}
	if opts.Origin != "" && !validOrigin(opts.Origin) {
		return nil, errors.New("invalid origin override")
	}
	archiveAbs, err := filepath.Abs(opts.ArchivePath)
	if err != nil {
		return nil, err
	}
	archiveInfo, err := os.Lstat(archiveAbs)
	if err != nil || !archiveInfo.Mode().IsRegular() {
		return nil, errors.New("backup archive is missing or not a regular file")
	}
	targetDataAbs, err := filepath.Abs(opts.DataDir)
	if err != nil || targetDataAbs == "/" || targetDataAbs == "." {
		return nil, errors.New("invalid target data directory")
	}
	if info, err := os.Lstat(targetDataAbs); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, errors.New("target data directory must be a real directory")
		}
		entries, err := os.ReadDir(targetDataAbs)
		if err != nil || len(entries) != 0 {
			return nil, errors.New("refusing to overwrite non-empty target data directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("cannot inspect target data directory")
	}

	targetKeyPath := opts.TargetKeyFile
	if targetKeyPath == "" {
		targetKeyPath = targetDataAbs + ".root.key"
	}
	targetKeyPath, err = filepath.Abs(targetKeyPath)
	if err != nil || isWithinDir(targetDataAbs, targetKeyPath) {
		return nil, errors.New("site root key must be outside target data directory")
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	tmpRoot, err := os.MkdirTemp("", "ds-restore-verify-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpRoot)
	if err := os.Chmod(tmpRoot, 0700); err != nil {
		return nil, err
	}

	payloadPath := filepath.Join(tmpRoot, "payload.tar")
	if err := decryptOrCopyPayload(archiveAbs, payloadPath, km); err != nil {
		return nil, err
	}
	contentDir := filepath.Join(tmpRoot, "content")
	if err := os.MkdirAll(contentDir, 0700); err != nil {
		return nil, err
	}
	if err := extractTar(payloadPath, contentDir); err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(contentDir, manifestEntry)
	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil || !manifestInfo.Mode().IsRegular() || manifestInfo.Size() > 64<<20 {
		return nil, errors.New("manifest.json missing or too large")
	}
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	manifestSum := sha256Hex(manifestBytes)

	m, grants, err := verifyArchiveContents(contentDir, manifestBytes)
	if err != nil {
		return nil, err
	}

	rd := opts.DB
	if rd.Schema == "" {
		rd.Schema = m.Schema
	}
	if rd.Schema != m.Schema {
		return nil, errors.New("target schema must match backup schema")
	}
	rd, err = rd.prepare(true)
	if err != nil {
		return nil, err
	}

	tDB, closeTDB, err := rd.openSQL(false)
	if err != nil {
		return nil, err
	}
	defer closeTDB()
	if err := tDB.PingContext(ctx); err != nil {
		return nil, errors.New("target database is unreachable")
	}
	occupied, err := targetDatabaseOccupied(ctx, tDB, rd.Schema)
	if err != nil || occupied {
		return nil, errors.New("target database is not empty")
	}

	rDB, closeRDB, err := rd.openSQL(true)
	if err != nil {
		return nil, err
	}
	defer closeRDB()
	if err := rDB.PingContext(ctx); err != nil {
		return nil, errors.New("target runtime database credentials are invalid")
	}
	if err := checkRuntimeRoleSafe(ctx, rDB); err != nil {
		return nil, err
	}

	// Archive and targets verified. Everything below runs in restore-paused isolation.
	if err := os.MkdirAll(filepath.Join(targetDataAbs, "state"), 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(targetDataAbs, 0700); err != nil {
		return nil, err
	}
	if err := writePauseMarker(targetDataAbs, PauseMarker{
		PausedAt: now, SourceSHA256: manifestSum,
		Reason: "isolated restore: outbound delivery, payment callbacks and scheduled jobs paused",
	}); err != nil {
		return nil, err
	}
	manifestJSON, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if err := writePrivateAtomic(filepath.Join(targetDataAbs, "state", manifestSnapshot), manifestJSON); err != nil {
		return nil, err
	}

	if err := pgRestore(ctx, rd, filepath.Join(contentDir, dumpEntry), tmpRoot); err != nil {
		return nil, err
	}
	if err := applyGrants(ctx, tDB, rd.Schema, rd.RuntimeUser, grants); err != nil {
		return nil, errors.New("cannot apply runtime privileges on restored database")
	}
	qs := pq.QuoteIdentifier(rd.Schema)
	qr := pq.QuoteIdentifier(rd.RuntimeUser)
	if _, err := tDB.ExecContext(ctx, "GRANT USAGE ON SCHEMA "+qs+" TO "+qr); err != nil {
		return nil, errors.New("cannot grant schema usage to runtime role")
	}

	conn := connectionJSON{
		Address: rd.Address, Host: rd.hostName(), Name: rd.Name, Schema: rd.Schema,
		User: rd.RuntimeUser, Password: rd.RuntimePassword, TLS: rd.TLS, CA: rd.CA,
	}
	dbIdentity, err := runtimeDBIdentity(ctx, rDB, conn)
	if err != nil {
		return nil, err
	}
	if _, err := tDB.ExecContext(ctx, "UPDATE "+qs+".installation SET db_identity=$1 WHERE singleton", dbIdentity); err != nil {
		return nil, errors.New("cannot update restored database identity")
	}
	if opts.Origin != "" {
		res, err := tDB.ExecContext(ctx, "UPDATE "+qs+".site_settings SET value=$1, revision=revision+1 WHERE key='origin'", opts.Origin)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil, errors.New("site_settings origin row missing")
		}
	}

	var siteID, installID string
	var installedAt time.Time
	if err := tDB.QueryRowContext(ctx, "SELECT site_id::text, install_id::text, installed_at FROM "+qs+".installation WHERE singleton").
		Scan(&siteID, &installID, &installedAt); err != nil || siteID != m.SiteID || !uuidPattern.MatchString(installID) {
		return nil, errors.New("restored installation marker mismatch")
	}
	settingsRaw := map[string]string{}
	sRows, err := tDB.QueryContext(ctx, "SELECT key, value FROM "+qs+".site_settings")
	if err != nil {
		return nil, err
	}
	for sRows.Next() {
		var k, v string
		if err := sRows.Scan(&k, &v); err != nil {
			sRows.Close()
			return nil, err
		}
		settingsRaw[k] = v
	}
	sRows.Close()
	settings := readOriginSettings(settingsRaw)
	if opts.Origin != "" {
		settings.Origin = opts.Origin
	}
	if !validSettings(settings) {
		return nil, errors.New("restored site settings are invalid")
	}

	names := make([]string, 0, len(m.Files))
	for name := range m.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !strings.HasPrefix(name, dataPrefix) {
			continue
		}
		rel := strings.TrimPrefix(name, dataPrefix)
		if _, err := cleanArchiveName(rel); err != nil {
			return nil, err
		}
		if excludedDataFile(rel) || rel == "state/runtime.enc" || rel == "state/install.lock" {
			continue
		}
		src := filepath.Join(contentDir, dataPrefix, filepath.FromSlash(rel))
		dst := filepath.Join(targetDataAbs, filepath.FromSlash(rel))
		if !isWithinDir(targetDataAbs, dst) {
			return nil, errors.New("archive path escaped target data directory")
		}
		if err := copyFilePrivate(src, dst); err != nil {
			return nil, err
		}
	}

	rootKey, err := prepareTargetRootKey(targetKeyPath)
	if err != nil {
		return nil, err
	}
	defer clear(rootKey)
	marker := markerJSON{SiteID: siteID, InstallID: installID, DBIdentity: dbIdentity, InstalledAt: installedAt.UTC()}
	cfg := runtimeConfigJSON{Marker: marker, Connection: conn, Settings: settings, ClaimID: newUUID()}
	sealed, err := sealRuntimeEnvelope(rootKey, cfg)
	if err != nil {
		return nil, err
	}
	if err := writePrivateAtomic(filepath.Join(targetDataAbs, "state", "bootstrap.guard"), nil); err != nil {
		return nil, err
	}
	markerBytes, err := json.Marshal(marker)
	if err != nil {
		return nil, err
	}
	if err := writePrivateAtomic(filepath.Join(targetDataAbs, "state", "install.lock"), markerBytes); err != nil {
		return nil, err
	}
	if err := writePrivateAtomic(filepath.Join(targetDataAbs, "state", "runtime.enc"), sealed); err != nil {
		return nil, err
	}
	// Re-record the final pause metadata after all restore files are in place.
	if err := writePauseMarker(targetDataAbs, PauseMarker{
		PausedAt: now, SourceSHA256: manifestSum,
		Reason: "isolated restore: outbound delivery, payment callbacks and scheduled jobs paused",
	}); err != nil {
		return nil, err
	}

	if err := verifyConsistency(ctx, targetDataAbs, targetKeyPath, m, tDB, settings.Origin); err != nil {
		return nil, err
	}
	return m, nil
}

// Resume verifies restored site consistency before clearing the isolation marker.
func Resume(ctx context.Context, dataDir, rootKeyFile string) error {
	if !Paused(dataDir) {
		return nil
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	keyAbs, err := filepath.Abs(rootKeyFile)
	if err != nil {
		return err
	}
	root, err := readRootKey(keyAbs)
	if err != nil {
		return err
	}
	defer clear(root)
	encBytes, err := readPrivateMode(filepath.Join(dataAbs, "state", "runtime.enc"), 4<<20)
	if err != nil {
		return errors.New("restored runtime.enc is unreadable")
	}
	cfg, err := unsealRuntimeEnvelope(root, encBytes)
	if err != nil {
		return err
	}
	snapBytes, err := readPrivateMode(filepath.Join(dataAbs, "state", manifestSnapshot), 64<<20)
	if err != nil {
		return errors.New("restore manifest snapshot is missing")
	}
	var m Manifest
	if json.Unmarshal(snapBytes, &m) != nil || m.FormatVersion != FormatVersion {
		return errors.New("restore manifest snapshot is invalid")
	}
	db, closeDB, err := openConnectionSQL(cfg.Connection)
	if err != nil {
		return err
	}
	defer closeDB()
	if err := db.PingContext(ctx); err != nil {
		return errors.New("restored database is unreachable")
	}
	if err := verifyConsistency(ctx, dataAbs, keyAbs, &m, db, cfg.Settings.Origin); err != nil {
		return err
	}
	if err := os.Remove(pausePath(dataAbs)); err != nil {
		return errors.New("cannot remove restore pause marker")
	}
	if d, err := os.Open(dataAbs); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

func verifyConsistency(ctx context.Context, dataDir, rootKeyPath string, m *Manifest, db *sql.DB, origin string) error {
	qs := pq.QuoteIdentifier(m.Schema)
	var siteID string
	if err := db.QueryRowContext(ctx, "SELECT site_id::text FROM "+qs+".installation WHERE singleton").Scan(&siteID); err != nil || siteID != m.SiteID {
		return errors.New("consistency check failed: site_id mismatch")
	}
	migs, err := collectMigrations(ctx, db, m.Schema)
	if err != nil || len(migs) != len(m.Migrations) || len(migs) != m.SchemaVersion {
		return errors.New("consistency check failed: schema_migrations mismatch")
	}
	for i := range migs {
		if migs[i] != m.Migrations[i] {
			return errors.New("consistency check failed: schema_migrations checksum mismatch")
		}
	}
	anomalies, err := ledgerAnomalyCount(ctx, db, m.Schema)
	if err != nil || anomalies != 0 {
		return errors.New("consistency check failed: double-entry ledger imbalance")
	}
	ledgerSum, err := collectLedgerSummary(ctx, db, m.Schema)
	if err != nil || ledgerSum.Accounts != m.Ledger.Accounts || ledgerSum.Entries != m.Ledger.Entries ||
		len(ledgerSum.BalanceByCurrency) != len(m.Ledger.BalanceByCurrency) {
		return errors.New("consistency check failed: ledger summary mismatch")
	}
	for cur, bal := range m.Ledger.BalanceByCurrency {
		if ledgerSum.BalanceByCurrency[cur] != bal {
			return errors.New("consistency check failed: currency balance total mismatch")
		}
	}
	pending, err := collectPendingSummary(ctx, db, m.Schema)
	if err != nil || pending != m.Pending {
		return errors.New("consistency check failed: pending operation counts mismatch")
	}

	for _, rel := range []string{"state/runtime.enc", "state/install.lock", "state/bootstrap.guard", PauseFileName} {
		if _, err := readPrivateMode(filepath.Join(dataDir, filepath.FromSlash(rel)), 64<<20); err != nil {
			return errors.New("consistency check failed: required data directory file missing")
		}
	}
	for name, expected := range m.Files {
		if !strings.HasPrefix(name, dataPrefix) {
			continue
		}
		rel := strings.TrimPrefix(name, dataPrefix)
		if excludedDataFile(rel) || rel == "state/runtime.enc" || rel == "state/install.lock" {
			continue
		}
		p := filepath.Join(dataDir, filepath.FromSlash(rel))
		if !isWithinDir(dataDir, p) {
			return errors.New("consistency check failed: unsafe restored file path")
		}
		got, err := digestFile(p)
		if err != nil || got.Size != expected.Size || !secureCompareHex(got.SHA256, expected.SHA256) {
			return errors.New("consistency check failed: restored attachment/plugin checksum mismatch")
		}
	}

	dep := &install.Deployment{Store: install.Store{Data: dataDir, KeyFile: rootKeyPath}, Origin: origin}
	defer dep.Close()
	run, err := dep.Current(ctx)
	if err != nil || run == nil || run.SiteID != m.SiteID {
		return errors.New("consistency check failed: restored runtime deployment verification failed")
	}
	return nil
}

func decryptOrCopyPayload(archiveAbs, payloadPath string, km keyMaterial) error {
	in, err := os.Open(archiveAbs)
	if err != nil {
		return err
	}
	defer in.Close()
	br := bufio.NewReader(in)
	head, err := br.Peek(len(formatMagic))
	if err != nil {
		return errors.New("backup archive is unreadable or truncated")
	}
	encrypted := isEncryptedPrefix(head)
	out, err := os.OpenFile(payloadPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if err := out.Chmod(0600); err != nil {
		return err
	}
	if encrypted {
		if km.passphraseFile == "" && km.keyFile == "" {
			return errors.New("encrypted backup requires --passphrase-file or --key-file")
		}
		if err := readEncrypted(out, br, km); err != nil {
			if err != ErrCrypto {
				return err
			}
			return ErrCrypto
		}
	} else {
		if km.passphraseFile != "" || km.keyFile != "" {
			return errors.New("backup archive is not encrypted; omit decryption key options")
		}
		if _, err := io.Copy(out, br); err != nil {
			return err
		}
	}
	return out.Sync()
}

func extractTar(payloadPath, contentDir string) error {
	f, err := os.Open(payloadPath)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	seen := map[string]bool{}
	const maxEntries = 1000000
	for count := 0; ; count++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("invalid tar payload in backup")
		}
		if count >= maxEntries {
			return errors.New("archive contains too many entries")
		}
		name, err := cleanArchiveName(hdr.Name)
		if err != nil {
			return err
		}
		if seen[name] {
			return errors.New("duplicate archive entry")
		}
		seen[name] = true
		if hdr.Size < 0 || hdr.Size > 1<<40 {
			return errors.New("archive entry size out of range")
		}
		dst := filepath.Join(contentDir, filepath.FromSlash(name))
		if !isWithinDir(contentDir, dst) {
			return errors.New("archive entry escaped extraction directory")
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0700); err != nil {
				return err
			}
			continue
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
				return err
			}
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			n, copyErr := io.CopyN(out, tr, hdr.Size)
			chmodErr := out.Chmod(0600)
			closeErr := out.Close()
			if copyErr != nil || n != hdr.Size || chmodErr != nil || closeErr != nil {
				return errors.New("truncated archive entry")
			}
		default:
			return errors.New("archive contains unsupported entry type (links/devices rejected)")
		}
	}
	return nil
}

func verifyArchiveContents(contentDir string, manifestBytes []byte) (*Manifest, grantsSpec, error) {
	var g grantsSpec
	var m Manifest
	if json.Unmarshal(manifestBytes, &m) != nil {
		return nil, g, errors.New("manifest.json is not valid JSON")
	}
	if m.FormatVersion != FormatVersion || m.SiteID == "" || !validSchemaName(m.Schema) || m.CreatedAt.IsZero() ||
		m.SchemaVersion < 1 || m.SchemaVersion > 10000 || len(m.Migrations) != m.SchemaVersion ||
		m.Files == nil || m.Ledger.BalanceByCurrency == nil {
		return nil, g, errors.New("manifest format or version fields invalid")
	}
	for i, rec := range m.Migrations {
		if rec.Version != i+1 || !hexSumPattern.MatchString(rec.Checksum) {
			return nil, g, errors.New("manifest schema_migrations entries invalid")
		}
	}
	if _, ok := m.Files[dumpEntry]; !ok {
		return nil, g, errors.New("manifest missing database dump entry")
	}
	if _, ok := m.Files[grantsEntry]; !ok {
		return nil, g, errors.New("manifest missing grants entry")
	}
	for name, fd := range m.Files {
		if _, err := cleanArchiveName(name); err != nil || name == manifestEntry {
			return nil, g, errors.New("manifest file entry name invalid")
		}
		if strings.HasPrefix(name, dataPrefix) {
			rel := strings.TrimPrefix(name, dataPrefix)
			if rel == "" || strings.HasSuffix(rel, ".key") {
				return nil, g, errors.New("manifest contains forbidden key or data entry")
			}
		}
		if !hexSumPattern.MatchString(fd.SHA256) || fd.Size < 0 {
			return nil, g, errors.New("manifest file digest invalid")
		}
		p := filepath.Join(contentDir, filepath.FromSlash(name))
		got, err := digestFile(p)
		if err != nil || got.Size != fd.Size || !secureCompareHex(got.SHA256, fd.SHA256) {
			return nil, g, errors.New("archive file checksum verification failed")
		}
	}

	expectedOnDisk := map[string]bool{manifestEntry: true}
	for name := range m.Files {
		expectedOnDisk[name] = true
	}
	err := filepath.WalkDir(contentDir, func(p string, de fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(contentDir, p)
		if err != nil || p == contentDir {
			return err
		}
		slash := filepath.ToSlash(rel)
		if de.IsDir() {
			if strings.Contains(slash, "..") {
				return errors.New("invalid extracted directory")
			}
			return nil
		}
		if !de.Type().IsRegular() || !expectedOnDisk[slash] {
			return errors.New("unexpected or non-regular file in extracted archive")
		}
		return nil
	})
	if err != nil {
		return nil, g, err
	}

	grantsBytes, err := os.ReadFile(filepath.Join(contentDir, grantsEntry))
	if err != nil || json.Unmarshal(grantsBytes, &g) != nil {
		return nil, g, errors.New("grants.json is invalid")
	}
	return &m, g, nil
}

func targetDatabaseOccupied(ctx context.Context, db *sql.DB, schema string) (bool, error) {
	var occupied bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM pg_namespace n JOIN pg_depend d ON d.refobjid=n.oid AND d.refclassid='pg_namespace'::regclass
 WHERE n.nspname=$1) OR EXISTS(
 SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=$1 OR (n.nspname !~ '^pg_' AND n.nspname<>'information_schema'
   AND c.relname IN ('installation','users','orders','ledger_entries','service_operations')))`, schema).Scan(&occupied)
	return occupied, err
}

func checkRuntimeRoleSafe(ctx context.Context, db *sql.DB) error {
	var safe bool
	err := db.QueryRowContext(ctx, `SELECT NOT (current_setting('default_transaction_read_only')::boolean
  OR rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls
  OR has_database_privilege(current_database(),'CREATE,TEMP')
  OR EXISTS(SELECT FROM pg_database WHERE datdba=r.oid)
  OR EXISTS(SELECT FROM pg_namespace WHERE nspowner=r.oid)
  OR EXISTS(SELECT FROM pg_auth_members WHERE member=r.oid)
  OR EXISTS(SELECT FROM pg_roles r2 WHERE r2.rolname<>current_user AND pg_has_role(current_user, r2.oid, 'MEMBER')))
  FROM pg_roles r WHERE rolname=current_user`).Scan(&safe)
	if err != nil || !safe {
		return errors.New("target runtime role has unsafe privileges")
	}
	return nil
}

func runtimeDBIdentity(ctx context.Context, rdb *sql.DB, c connectionJSON) (string, error) {
	var oid, role, user, database string
	var version int
	var encoding string
	err := rdb.QueryRowContext(ctx, `SELECT d.oid::text, r.oid::text, current_user, current_database(),
  current_setting('server_version_num')::int,current_setting('server_encoding')
  FROM pg_database d,pg_roles r WHERE d.datname=current_database() AND r.rolname=current_user`).Scan(&oid, &role, &user, &database, &version, &encoding)
	if err != nil || user != c.User || database != c.Name || version < 150000 || encoding != "UTF8" {
		return "", errors.New("restored runtime database identity query failed")
	}
	sum := sha256Hex([]byte(fmt.Sprintf("%s/%s/%s/%s/%s/%s", c.Address, c.Host, c.Name, oid, c.Schema, role)))
	return sum, nil
}

func prepareTargetRootKey(path string) ([]byte, error) {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("target root key path is not a regular file")
		}
		if err := os.Chmod(path, 0600); err != nil {
			return nil, errors.New("cannot restrict target root key permissions")
		}
		b, err := readRootKey(path)
		if err != nil {
			return nil, err
		}
		return b, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := writePrivateNew(path, key); err != nil {
		return nil, errors.New("cannot create target root key")
	}
	return key, nil
}

func readRootKey(path string) ([]byte, error) {
	b, err := readPrivateMode(path, 64)
	if err != nil || len(b) != 32 {
		return nil, errors.New("root key must be a 32-byte file readable only by owner (0400/0600)")
	}
	return b, nil
}

func readPrivateMode(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, errors.New("file is missing or permissions are not private")
	}
	return readSecretFile(path, limit)
}

func copyFilePrivate(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-restore-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	_, copyErr := io.Copy(tmp, in)
	if copyErr == nil {
		copyErr = tmp.Sync()
	}
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		return errors.New("cannot write restored file")
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0600)
}
