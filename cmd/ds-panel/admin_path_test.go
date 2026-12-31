package main

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
)

func TestAdminPathCLIValidation(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"admin-path", "unknown"}, &out); err == nil {
		t.Fatal("accepted unknown admin-path subcommand")
	}
	if err := run(t.Context(), []string{"admin-path", "set"}, &out); err == nil {
		t.Fatal("accepted set without value")
	}
	if err := run(t.Context(), []string{"admin-path", "set", "/login"}, &out); err == nil || !strings.Contains(err.Error(), "admin_path_reserved") {
		t.Fatalf("expected reserved path error, got %v", err)
	}
	if err := run(t.Context(), []string{"admin-path", "set", "bad"}, &out); err == nil || !strings.Contains(err.Error(), "bad_admin_path") {
		t.Fatalf("expected invalid path error, got %v", err)
	}
	if err := run(t.Context(), []string{"serve", "--admin-path", "/login"}, &out); err == nil {
		t.Fatal("serve accepted reserved --admin-path")
	}
}

func TestAdminPathCLILive(t *testing.T) {
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	keyFile := filepath.Join(root, "keys", "root.key")
	writeCred := func(name, val string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(val), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	store := install.Store{Data: dataDir, KeyFile: keyFile}
	code, err := store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	gate := install.NewGate(store)
	sess, csrf, err := gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	flow := &install.Flow{
		Gate:    gate,
		Origin:  "http://127.0.0.1:8080",
		Domains: acmetest.NewInstallManager(t),
		Bundled: install.Database{
			Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
			PasswordFile: writeCred("mig.pass", pg.MigrationPassword), RuntimePasswordFile: writeCred("run.pass", pg.RuntimePassword),
		},
	}
	ref, err := flow.CheckDatabase(t.Context(), sess, csrf, install.DatabaseInput{Kind: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flow.BindDomain(t.Context(), sess, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	if _, err := flow.CheckAdminPath(sess, csrf, ref, "/xyz-manage"); err != nil {
		t.Fatal(err)
	}
	pwd := rand.Text() + "!1Aa"
	rev, err := flow.Prepare(t.Context(), sess, csrf, ref, install.SiteInput{
		Settings: install.Settings{
			Name: "CLI Site", Origin: flow.Origin, Timezone: "UTC", Currency: "CNY",
			Mode: "demo", Domain: acmetest.Host, AdminPath: "/xyz-manage",
		},
		Email: "owner@example.invalid", Password: pwd, Confirm: pwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := flow.Submit(t.Context(), sess, csrf, rev.RequestID); err != nil {
		t.Fatal(err)
	}

	invoke := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), append([]string{"admin-path"}, args...), &out); err != nil {
			t.Fatalf("admin-path %v failed: %v", args, err)
		}
		return strings.TrimSpace(out.String())
	}

	if got := invoke("--data", dataDir, "--key-file", keyFile); got != "/xyz-manage" {
		t.Fatalf("got %q, want /xyz-manage", got)
	}
	if got := invoke("set", "/ops_panel", "--data", dataDir, "--key-file", keyFile); !strings.Contains(got, "/ops_panel") {
		t.Fatalf("unexpected set output: %q", got)
	}
	if got := invoke("--data", dataDir, "--key-file", keyFile); got != "/ops_panel" {
		t.Fatalf("after set got %q, want /ops_panel", got)
	}
	if got := invoke("reset", "--data", dataDir, "--key-file", keyFile); !strings.Contains(got, "/admin") {
		t.Fatalf("unexpected reset output: %q", got)
	}
	if got := invoke("--data", dataDir, "--key-file", keyFile); got != "/admin" {
		t.Fatalf("after reset got %q, want /admin", got)
	}
}
