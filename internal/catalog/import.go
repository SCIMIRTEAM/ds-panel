package catalog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"ds-panel/internal/access"
	"ds-panel/internal/upstream"
	"github.com/lib/pq"
)

var (
	Unsupported = access.Problem{Status: 422, Code: "catalog_unsupported"}
	stale       = access.Problem{Status: 409, Code: "catalog_stale"}
)

const maxItems = 1000

func validSnapshot(items []upstream.CatalogItem) bool {
	if items == nil || len(items) > maxItems {
		return false
	}
	seen := map[string]bool{}
	for _, i := range items {
		if !text(i.RemoteSKU, 96) || seen[i.RemoteSKU] || !text(i.Name, 96) || i.Group != "" && !text(i.Group, 64) || i.Region != "" && !text(i.Region, 96) ||
			utf8.RuneCountInString(i.Description) > 2048 || strings.ContainsRune(i.Description, 0) || len(i.Systems) > 100 || i.Stock < -1 || i.Stock > 2147483647 || i.Costs == nil || i.Available && len(i.Costs) == 0 {
			return false
		}
		seen[i.RemoteSKU] = true
		for _, n := range []int{i.CPU, i.MemoryMB, i.DiskGB, i.BandwidthMbps, i.IPCount} {
			if n < 0 || n > 2147483647 {
				return false
			}
		}
		for _, system := range i.Systems {
			if !text(system, 96) {
				return false
			}
		}
		for c, v := range i.Costs {
			if _, ok := minor(v); !ok || !cycle(c) {
				return false
			}
		}
	}
	return true
}

type Directory struct {
	Revision  string                 `json:"revision"`
	FetchedAt *time.Time             `json:"fetchedAt"`
	Items     []upstream.CatalogItem `json:"items"`
	Imported  map[string]string      `json:"imported"`
	Groups    []string               `json:"groups"`
	History   []SyncRecord           `json:"history"`
	LastError *upstream.CatalogIssue `json:"lastError,omitempty"`
}

// Only the latest mapping of each product participates. Include pre-existing
// manual mappings too. Ambiguous manual mappings cannot be updated implicitly.
func (s Store) directory(ctx context.Context, account string, write bool) (Directory, error) {
	d := Directory{Items: []upstream.CatalogItem{}, Imported: map[string]string{}, Groups: []string{}, History: []SyncRecord{}}
	if !ValidID(account) {
		return d, invalid
	}
	lock := ""
	if write {
		lock = " FOR UPDATE"
	}
	var version int64
	var supported bool
	err := s.Tx.QueryRowContext(ctx, `SELECT version,plugin_id IN ('mock','generic-rest','mofang-finance','mofang-v10') OR EXISTS(
 SELECT FROM plugins p JOIN plugin_grants g ON g.plugin_id=p.plugin_id AND g.version=p.active_version
 WHERE p.plugin_id=a.plugin_id AND p.state='enabled' AND p.kind='upstream' AND g.capability='upstream.catalog' AND g.scope='site' AND g.revoked_at IS NULL)
 FROM upstream_accounts a WHERE id=$1 AND status='enabled' FOR SHARE`, account).Scan(&version, &supported)
	if errors.Is(err, sql.ErrNoRows) {
		return d, Unavailable
	}
	if err != nil {
		return d, err
	}
	if !supported {
		return d, Unsupported
	}
	var raw []byte
	err = s.Tx.QueryRowContext(ctx, `SELECT revision,fetched_at,items FROM upstream_catalogs WHERE account_id=$1 AND account_version=$2`+lock, account, version).Scan(&d.Revision, &d.FetchedAt, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &d.Items)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return d, err
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT remote_sku, CASE WHEN p.status='archived' THEN '' ELSE m.product_id::text END FROM (
 SELECT DISTINCT ON (product_id) product_id,account_id,remote_sku FROM product_mappings ORDER BY product_id,revision DESC
 ) m JOIN products p ON p.id=m.product_id WHERE account_id=$1`, account)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, id string
		if err = rows.Scan(&key, &id); err != nil {
			return d, err
		}
		if _, ok := d.Imported[key]; ok {
			id = ""
		}
		d.Imported[key] = id
	}
	return d, rows.Err()
}

func (s Store) Directory(ctx context.Context, account string) (Directory, error) {
	d, err := s.directory(ctx, account, false)
	if err != nil {
		return d, err
	}
	if err = s.Tx.QueryRowContext(ctx, "SELECT ARRAY(SELECT name FROM product_groups ORDER BY name)").Scan(pq.Array(&d.Groups)); err != nil {
		return d, err
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT synced_at,scheduled,success,checked,changed,sold_out,coalesce(error_code,'') FROM catalog_sync_log WHERE account_id=$1 ORDER BY synced_at DESC LIMIT 10`, account)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var entry SyncRecord
		if err = rows.Scan(&entry.At, &entry.Scheduled, &entry.Success, &entry.Checked, &entry.Changed, &entry.SoldOut, &entry.ErrorCode); err != nil {
			return d, err
		}
		if entry.ErrorCode != "" {
			entry.Error = upstream.CatalogFailureMessage(entry.ErrorCode)
		}
		d.History = append(d.History, entry)
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	rows.Close()
	var code, stage sql.NullString
	var status sql.NullInt64
	var at sql.NullTime
	err = s.Tx.QueryRowContext(ctx, `SELECT last_error_code,last_error_stage,last_error_status,last_error_at FROM upstream_catalogs WHERE account_id=$1`, account).Scan(&code, &stage, &status, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return d, err
	}
	if code.Valid && code.String != "" {
		issue := &upstream.CatalogIssue{Code: code.String, Stage: stage.String, Status: int(status.Int64), Message: upstream.CatalogFailureMessage(code.String)}
		if at.Valid {
			t := at.Time.UTC()
			issue.At = &t
		}
		d.LastError = issue
	}
	return d, nil
}

type ImportInput struct {
	AccountID string      `json:"accountId"`
	Revision  string      `json:"revision"`
	Status    string      `json:"status"`
	Items     []ImportRow `json:"items"`
}
type ImportRow struct {
	RemoteSKU string            `json:"remoteSku"`
	Group     string            `json:"group"`
	Prices    map[string]string `json:"prices"`
	UpdateID  string            `json:"updateId"`
}
type ImportResult struct {
	Created int `json:"created"`
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
}

// The catalog row lock serializes imports and mapping appends. Only local choices
// come from the browser. All upstream values come from the reviewed revision.
func (s Store) Import(ctx context.Context, in ImportInput) (ImportResult, error) {
	var result ImportResult
	if len(in.Items) == 0 || len(in.Items) > maxItems || in.Status != "" && in.Status != "draft" && in.Status != "published" {
		return result, invalid
	}
	d, err := s.directory(ctx, in.AccountID, true)
	if err != nil {
		return result, err
	}
	if d.Revision == "" || d.Revision != in.Revision {
		return result, stale
	}
	index := map[string]upstream.CatalogItem{}
	for _, item := range d.Items {
		index[item.RemoteSKU] = item
	}
	for _, choice := range in.Items {
		item, ok := index[choice.RemoteSKU]
		if !ok {
			return result, invalid
		}
		delete(index, choice.RemoteSKU)
		id, exists := d.Imported[item.RemoteSKU]
		if exists && choice.UpdateID == "" {
			result.Skipped++
			continue
		}
		if choice.UpdateID != id {
			return result, stale
		}
		if !exists {
			id, err = s.createImported(ctx, in, choice, item)
			if err != nil {
				return result, err
			}
			result.Created++
		} else {
			if _, err = s.lock(ctx, id, true); err != nil {
				return result, err
			}
			result.Updated++
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return result, err
		}
		// Recheck the current mapping under the product lock in case it moved.
		err = s.Tx.QueryRowContext(ctx, `UPDATE products SET source_account=$2,source_sku=$3,source_data=$4::jsonb,
   cost_changed=cost_changed OR (source_data IS NOT NULL AND source_data->'costs' IS DISTINCT FROM $4::jsonb->'costs'),sold_out=$5
   WHERE id=$1 AND (SELECT account_id=$2 AND remote_sku=$3 FROM product_mappings WHERE product_id=$1 ORDER BY revision DESC LIMIT 1) RETURNING id`,
			id, in.AccountID, item.RemoteSKU, string(raw), !item.Available || item.Stock == 0).Scan(&id)
		if err != nil {
			return result, mutationError(err)
		}
	}
	return result, nil
}

func (s Store) createImported(ctx context.Context, in ImportInput, choice ImportRow, item upstream.CatalogItem) (string, error) {
	group := strings.TrimSpace(choice.Group)
	if group == "" {
		group = item.Group
	}
	if group == "" {
		group = "未分组"
	}
	if !text(group, 64) || len(item.Costs) == 0 || len(choice.Prices) != len(item.Costs) {
		return "", invalid
	}
	_, err := s.Tx.ExecContext(ctx, "INSERT INTO product_groups(name) VALUES($1) ON CONFLICT DO NOTHING", group)
	if err != nil {
		return "", err
	}
	id, err := s.Save(ctx, ProductInput{Name: item.Name, SKU: "UP-" + rand.Text(), Options: Schema{}})
	if err != nil {
		return "", err
	}
	if _, err = s.Tx.ExecContext(ctx, "UPDATE products SET group_name=$1 WHERE id=$2", group, id); err != nil {
		return "", err
	}
	for c := range item.Costs {
		sale := choice.Prices[c]
		if _, err = s.AddPrice(ctx, PriceInput{ProductID: id, Cycle: c, Currency: s.Currency, Amount: sale, Renew: sale}); err != nil {
			return "", err
		}
	}
	if _, err = s.AddMapping(ctx, MappingInput{ProductID: id, AccountID: in.AccountID, RemoteSKU: item.RemoteSKU, OptionMap: map[string]string{}}); err != nil {
		return "", err
	}
	if in.Status == "published" {
		return s.Transition(ctx, Transition{ID: id, Version: 1, Status: "published"})
	}
	return id, nil
}
