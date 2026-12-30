package upgrade

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"net/netip"
	"strings"
	"time"

	"ds-panel/internal/install"
	"github.com/lib/pq"
)

func writeAuditDirect(ctx context.Context, info install.DBInfo, action, target, outcome string, meta map[string]any) error {
	ap, err := netip.ParseAddrPort(info.Address)
	if err != nil {
		return err
	}
	host := info.Host
	if host == "" {
		host = ap.Addr().Unmap().String()
	}
	sslMode := pq.SSLModeVerifyFull
	rootCert := "system"
	if info.TLS == "disable" {
		sslMode = pq.SSLModeDisable
		rootCert = ""
	}
	cfg := pq.Config{
		Host:            host,
		Hostaddr:        ap.Addr().Unmap(),
		Port:            ap.Port(),
		Database:        info.Name,
		User:            info.User,
		Password:        info.Password,
		SSLMode:         sslMode,
		SSLRootCert:     rootCert,
		SSLSNI:          true,
		ConnectTimeout:  3 * time.Second,
		ApplicationName: "ds-panel-upgrade",
		Runtime: map[string]string{
			"search_path":       "pg_catalog," + pq.QuoteIdentifier(info.Schema),
			"statement_timeout": "3000",
		},
	}
	var tlsID string
	if info.CA != "" && sslMode != pq.SSLModeDisable {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(info.CA)) || strings.Contains(info.CA, "PRIVATE KEY") {
			return nil
		}
		tlsID = "ds-upg-" + randomID()
		if err := pq.RegisterTLSConfig(tlsID, &tls.Config{RootCAs: pool, ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
		defer pq.RegisterTLSConfig(tlsID, nil)
		cfg.SSLRootCert = ""
		cfg.SSLMode = pq.SSLMode("pqgo-" + tlsID)
	}
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return err
	}
	db := sql.OpenDB(connector)
	defer db.Close()

	actx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if meta == nil {
		meta = map[string]any{}
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		metaBytes = []byte("{}")
	}
	if target == "" {
		target = "site"
	}
	_, err = db.ExecContext(actx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES($1,$2,$3,gen_random_uuid(),$4::jsonb)`, action, target, outcome, string(metaBytes))
	return err
}
