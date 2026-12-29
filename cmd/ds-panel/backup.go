package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"ds-panel/internal/backup"
)

func readCredentialFile(path string) (string, error) {
	if path == "" {
		return "", errors.New("database password file is required")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", errors.New("database password file is unreadable")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("database password file is unreadable")
	}
	s := strings.TrimRight(string(b), "\r\n")
	if s == "" {
		return "", errors.New("database password file is empty")
	}
	return s, nil
}

func runBackup(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("backup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dataDir := flags.String("data", env("DATA_DIR", "data"), "installed site data directory")
	out := flags.String("out", "", "output backup archive path")
	passFile := flags.String("passphrase-file", env("BACKUP_PASSPHRASE_FILE", ""), "passphrase file for AES-256-GCM encryption")
	keyFile := flags.String("key-file", env("BACKUP_KEY_FILE", ""), "32-byte backup encryption key file")
	allowPlain := flags.Bool("allow-unencrypted", false, "explicitly allow unencrypted archive")
	rootKey := flags.String("root-key-file", env("KEY_FILE", "secrets/root.key"), "site root key path (never archived)")

	dbAddr := flags.String("db-addr", env("DB_ADDR", ""), "PostgreSQL IP:port")
	dbHost := flags.String("db-tls-name", env("DB_TLS_NAME", ""), "PostgreSQL TLS server name")
	dbName := flags.String("db-name", env("DB_NAME", ""), "PostgreSQL database name")
	dbSchema := flags.String("db-schema", env("DB_SCHEMA", "ds_panel"), "PostgreSQL schema name")
	dbUser := flags.String("db-user", env("DB_USER", ""), "PostgreSQL migration/dump user")
	dbPassFile := flags.String("db-password-file", env("DB_PASSWORD_FILE", ""), "PostgreSQL dump password file")
	dbRuntimeUser := flags.String("db-runtime-user", env("DB_RUNTIME_USER", ""), "PostgreSQL runtime user (for grants summary)")
	dbCAFile := flags.String("db-ca-file", env("DB_CA_FILE", ""), "CA certificate file for verify-full TLS")
	dbSSL := flags.String("db-sslmode", env("DB_SSLMODE", ""), "disable or verify-full (default auto)")

	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *out == "" {
		return errors.New("usage: ds-panel backup --data <dir> --out <archive> (--passphrase-file <file> | --key-file <key> | --allow-unencrypted) [--db-addr ... --db-name ... --db-user ... --db-password-file ... --db-runtime-user ...]")
	}
	pass, err := readCredentialFile(*dbPassFile)
	if err != nil {
		return err
	}
	manifest, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: *dataDir, RootKeyFile: *rootKey, OutPath: *out,
		PassphraseFile: *passFile, KeyFile: *keyFile, AllowUnencrypted: *allowPlain,
		DB: backup.DBTarget{
			Address: *dbAddr, Host: *dbHost, Name: *dbName, Schema: *dbSchema,
			User: *dbUser, Password: pass, RuntimeUser: *dbRuntimeUser,
			TLS: *dbSSL, CAFile: *dbCAFile,
		},
	})
	if err != nil {
		return fmt.Errorf("backup failed: %w", err)
	}
	if !manifest.Encrypted {
		fmt.Fprintln(stdout, "WARNING: unencrypted backup contains sensitive business data and private attachments (备份含敏感业务数据与私有附件); store it securely offline.")
	}
	fmt.Fprintf(stdout, "backup complete: site_id=%s schema_version=%d accounts=%d entries=%d pending_outbox=%d pending_upstream=%d files=%d encrypted=%t\n",
		manifest.SiteID, manifest.SchemaVersion, manifest.Ledger.Accounts, manifest.Ledger.Entries,
		manifest.Pending.OutboxJobs, manifest.Pending.UpstreamOperations, len(manifest.Files), manifest.Encrypted)
	return nil
}

func resolveResumeKey(dataDir, siteKey, targetKey string) string {
	candidates := []string{siteKey, targetKey, os.Getenv("DS_KEY_FILE"), "secrets/root.key", dataDir + ".root.key"}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if siteKey != "" {
		return siteKey
	}
	return dataDir + ".root.key"
}

func runRestore(ctx context.Context, command string, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dataDir := flags.String("data", env("DATA_DIR", "data"), "target (or restored) site data directory")
	archiveFile := flags.String("file", "", "backup archive to restore")
	resumeFlag := flags.Bool("resume", false, "verify consistency and resume a paused restored site")
	passFile := flags.String("passphrase-file", env("BACKUP_PASSPHRASE_FILE", ""), "passphrase file used to decrypt backup")
	decKeyFile := flags.String("key-file", env("BACKUP_KEY_FILE", ""), "decryption key file used to decrypt backup")
	allowPlain := flags.Bool("allow-unencrypted", false, "acknowledge unencrypted source archive")

	siteKeyFile := flags.String("site-key-file", "", "site root key file for --resume consistency checks (default DS_KEY_FILE, secrets/root.key or <data>.root.key)")
	targetKeyFile := flags.String("target-key-file", env("TARGET_KEY_FILE", ""), "target site root key path outside target data directory")
	origin := flags.String("origin", "", "optional site origin override on restored site")

	dbAddr := flags.String("db-addr", env("DB_ADDR", ""), "target PostgreSQL IP:port")
	dbHost := flags.String("db-tls-name", env("DB_TLS_NAME", ""), "target PostgreSQL TLS server name")
	dbName := flags.String("db-name", env("DB_NAME", ""), "target PostgreSQL database name")
	dbSchema := flags.String("db-schema", "", "target schema (defaults to backup schema)")
	dbUser := flags.String("db-user", env("DB_USER", ""), "target PostgreSQL migration user (restore)")
	dbPassFile := flags.String("db-password-file", env("DB_PASSWORD_FILE", ""), "target PostgreSQL migration password file")
	dbRuntimeUser := flags.String("db-runtime-user", env("DB_RUNTIME_USER", ""), "target PostgreSQL runtime user")
	dbRuntimePassFile := flags.String("db-runtime-password-file", env("DB_RUNTIME_PASSWORD_FILE", ""), "target PostgreSQL runtime password file")
	dbCAFile := flags.String("db-ca-file", env("DB_CA_FILE", ""), "target CA certificate file")
	dbSSL := flags.String("db-sslmode", env("DB_SSLMODE", ""), "target disable or verify-full (default auto)")

	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: ds-panel restore --file <archive> --data <dir> (--passphrase-file <file> | --key-file <key>) --db-addr ... --db-name ... --db-user ... --db-password-file ... --db-runtime-user ... --db-runtime-password-file ... [--target-key-file <path>]; or: ds-panel restore --resume --data <dir> [--site-key-file <path>]")
	}

	if *resumeFlag || command == "restore-resume" {
		rootKey := resolveResumeKey(*dataDir, *siteKeyFile, *targetKeyFile)
		if err := backup.Resume(ctx, *dataDir, rootKey); err != nil {
			return fmt.Errorf("resume failed: %w", err)
		}
		fmt.Fprintln(stdout, "restore resume complete: consistency checks passed and isolation marker removed")
		return nil
	}

	if *archiveFile == "" {
		return errors.New("restore requires --file <archive>")
	}
	pass, err := readCredentialFile(*dbPassFile)
	if err != nil {
		return err
	}
	rtPass, err := readCredentialFile(*dbRuntimePassFile)
	if err != nil {
		return err
	}
	manifest, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: *archiveFile, DataDir: *dataDir, TargetKeyFile: *targetKeyFile,
		PassphraseFile: *passFile, KeyFile: *decKeyFile, AllowUnencrypted: *allowPlain, Origin: *origin,
		DB: backup.DBTarget{
			Address: *dbAddr, Host: *dbHost, Name: *dbName, Schema: *dbSchema,
			User: *dbUser, Password: pass, RuntimeUser: *dbRuntimeUser, RuntimePassword: rtPass,
			TLS: *dbSSL, CAFile: *dbCAFile,
		},
	})
	if err != nil {
		return fmt.Errorf("restore failed: %w", err)
	}
	fmt.Fprintf(stdout, "restore complete (paused): site_id=%s accounts=%d entries=%d pending_outbox=%d pending_upstream=%d\n",
		manifest.SiteID, manifest.Ledger.Accounts, manifest.Ledger.Entries, manifest.Pending.OutboxJobs, manifest.Pending.UpstreamOperations)
	fmt.Fprintln(stdout, "site is in restore-paused isolation (workers, outbound jobs and payment callbacks disabled). After external reconciliation run: ds-panel restore --resume --data <dir> --site-key-file <site-root-key>")
	return nil
}
