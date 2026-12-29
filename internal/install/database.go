package install

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Address is the single IP:port authorized by the operator. TLSName only
// selects the certificate identity. Neither DNS nor PG* variables pick a peer.
type Database struct {
	Schema, RuntimeUser, RuntimePasswordFile string
	Address                                  string
	Name                                     string
	User                                     string
	PasswordFile                             string
	TLSName                                  string
	CAFile                                   string
}

func (d Database) config() (pq.Config, error) {
	address, err := netip.ParseAddrPort(d.Address)
	ip := address.Addr().Unmap()
	if err != nil || address.Port() == 0 || ip.Zone() != "" ||
		!(ip.IsLoopback() || ip.IsGlobalUnicast()) || d.Name == "" || d.User == "" {
		return pq.Config{}, errors.New("invalid database target")
	}
	cfg := pq.Config{
		Host: ip.String(), Hostaddr: ip, Port: address.Port(), Database: d.Name, User: d.User,
		ApplicationName: "ds-panel-check", ConnectTimeout: 4 * time.Second,
		Runtime: map[string]string{"default_transaction_read_only": "on", "statement_timeout": "3000"},
		SSLMode: pq.SSLModeVerifyFull, SSLRootCert: "system", SSLSNI: true,
	}
	if d.TLSName != "" {
		cfg.Host = d.TLSName
	}
	if d.CAFile != "" {
		cfg.SSLRootCert = d.CAFile
	}
	if ip.IsLoopback() && d.TLSName == "" && d.CAFile == "" {
		cfg.SSLMode = pq.SSLModeDisable
		cfg.SSLRootCert = ""
	}
	return cfg, nil
}

func (d Database) check(ctx context.Context) Check {
	c := Check{"database", "PostgreSQL 连接", Block, "尚未配置有效的数据库目标。", "由本机操作者设置 DS_DB_ADDR（IP 和端口）、DS_DB_NAME、DS_DB_USER 和 DS_DB_PASSWORD_FILE 后重启服务。"}
	cfg, err := d.config()
	if err != nil || d.PasswordFile == "" {
		return c
	}
	secret, err := readPrivate(d.PasswordFile)
	cfg.Password = strings.TrimRight(string(secret), "\r\n")
	if err != nil || cfg.Password == "" {
		c.Reason, c.Fix = "数据库凭据文件不可读或权限不符合要求。", "将非空凭据文件以只读方式挂载到指定路径，仅允许服务账户读取。"
		return c
	}
	c.Reason, c.Fix = "数据库不可用或拒绝连接。", "检查数据库进程、授权 IP 与端口、数据库名和凭据。远端连接还需核对证书名称及 CA。"
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return c
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var readOnly bool
	if err := db.QueryRowContext(ctx, "SELECT current_setting('transaction_read_only')::boolean").Scan(&readOnly); err != nil || !readOnly {
		return c
	}
	c.Status, c.Reason, c.Fix = Pass, "已验证连接和只读会话。", ""
	return c
}
