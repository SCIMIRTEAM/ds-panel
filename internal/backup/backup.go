package backup

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"
)

const (
	manifestEntry = "manifest.json"
	dumpEntry     = "database.pgdump"
	grantsEntry   = "grants.json"
	dataPrefix    = "files/"
)

type BackupOptions struct {
	DataDir          string
	RootKeyFile      string // never archived; only used to exclude key material if misplaced
	OutPath          string
	PassphraseFile   string
	KeyFile          string // backup encryption key file (32-byte raw/hex/base64)
	AllowUnencrypted bool
	DB               DBTarget
	Now              time.Time
}

func Create(ctx context.Context, opts BackupOptions) (*Manifest, error) {
	km := keyMaterial{passphraseFile: opts.PassphraseFile, keyFile: opts.KeyFile, allowUnencrypted: opts.AllowUnencrypted}
	if err := km.validate(); err != nil {
		return nil, err
	}
	dataAbs, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(dataAbs); err != nil || !info.IsDir() {
		return nil, errors.New("data directory does not exist or is not a directory")
	}
	outAbs, err := filepath.Abs(opts.OutPath)
	if err != nil {
		return nil, err
	}
	if outAbs == dataAbs || isWithinDir(dataAbs, outAbs) {
		return nil, errors.New("backup output must be outside the data directory")
	}
	d, err := opts.DB.prepare(false)
	if err != nil {
		return nil, err
	}
	if !validRoleName(d.RuntimeUser) {
		return nil, errors.New("source runtime database user is required")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	if err := os.MkdirAll(filepath.Dir(outAbs), 0700); err != nil {
		return nil, err
	}
	workDir, err := os.MkdirTemp(filepath.Dir(outAbs), ".ds-backup-work-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	if err := os.Chmod(workDir, 0700); err != nil {
		return nil, err
	}

	db, closeDB, err := d.openSQL(false)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.New("source database is unreachable")
	}

	qs := pq.QuoteIdentifier(d.Schema)
	var siteID string
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, "SELECT site_id::text FROM "+qs+".installation WHERE singleton").Scan(&siteID)
	if err != nil {
		return nil, errors.New("source site installation record is missing")
	}
	migrations, err := collectMigrations(ctx, tx, d.Schema)
	if err != nil {
		return nil, err
	}
	ledgerSummary, err := collectLedgerSummary(ctx, tx, d.Schema)
	if err != nil {
		return nil, err
	}
	pendingSummary, err := collectPendingSummary(ctx, tx, d.Schema)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	grants, err := collectGrants(ctx, db, d.Schema, d.RuntimeUser)
	if err != nil {
		return nil, err
	}
	grantsBytes, err := json.Marshal(grants)
	if err != nil {
		return nil, err
	}
	grantsPath := filepath.Join(workDir, "grants.json")
	if err := writePrivateNew(grantsPath, grantsBytes); err != nil {
		return nil, err
	}

	dumpPath := filepath.Join(workDir, "database.pgdump")
	if err := pgDump(ctx, d, d.Schema, dumpPath, workDir); err != nil {
		return nil, err
	}

	files := map[string]FileDigest{}
	diskFiles := map[string]string{}
	for _, item := range []struct{ name, p string }{{dumpEntry, dumpPath}, {grantsEntry, grantsPath}} {
		digest, err := digestFile(item.p)
		if err != nil {
			return nil, err
		}
		files[item.name] = digest
		diskFiles[item.name] = item.p
	}

	exclude := map[string]bool{}
	for _, p := range []string{opts.RootKeyFile, opts.KeyFile, opts.PassphraseFile} {
		if p != "" {
			if abs, err := filepath.Abs(p); err == nil {
				exclude[abs] = true
			}
		}
	}
	err = filepath.WalkDir(dataAbs, func(p string, de fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if de.Type()&os.ModeSymlink != 0 {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if p == dataAbs {
			return nil
		}
		if exclude[p] {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if de.IsDir() {
			return nil
		}
		info, err := de.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dataAbs, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		if excludedDataFile(slashRel) {
			return nil
		}
		name := dataPrefix + slashRel
		digest, err := digestFile(p)
		if err != nil {
			return err
		}
		files[name] = digest
		diskFiles[name] = p
		return nil
	})
	if err != nil {
		return nil, err
	}

	manifest := &Manifest{
		FormatVersion: FormatVersion,
		CreatedAt:     now,
		SiteID:        siteID,
		Schema:        d.Schema,
		SchemaVersion: len(migrations),
		Migrations:    migrations,
		Ledger:        ledgerSummary,
		Pending:       pendingSummary,
		Files:         files,
		Encrypted:     opts.PassphraseFile != "" || opts.KeyFile != "",
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(workDir, "manifest.json")
	if err := writePrivateNew(manifestPath, manifestBytes); err != nil {
		return nil, err
	}
	diskFiles[manifestEntry] = manifestPath

	tarPath := filepath.Join(workDir, "payload.tar")
	if err := writeTarArchive(tarPath, manifestEntry, diskFiles, now); err != nil {
		return nil, err
	}

	tmpOut, err := os.CreateTemp(filepath.Dir(outAbs), ".ds-backup-out-*")
	if err != nil {
		return nil, err
	}
	tmpOutPath := tmpOut.Name()
	defer os.Remove(tmpOutPath)
	if err := tmpOut.Chmod(0600); err != nil {
		tmpOut.Close()
		return nil, err
	}
	tarIn, err := os.Open(tarPath)
	if err != nil {
		tmpOut.Close()
		return nil, err
	}
	hasher := sha256.New()
	var writeErr error
	if manifest.Encrypted {
		writeErr = writeEncrypted(io.MultiWriter(tmpOut, hasher), tarIn, km)
	} else {
		_, writeErr = io.Copy(io.MultiWriter(tmpOut, hasher), tarIn)
	}
	tarIn.Close()
	if writeErr == nil {
		writeErr = tmpOut.Sync()
	}
	closeErr := tmpOut.Close()
	if writeErr != nil || closeErr != nil {
		return nil, errors.New("cannot write backup archive")
	}
	if err := os.Rename(tmpOutPath, outAbs); err != nil {
		return nil, errors.New("cannot finalize backup archive")
	}
	if err := os.Chmod(outAbs, 0600); err != nil {
		return nil, err
	}

	lastInfo := LastBackupInfo{LastBackupAt: now, SiteID: siteID, ArchiveSHA256: hex.EncodeToString(hasher.Sum(nil)), Encrypted: manifest.Encrypted}
	if err := writeLastBackup(dataAbs, lastInfo); err != nil {
		return nil, err
	}
	return manifest, nil
}

func excludedDataFile(slashRel string) bool {
	switch slashRel {
	case PauseFileName, LastBackupFileName, "state/" + manifestSnapshot, "state/bootstrap.guard", "state/bootstrap.json", "state/install.pending":
		return true
	}
	if strings.HasPrefix(slashRel, "upgrade/") && slashRel != "upgrade/settings.json" && slashRel != "upgrade/history.json" {
		return true
	}
	base := path.Base(slashRel)
	if strings.HasSuffix(base, ".key") || strings.HasPrefix(base, ".tmp-") || strings.HasPrefix(base, ".ds-") {
		return true
	}
	return false
}

func writeTarArchive(tarPath, manifestName string, diskFiles map[string]string, now time.Time) error {
	f, err := os.OpenFile(tarPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	tw := tar.NewWriter(f)
	names := make([]string, 0, len(diskFiles))
	for name := range diskFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	writeOne := func(name, src string) error {
		if _, err := cleanArchiveName(name); err != nil {
			return err
		}
		st, err := os.Stat(src)
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("archive source file missing")
		}
		hdr := &tar.Header{Name: name, Mode: 0600, Size: st.Size(), ModTime: now.UTC(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		n, err := io.CopyN(tw, in, st.Size())
		if err != nil || n != st.Size() {
			return errors.New("archive source file changed while reading")
		}
		return nil
	}
	if _, ok := diskFiles[manifestName]; !ok {
		return errors.New("manifest missing from archive")
	}
	if err := writeOne(manifestName, diskFiles[manifestName]); err != nil {
		return err
	}
	for _, name := range names {
		if name == manifestName {
			continue
		}
		if err := writeOne(name, diskFiles[name]); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return f.Sync()
}

func digestFile(p string) (FileDigest, error) {
	f, err := os.Open(p)
	if err != nil {
		return FileDigest{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return FileDigest{}, errors.New("expected regular file")
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil || n != st.Size() {
		return FileDigest{}, errors.New("file changed while hashing")
	}
	return FileDigest{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}, nil
}

func cleanArchiveName(name string) (string, error) {
	if name == "" || len(name) > 4096 || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") {
		return "", errors.New("unsafe archive entry path")
	}
	if len(name) >= 2 && name[1] == ':' {
		return "", errors.New("unsafe archive entry path")
	}
	cleaned := path.Clean(name)
	if cleaned != name || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, "/../") || strings.HasSuffix(name, "/..") {
		return "", errors.New("unsafe archive entry path traversal")
	}
	rel := filepath.FromSlash(name)
	if !filepath.IsLocal(rel) {
		return "", errors.New("archive entry path is not local")
	}
	return name, nil
}

func isWithinDir(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func readOriginSettings(raw map[string]string) settingsJSON {
	return settingsJSON{Name: raw["name"], Origin: raw["origin"], Timezone: raw["timezone"], Currency: raw["currency"], Mode: raw["environment"]}
}

func validSettings(s settingsJSON) bool {
	if s.Name == "" || len([]rune(s.Name)) > 80 || strings.IndexFunc(s.Name, func(r rune) bool { return r < 32 || r == 127 }) != -1 {
		return false
	}
	if !validOrigin(s.Origin) || s.Timezone == "" || s.Timezone == "Local" {
		return false
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return false
	}
	switch s.Currency {
	case "CNY", "USD", "EUR", "HKD", "JPY", "KRW", "SGD", "GBP", "TWD":
	default:
		return false
	}
	return s.Mode == "demo" || s.Mode == "production"
}
