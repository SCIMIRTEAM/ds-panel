// Command pgfixture owns one disposable database for an embedded browser test.
// Only non-secret metadata travels over stdout. Closing stdin releases the fixture.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"ds-panel/internal/testpg"
)

func main() {
	if len(os.Args) != 2 {
		panic("expected a private temporary directory")
	}
	f, err := testpg.Open(os.Getenv("DS_TEST_PG_DSN"))
	if err != nil {
		panic(err)
	}
	defer f.Close()
	for name, value := range map[string]string{"migrate": f.MigrationPassword, "run": f.RuntimePassword} {
		path := filepath.Join(os.Args[1], name)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			panic("invalid fixture path")
		}
		defer os.Remove(path)
		if _, err := file.WriteString(value); err != nil {
			panic("fixture write failed")
		}
		file.Close()
	}
	json.NewEncoder(os.Stdout).Encode(map[string]string{
		"DS_DB_ADDR": f.Address, "DS_DB_NAME": f.Name, "DS_DB_USER": f.Migration, "DS_DB_RUNTIME_USER": f.Runtime,
		"DS_DB_PASSWORD_FILE": filepath.Join(os.Args[1], "migrate"), "DS_DB_RUNTIME_PASSWORD_FILE": filepath.Join(os.Args[1], "run")})
	commands := bufio.NewScanner(os.Stdin)
	for commands.Scan() {
		switch commands.Text() {
		case "hold-jobs":
			if _, err := f.DB.Exec("ALTER TABLE ds_panel.jobs ALTER COLUMN run_at SET DEFAULT clock_timestamp()+interval '1 day'"); err != nil {
				panic("queue fixture")
			}
			fmt.Println("held")
		case "release-jobs":
			var ready bool
			if f.DB.QueryRow("SELECT count(*)=2 AND bool_and(status='queued' AND attempts=0) FROM ds_panel.jobs").Scan(&ready) != nil || !ready {
				panic("expected pending jobs")
			}
			if _, err := f.DB.Exec(`ALTER TABLE ds_panel.jobs ALTER COLUMN run_at SET DEFAULT clock_timestamp();
 UPDATE ds_panel.jobs SET run_at=now();
 UPDATE ds_panel.jobs SET status='running',lease_token=1,attempts=1,lease_until=now()-interval '1 second' WHERE subscriber='timeline';
 UPDATE ds_panel.event_deliveries SET state='running',attempts=1 WHERE subscriber='timeline'`); err != nil {
				panic("queue fixture")
			}
			fmt.Println("released")
		case "expire-quotes":
			if _, err := f.DB.Exec("UPDATE ds_panel.quotes SET expires_at=now()"); err != nil {
				panic("quote fixture")
			}
			fmt.Println("expired")
		}
	}
	var owners int
	if f.DB.QueryRow("SELECT count(*) FROM ds_panel.users u JOIN ds_panel.user_roles ur ON ur.user_id=u.id JOIN ds_panel.roles r ON r.id=ur.role_id WHERE r.code='owner'").Scan(&owners) == nil {
		fmt.Println(owners)
	}
}
