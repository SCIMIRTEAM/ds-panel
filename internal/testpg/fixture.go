// Package testpg provisions disposable databases on an explicitly selected
// loopback PostgreSQL test cluster. It is never imported by the application.
package testpg

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net"
	"strconv"
	"strings"

	"github.com/lib/pq"
)

type Fixture struct {
	Address, Name, Migration, Runtime, MigrationPassword, RuntimePassword string
	DB                                                                    *sql.DB `json:"-"`
	admin                                                                 *sql.DB
}

func Open(dsn string) (*Fixture, error) {
	cfg, err := pq.NewConfig(dsn)
	if err != nil || dsn == "" || len(cfg.Multi) != 0 {
		return nil, errors.New("invalid test database configuration")
	}
	host := cfg.Host
	if cfg.Hostaddr.IsValid() {
		host = cfg.Hostaddr.String()
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	if !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("test cluster must use loopback TCP")
	}
	cfg.Host = host
	connect := func() *sql.DB { c, _ := pq.NewConnectorConfig(cfg); return sql.OpenDB(c) }
	name := "ds_" + strings.ToLower(rand.Text()[:14])
	f := &Fixture{
		Address: net.JoinHostPort(host, strconv.Itoa(int(cfg.Port))), Name: name, Migration: name + "_m", Runtime: name + "_r",
		MigrationPassword: rand.Text(), RuntimePassword: rand.Text(), admin: connect(),
	}
	for _, stmt := range []string{
		"CREATE ROLE " + f.Migration + " LOGIN PASSWORD " + pq.QuoteLiteral(f.MigrationPassword),
		"CREATE ROLE " + f.Runtime + " LOGIN PASSWORD " + pq.QuoteLiteral(f.RuntimePassword),
		"CREATE DATABASE " + name + " OWNER " + f.Migration + " TEMPLATE template0 ENCODING 'UTF8'",
		"REVOKE CREATE, TEMP ON DATABASE " + name + " FROM PUBLIC",
	} {
		if _, err = f.admin.Exec(stmt); err != nil {
			f.Close()
			return nil, errors.New("cannot provision test database and roles")
		}
	}
	cfg.Database = name
	f.DB = connect()
	if _, err = f.DB.Exec("REVOKE CREATE ON SCHEMA public FROM PUBLIC"); err != nil {
		f.Close()
		return nil, errors.New("cannot configure test schema")
	}
	return f, nil
}
func (f *Fixture) Close() {
	if f.DB != nil {
		f.DB.Close()
	}
	ctx := context.Background()
	f.admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+f.Name+" WITH (FORCE)")
	f.admin.ExecContext(ctx, "DROP ROLE IF EXISTS "+f.Runtime)
	f.admin.ExecContext(ctx, "DROP ROLE IF EXISTS "+f.Migration)
	f.admin.Close()
}
