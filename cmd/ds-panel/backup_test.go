package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
)

func TestCLIBackupRestoreAndResume(t *testing.T) {
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	ctx := t.Context()
	root := t.TempDir()
	write0600 := func(content string) string {
		f, err := os.CreateTemp(t.TempDir(), "pw")
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Chmod(0600)
		_, _ = f.WriteString(content)
		f.Close()
		return f.Name()
	}

	store := install.Store{Data: filepath.Join(root, "data"), KeyFile: filepath.Join(root, "keys", "root.key")}
	code, err := store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	gate := install.NewGate(store)
	sess, csrf, err := gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	dbCfg := install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: write0600(pg.MigrationPassword), RuntimePasswordFile: write0600(pg.RuntimePassword), Schema: "ds_panel",
	}
	flow := &install.Flow{Gate: gate, Bundled: dbCfg, Origin: "http://127.0.0.1:8080"}
	ref, err := flow.CheckDatabase(ctx, sess, csrf, install.DatabaseInput{Kind: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	pw := "CliPassw0rd!99xyz"
	flow.Domains = acmetest.NewInstallManager(t)
	if _, err := flow.BindDomain(ctx, sess, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	rev, err := flow.Prepare(ctx, sess, csrf, ref, install.SiteInput{
		Settings: install.Settings{Domain: acmetest.Host, Name: "CLISite", Origin: "http://127.0.0.1:8080", Timezone: "UTC", Currency: "USD", Mode: "demo"},
		Email:    "cli@example.invalid", Password: pw, Confirm: pw,
	})
	if err != nil || flow.Submit(ctx, sess, csrf, rev.RequestID) != nil {
		t.Fatalf("CLI fixture install failed: %v", err)
	}

	dbFlags := func(address, name, mig, migPass, rt string) []string {
		return []string{
			"--db-addr", address, "--db-name", name, "--db-schema", "ds_panel",
			"--db-user", mig, "--db-password-file", write0600(migPass),
			"--db-runtime-user", rt, "--db-sslmode", "disable",
		}
	}
	rtPassFlag := func(rtPass string) []string { return []string{"--db-runtime-password-file", write0600(rtPass)} }

	// Missing encryption options must fail without archive.
	plainOut := filepath.Join(t.TempDir(), "plain.dsbak")
	var buf bytes.Buffer
	args := append([]string{"backup", "--data", store.Data, "--out", plainOut, "--allow-unencrypted=false"}, dbFlags(pg.Address, pg.Name, pg.Migration, pg.MigrationPassword, pg.Runtime)...)
	if err := run(ctx, args, &buf); err == nil {
		t.Fatal("CLI backup without encryption material or allow-unencrypted succeeded")
	}
	buf.Reset()
	args = append([]string{"backup", "--data", store.Data, "--out", plainOut, "--allow-unencrypted"}, dbFlags(pg.Address, pg.Name, pg.Migration, pg.MigrationPassword, pg.Runtime)...)
	if err := run(ctx, args, &buf); err != nil {
		t.Fatalf("CLI unencrypted backup failed: %v", err)
	}
	if !strings.Contains(buf.String(), "WARNING") || !strings.Contains(buf.String(), "敏感业务数据") {
		t.Fatalf("unencrypted warning missing: %s", buf.String())
	}
	if st, _ := os.Stat(plainOut); st == nil || st.Mode().Perm() != 0600 {
		t.Fatal("CLI archive permissions not 0600")
	}

	// Encrypted CLI backup via passphrase file.
	passFile := write0600("cli-backup-secret-pass\n")
	encOut := filepath.Join(t.TempDir(), "enc.dsbak")
	buf.Reset()
	args = append([]string{"backup", "--data", store.Data, "--out", encOut, "--passphrase-file", passFile}, dbFlags(pg.Address, pg.Name, pg.Migration, pg.MigrationPassword, pg.Runtime)...)
	if err := run(ctx, args, &buf); err != nil {
		t.Fatalf("CLI encrypted backup failed: %v", err)
	}
	if strings.Contains(buf.String(), "WARNING") || !strings.Contains(buf.String(), "encrypted=true") {
		t.Fatalf("encrypted backup output unexpected: %s", buf.String())
	}

	// Restore via CLI into a fresh DB and fresh data dir.
	pg2, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg2.Close()
	targetData := filepath.Join(t.TempDir(), "restored")
	targetKey := filepath.Join(t.TempDir(), "site-root.key")
	buf.Reset()
	args = append([]string{
		"restore", "--file", encOut, "--data", targetData, "--passphrase-file", passFile, "--target-key-file", targetKey,
	}, append(dbFlags(pg2.Address, pg2.Name, pg2.Migration, pg2.MigrationPassword, pg2.Runtime), rtPassFlag(pg2.RuntimePassword)...)...)
	if err := run(ctx, args, &buf); err != nil {
		t.Fatalf("CLI restore failed: %v", err)
	}
	if !strings.Contains(buf.String(), "restore complete (paused)") || !backup.Paused(targetData) {
		t.Fatal("CLI restore did not leave site paused")
	}
	if st, _ := os.Stat(filepath.Join(targetData, backup.PauseFileName)); st == nil || st.Mode().Perm() != 0600 {
		t.Fatal("restore-paused.json not 0600")
	}

	// Wrong passphrase fails with non-zero error, never leaks password, leaves pause marker intact.
	wrongPass := write0600("wrong-pass\n")
	buf.Reset()
	badArgs := append([]string{
		"restore", "--file", encOut, "--data", filepath.Join(t.TempDir(), "unused"), "--passphrase-file", wrongPass, "--target-key-file", targetKey,
	}, append(dbFlags(pg2.Address, pg2.Name, pg2.Migration, pg2.MigrationPassword, pg2.Runtime), rtPassFlag(pg2.RuntimePassword)...)...)
	err = run(ctx, badArgs, &buf)
	if err == nil || strings.Contains(err.Error(), "wrong-pass") || strings.Contains(buf.String(), "restore complete") {
		t.Fatalf("wrong passphrase CLI outcome wrong: err=%v out=%s", err, buf.String())
	}

	// Resume via `restore --resume` and via `restore-resume` subcommand.
	buf.Reset()
	if err := run(ctx, []string{"restore", "--resume", "--data", targetData, "--site-key-file", targetKey}, &buf); err != nil {
		t.Fatalf("restore --resume failed: %v", err)
	}
	if backup.Paused(targetData) {
		t.Fatal("site still paused after restore --resume")
	}
	if err := os.WriteFile(filepath.Join(targetData, backup.PauseFileName), []byte(`{"pausedAt":"2026-01-01T00:00:00Z","reason":"test","sourceSha256":"`+strings.Repeat("a", 64)+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"restore-resume", "--data", targetData, "--site-key-file", targetKey}, &buf); err != nil {
		t.Fatalf("restore-resume command failed: %v", err)
	}
	if backup.Paused(targetData) {
		t.Fatal("site still paused after restore-resume command")
	}
}
