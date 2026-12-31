package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

type SyncRecord struct {
	At        time.Time `json:"at"`
	Scheduled bool      `json:"scheduled"`
	Success   bool      `json:"success"`
	Checked   int       `json:"checked"`
	Changed   int       `json:"changed"`
	SoldOut   int       `json:"soldOut"`
	ErrorCode string    `json:"errorCode,omitempty"`
	Error     string    `json:"error,omitempty"`
}

type Fetcher struct {
	DB                  *sql.DB
	Registry            *upstream.Registry
	Plugins             upstream.CatalogLister
	SiteID, Environment string
}

var busy = access.Problem{Status: 409, Code: "catalog_busy"}

// MofangFetchBudget bounds mofang catalog pulls for both manual and scheduled
// runs: at least 120s, below the 3-minute database lease, and below HTTP WriteTimeout.
const MofangFetchBudget = 150 * time.Second

func (f Fetcher) Due(ctx context.Context) error {
	var id string
	err := f.DB.QueryRowContext(ctx, `SELECT a.id FROM upstream_accounts a JOIN upstream_catalogs c ON a.id=c.account_id
 WHERE a.status='enabled' AND (c.lease_until IS NULL OR c.lease_until<now())
 AND coalesce(c.last_sync,c.fetched_at)+a.sync_minutes*interval '1 minute'<=now()
 AND EXISTS(SELECT FROM products p WHERE p.source_account=a.id AND p.status<>'archived')
 ORDER BY coalesce(c.last_sync,c.fetched_at) LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Fetch(ctx, id, true, true)
}

// A short database lease spans the bounded outbound call without keeping a
// transaction or connection open. Late responses cannot replace newer data.
func (f Fetcher) Fetch(ctx context.Context, id string, sync, scheduled bool) error {
	if !ValidID(id) {
		return invalid
	}
	var lease, plugin string
	var version int64
	err := f.DB.QueryRowContext(ctx, `WITH claimed AS (
 INSERT INTO upstream_catalogs(account_id,lease,lease_until)
 SELECT id,gen_random_uuid(),now()+interval '3 minutes' FROM upstream_accounts WHERE id=$1 AND status='enabled'
 ON CONFLICT(account_id) DO UPDATE SET lease=excluded.lease,lease_until=excluded.lease_until
 WHERE upstream_catalogs.lease_until IS NULL OR upstream_catalogs.lease_until<now()
 RETURNING lease,account_id)
 SELECT c.lease,a.plugin_id,a.version FROM claimed c JOIN upstream_accounts a ON a.id=c.account_id`, id).Scan(&lease, &plugin, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return busy
	}
	if err != nil {
		return err
	}
	budget := 18 * time.Second
	if mofang.Builtin(plugin) {
		budget = MofangFetchBudget
	}
	ref := upstream.AccountRef{AccountID: id, PluginID: plugin, Environment: f.Environment, SiteID: f.SiteID}
	call, cancel := context.WithTimeout(ctx, budget)
	items, callErr := f.list(call, ref)
	cancel()
	if callErr == nil && !validSnapshot(items) {
		callErr = &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid}
	}
	// Release the lease and record a failed sync even on client cancellation.
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer stop()
	tx, err := f.DB.BeginTx(finish, nil)
	if err != nil {
		return saveFailure(id, err)
	}
	defer tx.Rollback()
	var current bool
	err = tx.QueryRowContext(finish, `SELECT status='enabled' AND version=$2 FROM upstream_accounts WHERE id=$1 FOR SHARE`, id, version).Scan(&current)
	if err != nil {
		return saveFailure(id, err)
	}
	if !current {
		callErr = stale
	}
	var claimed string
	err = tx.QueryRowContext(finish, `UPDATE upstream_catalogs SET lease=NULL,lease_until=NULL,
 last_sync=CASE WHEN $3 THEN clock_timestamp() ELSE last_sync END WHERE account_id=$1 AND lease=$2 RETURNING account_id`, id, lease, sync).Scan(&claimed)
	if err != nil {
		return saveFailure(id, mutationError(err))
	}
	record := SyncRecord{Scheduled: scheduled, Success: callErr == nil}
	var failure *upstream.CatalogError
	if callErr != nil && !errors.Is(callErr, stale) {
		failure = upstream.ClassifyCatalogError(upstream.StageGroups, callErr)
		if errors.Is(callErr, upstream.ErrNoAdapter) {
			failure.Category = upstream.CatCatalogUnsupported
			failure.Stage = upstream.StageGroups
		}
		var httpStatus any
		if failure.HTTPStatus > 0 {
			httpStatus = failure.HTTPStatus
		}
		if _, err = tx.ExecContext(finish, `UPDATE upstream_catalogs SET last_error_code=$2,last_error_stage=$3,
 last_error_status=$4,last_error_at=clock_timestamp(),last_error_version=$5 WHERE account_id=$1`,
			id, failure.Category, failure.Stage, httpStatus, version); err != nil {
			return saveFailure(id, err)
		}
		record.ErrorCode = failure.Category
		record.Error = upstream.CatalogFailureMessage(failure.Category)
	}
	if callErr == nil {
		raw, err := json.Marshal(items)
		if err != nil {
			return saveFailure(id, err)
		}
		_, err = tx.ExecContext(finish, `UPDATE upstream_catalogs SET revision=gen_random_uuid(),fetched_at=clock_timestamp(),
 items=$2,account_version=$3,last_error_code=NULL,last_error_stage=NULL,last_error_status=NULL,last_error_at=NULL,last_error_version=NULL WHERE account_id=$1`, id, string(raw), version)
		if err != nil {
			return saveFailure(id, err)
		}
		if sync {
			if err = record.apply(finish, tx, id, string(raw)); err != nil {
				return saveFailure(id, err)
			}
		}
	}
	if sync {
		if err = record.save(finish, tx, id); err != nil {
			return saveFailure(id, err)
		}
	}
	syncErrCode := ""
	switch {
	case callErr == nil:
		syncErrCode = ""
	case errors.Is(callErr, upstream.ErrUnsupported), errors.Is(callErr, upstream.ErrNoAdapter):
		syncErrCode = "catalog_unsupported"
	case errors.Is(callErr, stale):
		syncErrCode = "catalog_stale"
	default:
		syncErrCode = "catalog_failed"
	}
	if _, err = tx.ExecContext(finish, `UPDATE upstream_accounts SET last_sync_at=clock_timestamp(),
 next_sync_at=clock_timestamp()+make_interval(mins=>sync_minutes),
 last_sync_status=CASE WHEN $2='' THEN 'ok' ELSE 'failed' END,last_sync_error=$2,updated_at=clock_timestamp()
 WHERE id=$1`, id, syncErrCode); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return saveFailure(id, err)
	}
	if failure != nil {
		log.Printf("catalog pull failed account=%s stage=%s category=%s http_status=%d", id, failure.Stage, failure.Category, failure.HTTPStatus)
	}
	switch {
	case errors.Is(callErr, upstream.ErrUnsupported), errors.Is(callErr, upstream.ErrNoAdapter):
		return Unsupported
	case errors.Is(callErr, stale):
		return stale
	case failure != nil:
		return failure
	}
	return nil
}

func saveFailure(id string, err error) error {
	log.Printf("catalog pull failed account=%s stage=%s category=%s http_status=0", id, upstream.StageSave, upstream.CatSaveFailed)
	return &upstream.CatalogError{Stage: upstream.StageSave, Category: upstream.CatSaveFailed, Err: err}
}

func (f Fetcher) list(ctx context.Context, ref upstream.AccountRef) ([]upstream.CatalogItem, error) {
	a, err := f.Registry.Resolve(ref.PluginID, ref.Environment)
	if errors.Is(err, upstream.ErrNoAdapter) && ref.PluginID != "placeholder" && f.Plugins != nil {
		return f.Plugins.ListCatalog(ctx, ref)
	}
	if err != nil {
		return nil, err
	}
	lister, ok := a.(upstream.CatalogLister)
	if !ok {
		return nil, upstream.ErrUnsupported
	}
	return lister.ListCatalog(ctx, ref)
}

// Only a successful complete response can mark a missing SKU sold out.
// Preserve the last known costs for missing items and all local price history.
func (r *SyncRecord) apply(ctx context.Context, tx *sql.Tx, id, raw string) error {
	return tx.QueryRowContext(ctx, `WITH snapshot AS (
 SELECT value->>'remoteSku' AS sku,value FROM jsonb_array_elements($2::jsonb)
 ), matched AS (
 SELECT p.id,s.value,coalesce((s.value->>'stock')::int=0 OR NOT (s.value->>'available')::boolean,true) AS sold,
 s.value IS NOT NULL AND p.source_data->'costs' IS DISTINCT FROM s.value->'costs' AS changed
 FROM products p LEFT JOIN snapshot s ON s.sku=p.source_sku
 WHERE p.source_account=$1 AND p.status<>'archived' FOR UPDATE OF p
 ), updated AS (
 UPDATE products p SET sold_out=m.sold,cost_changed=p.cost_changed OR m.changed,
 source_data=coalesce(m.value,p.source_data || '{"available":false,"stock":0}'::jsonb)
 FROM matched m WHERE p.id=m.id RETURNING m.changed,m.sold)
 SELECT count(*),count(*) FILTER(WHERE changed),count(*) FILTER(WHERE sold) FROM updated`, id, raw).Scan(&r.Checked, &r.Changed, &r.SoldOut)
}
func (r SyncRecord) save(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO catalog_sync_log(account_id,scheduled,success,checked,changed,sold_out,error_code) VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,''))`, id, r.Scheduled, r.Success, r.Checked, r.Changed, r.SoldOut, r.ErrorCode)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM catalog_sync_log WHERE id IN (SELECT id FROM catalog_sync_log WHERE account_id=$1 ORDER BY synced_at DESC OFFSET 10)`, id)
	return err
}
