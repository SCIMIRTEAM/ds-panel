package install

import (
	"crypto/rand"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

func TestChecksAndCleanup(t *testing.T) {
	store := testStore(t)
	if _, err := store.Init(time.Now()); err != nil {
		t.Fatal(err)
	}
	inspector := Inspector{Store: store, Origin: "http://127.0.0.1"}
	rows := inspector.Run(t.Context())
	if len(rows) != 9 {
		t.Fatal("missing checks")
	}
	for _, c := range rows {
		if c.ID == "database" {
			if c.Status != Block || c.Fix == "" {
				t.Error("missing database should block")
			}
		} else if c.Status == Block || c.Reason == "" {
			t.Errorf("check failed: %s", c.ID)
		}
	}
	entries, err := os.ReadDir(store.Data)
	if err != nil || len(entries) != 1 || entries[0].Name() != "state" {
		t.Fatal("probe residue")
	}
	if runtime.GOOS == "linux" {
		if err := os.Chmod(store.Data, 0500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(store.Data, 0700)
		access, _, atomic := dataChecks(store.Data)
		if access.Status != Block || atomic.Status != Block || atomic.Fix == "" || access.Fix == "" {
			t.Fatal("read-only directory not blocked")
		}
		if err := os.Chmod(store.KeyFile, 0644); err != nil {
			t.Fatal(err)
		}
		if store.keyCheck().Status != Block {
			t.Error("public root key accepted")
		}
	}
	a, space, rename := dataChecks(filepath.Join(store.Data, "absent"))
	if a.Status != Block || space.Status != Block || rename.Status != Block {
		t.Fatal("absent directory")
	}
	if clockCheck(time.Unix(0, 0)).Status != Block {
		t.Fatal("invalid system clock")
	}
}

func TestDatabaseTargetAndRedaction(t *testing.T) {
	d := Database{User: "probe", Name: "postgres", PasswordFile: filepath.Join(t.TempDir(), "credential")}
	for _, bad := range []string{"", "localhost:5432", "169.254.169.254:80", "[fe80::1]:80", "0.0.0.0:5432", "192.0.2.1:0", "127.0.0.1:5432,192.0.2.2:5432"} {
		d.Address = bad
		if _, err := d.config(); err == nil {
			t.Fatal("invalid destination accepted")
		}
	}
	d.Address = "192.0.2.1:5432"
	d.TLSName = "db.example.invalid"
	cfg, err := d.config()
	if err != nil || cfg.SSLMode != pq.SSLModeVerifyFull || cfg.Hostaddr.String() != "192.0.2.1" || cfg.Host != d.TLSName {
		t.Fatal("external endpoint is not pinned")
	}
	secret := rand.Text()
	if err := writeNew(d.PasswordFile, []byte(secret)); err != nil {
		t.Fatal(err)
	}
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d.Address = socket.Addr().String()
	socket.Close()
	result := d.check(t.Context())
	body, _ := json.Marshal(result)
	if result.Status != Block || result.Fix == "" || strings.Contains(string(body), secret) || strings.Contains(string(body), d.Address) {
		t.Fatal("database error not sanitized")
	}
}

func TestLivePostgres(t *testing.T) {
	if os.Getenv("DS_TEST_DB_ADDR") == "" {
		t.Skip("no opt-in local PostgreSQL")
	}
	db := Database{Address: os.Getenv("DS_TEST_DB_ADDR"), Name: "postgres", User: os.Getenv("DS_TEST_DB_USER"), PasswordFile: os.Getenv("DS_TEST_DB_PASSWORD_FILE")}
	if row := db.check(t.Context()); row.Status != Pass {
		t.Fatalf("read-only probe failed: %s", row.Reason)
	}
}
