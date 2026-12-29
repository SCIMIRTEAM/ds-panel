package backup

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/lib/pq"
)

const FormatVersion = 1

type MigrationRecord struct {
	Version  int    `json:"version"`
	Checksum string `json:"checksum"`
}

type LedgerSummary struct {
	Accounts          int64             `json:"accounts"`
	Entries           int64             `json:"entries"`
	BalanceByCurrency map[string]string `json:"balanceByCurrency"`
}

type PendingSummary struct {
	OutboxJobs         int64 `json:"outboxJobs"`
	UpstreamOperations int64 `json:"upstreamOperations"`
	Services           int64 `json:"services"`
}

type FileDigest struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type Manifest struct {
	FormatVersion int                   `json:"formatVersion"`
	CreatedAt     time.Time             `json:"createdAt"`
	SiteID        string                `json:"siteId"`
	Schema        string                `json:"schema"`
	SchemaVersion int                   `json:"schemaVersion"`
	Migrations    []MigrationRecord     `json:"migrations"`
	Ledger        LedgerSummary         `json:"ledger"`
	Pending       PendingSummary        `json:"pending"`
	Files         map[string]FileDigest `json:"files"`
	Encrypted     bool                  `json:"encrypted"`
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func collectLedgerSummary(ctx context.Context, q querier, schema string) (LedgerSummary, error) {
	qs := pq.QuoteIdentifier(schema)
	out := LedgerSummary{BalanceByCurrency: map[string]string{}}
	if err := q.QueryRowContext(ctx, "SELECT count(*) FROM "+qs+".accounts").Scan(&out.Accounts); err != nil {
		return out, err
	}
	if err := q.QueryRowContext(ctx, "SELECT count(*) FROM "+qs+".ledger_entries").Scan(&out.Entries); err != nil {
		return out, err
	}
	rows, err := q.QueryContext(ctx, "SELECT currency, coalesce(sum(balance_minor),0)::text FROM "+qs+".accounts GROUP BY currency ORDER BY currency")
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var cur, bal string
		if err := rows.Scan(&cur, &bal); err != nil {
			return out, err
		}
		out.BalanceByCurrency[cur] = bal
	}
	return out, rows.Err()
}

func collectPendingSummary(ctx context.Context, q querier, schema string) (PendingSummary, error) {
	qs := pq.QuoteIdentifier(schema)
	out := PendingSummary{}
	err := q.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM `+qs+`.jobs WHERE status IN ('queued','running','review')),
 (SELECT count(*) FROM `+qs+`.service_operations WHERE state IN ('queued','running','pending','checking','uncertain')),
 (SELECT count(*) FROM `+qs+`.services)`).Scan(&out.OutboxJobs, &out.UpstreamOperations, &out.Services)
	return out, err
}

func collectMigrations(ctx context.Context, q querier, schema string) ([]MigrationRecord, error) {
	qs := pq.QuoteIdentifier(schema)
	rows, err := q.QueryContext(ctx, "SELECT version, checksum FROM "+qs+".schema_migrations ORDER BY version")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MigrationRecord{}
	for rows.Next() {
		var m MigrationRecord
		if err := rows.Scan(&m.Version, &m.Checksum); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("schema_migrations is empty")
	}
	for i, m := range out {
		if m.Version != i+1 || !hexSumPattern.MatchString(m.Checksum) {
			return nil, errors.New("schema_migrations version or checksum invalid")
		}
	}
	return out, nil
}

func ledgerAnomalyCount(ctx context.Context, q querier, schema string) (int64, error) {
	qs := pq.QuoteIdentifier(schema)
	var count int64
	err := q.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM (
   SELECT e.txn_id FROM `+qs+`.ledger_entries e GROUP BY e.txn_id HAVING count(*) < 2 OR coalesce(sum(e.delta_minor),0) <> 0
 ) unbalanced_txn) +
 (SELECT count(*) FROM `+qs+`.ledger_transactions t WHERE NOT EXISTS (
   SELECT 1 FROM `+qs+`.ledger_entries e WHERE e.txn_id=t.id GROUP BY e.txn_id HAVING count(*) >= 2 AND coalesce(sum(e.delta_minor),0) = 0
 )) +
 (SELECT count(*) FROM (
   SELECT a.id FROM `+qs+`.accounts a LEFT JOIN `+qs+`.ledger_entries e ON e.account_id=a.id
   GROUP BY a.id, a.balance_minor HAVING coalesce(sum(e.delta_minor),0) <> a.balance_minor
 ) wrong_balance) +
 (SELECT count(*) FROM `+qs+`.ledger_entries e JOIN `+qs+`.accounts a ON a.id=e.account_id
   JOIN `+qs+`.ledger_transactions t ON t.id=e.txn_id
   WHERE e.currency <> a.currency OR e.currency <> t.currency)`).Scan(&count)
	return count, err
}
