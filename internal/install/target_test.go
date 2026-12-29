package install

import (
	"crypto/rand"
	"net/netip"
	"os"
	"testing"

	"ds-panel/internal/testpg"
)

func fixture(t *testing.T) (*testpg.Fixture, target) {
	t.Helper()
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set DS_TEST_PG_DSN to a disposable loopback test cluster")
	}
	f, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	addr := netip.MustParseAddrPort(f.Address)
	form := DatabaseInput{Kind: "external", Host: addr.Addr().String(), Port: int(addr.Port()), Name: f.Name, Schema: "panel",
		MigrationUser: f.Migration, MigrationPassword: f.MigrationPassword, RuntimeUser: f.Runtime, RuntimePassword: f.RuntimePassword, TLS: "disable"}
	db, err := (Database{}).resolve(form, ExternalTarget{Address: f.Address, Name: f.Name})
	if err != nil {
		t.Fatal(err)
	}
	return f, db
}
func TestTargetBoundary(t *testing.T) {
	policy := ExternalTarget{"192.0.2.1:5432", "db.example.invalid", "app"}
	input := DatabaseInput{Kind: "external", Host: policy.Host, Port: 5432, Name: policy.Name, Schema: "panel",
		MigrationUser: "migration", MigrationPassword: rand.Text(), RuntimeUser: "runtime", RuntimePassword: rand.Text(), TLS: "verify-full"}
	if _, err := (Database{}).resolve(input, policy); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*DatabaseInput){
		func(i *DatabaseInput) { i.Host = "127.0.0.1" }, func(i *DatabaseInput) { i.Port++ }, func(i *DatabaseInput) { i.Name += "x" },
		func(i *DatabaseInput) { i.Schema = "pg_catalog" }, func(i *DatabaseInput) { i.TLS = "disable" }, func(i *DatabaseInput) { i.Kind = "bundled" },
	} {
		bad := input
		change(&bad)
		if _, err := (Database{}).resolve(bad, policy); err == nil {
			t.Fatal("accepted unsafe database settings")
		}
	}
}
func TestLiveValidation(t *testing.T) {
	f, db := fixture(t)
	validate := func(want error) {
		t.Helper()
		if _, err := db.validated(t.Context(), nil); err != want {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
	run := func(stmt string) {
		t.Helper()
		if _, err := f.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	validate(nil)
	run("GRANT CREATE ON DATABASE " + f.Name + " TO " + f.Runtime)
	validate(ErrInput("runtime_privileges"))
	run("REVOKE CREATE ON DATABASE " + f.Name + " FROM " + f.Runtime)
	run("ALTER DATABASE " + f.Name + " CONNECTION LIMIT 1")
	validate(ErrInput("db_quota"))
	run("ALTER DATABASE " + f.Name + " CONNECTION LIMIT -1")
	run("CREATE SCHEMA panel")
	validate(ErrInput("migration_privileges"))
	run("ALTER SCHEMA panel OWNER TO " + f.Migration)
	validate(nil)
	run("CREATE TYPE panel.extra AS ENUM ('x')")
	validate(ErrInput("not_empty"))
}

func TestLiveCertificate(t *testing.T) {
	caPath, name := os.Getenv("DS_TEST_PG_CA_FILE"), os.Getenv("DS_TEST_PG_TLS_NAME")
	if caPath == "" || name == "" {
		t.Skip("requires a test TLS certificate and host")
	}
	_, db := fixture(t)
	ca, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*connection{&db.migration, &db.runtime} {
		c.TLS, c.Host, c.CA = "verify-full", name, string(ca)
	}
	if _, err := db.validated(t.Context(), nil); err != nil {
		t.Fatal("trusted CA refused", err)
	}
	db.runtime.Host = "wrong.example.invalid"
	if _, err := db.validated(t.Context(), nil); err == nil {
		t.Fatal("accepted mismatched certificate name")
	}
}
