package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"ds-panel/internal/upstream"
	"github.com/lib/pq"
)

func readStatusOrDetail(ctx context.Context, adapter upstream.Adapter, accountID, remoteID string) (upstream.ServiceSnapshot, *upstream.HostDetail, error) {
	ref := upstream.InstanceRef{AccountID: accountID, RemoteID: remoteID}
	// SyncStatus remains authoritative for lifecycle status, expiry and monotonic
	// ordering. HostDetail enriches IP addresses, configuration and power metadata.
	snap, err := adapter.SyncStatus(ctx, ref)
	if err != nil || !snap.Found {
		return snap, nil, err
	}
	if reader, ok := adapter.(upstream.HostDetailReader); ok {
		h, detailErr := reader.HostDetail(ctx, ref)
		if detailErr == nil && (h.RemoteID == "" || h.RemoteID == remoteID) {
			return snap, &h, nil
		}
	}
	return snap, nil, nil
}

func applyHostMetaSyncTx(ctx context.Context, tx *sql.Tx, serviceID string, h upstream.HostDetail) error {
	var raw []byte
	var oldStatus, oldTask, oldDes string
	var oldAt sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT remote_detail,power_status,power_task,power_des,power_updated_at FROM services WHERE id=$1`,
		serviceID).Scan(&raw, &oldStatus, &oldTask, &oldDes, &oldAt)
	if err != nil {
		return err
	}
	var m remoteDetailCache
	_ = json.Unmarshal(raw, &m)
	if h.Username != "" {
		m.Username = h.Username
	}
	if h.Port > 0 {
		m.Port = h.Port
	}
	if h.OS != "" {
		m.OS = h.OS
	}
	if h.CPU > 0 {
		m.CPU = h.CPU
	}
	if h.MemoryMB > 0 {
		m.MemoryMB = h.MemoryMB
	}
	if h.DiskGB > 0 {
		m.DiskGB = h.DiskGB
	}
	if h.DataDiskGB > 0 {
		m.DataDiskGB = h.DataDiskGB
	}
	if h.BandwidthMbps > 0 {
		m.BandwidthMbps = h.BandwidthMbps
	}
	if h.IPCount > 0 {
		m.IPCount = h.IPCount
	}
	if h.ActionsSet {
		m.Actions = append([]string{}, h.Actions...)
		m.ActionsSet = true
	}
	metaRaw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ips := h.IPs
	if h.IP != "" && len(ips) == 0 {
		ips = []string{h.IP}
	}
	if ips == nil {
		ips = []string{}
	}
	ip := h.IP
	if ip == "" && len(ips) > 0 {
		ip = ips[0]
	}
	up := powerFromHost(h, upstream.PowerInfo{})
	merged := upstream.PowerInfo{Status: oldStatus, Task: oldTask, Des: oldDes}
	if up.Status != "" || up.Task != "" {
		merged = up.WithLabel()
	}
	if oldTask != "" && oldAt.Valid && (up.Status != "" || up.Task != "") {
		merged = upstream.MergeLocalTask(upstream.PowerInfo{Status: oldStatus, Task: oldTask, Des: oldDes}.WithLabel(), oldAt.Time.UTC(), up, time.Now().UTC())
	}
	_, err = tx.ExecContext(ctx, `UPDATE services SET
 ip=CASE WHEN $2<>'' THEN $2 ELSE ip END,
 ips=CASE WHEN cardinality($3::text[])>0 THEN $3 ELSE ips END,
 remote_detail=$4,power_status=$5,power_task=$6,power_des=$7,
 power_updated_at=CASE WHEN power_status IS DISTINCT FROM $5 OR power_task IS DISTINCT FROM $6 OR power_des IS DISTINCT FROM $7
 THEN clock_timestamp() ELSE power_updated_at END WHERE id=$1`,
		serviceID, ip, pq.Array(ips), string(metaRaw), merged.Status, merged.Task, merged.Des)
	return err
}

func (w *Worker) claimSyncForService(ctx context.Context, serviceID string) (claimedSync, bool, error) {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return claimedSync{}, false, err
	}
	defer tx.Rollback()
	var c claimedSync
	err = tx.QueryRowContext(ctx, `SELECT q.service_id,q.account_id,a.plugin_id,coalesce(s.remote_id,'')
 FROM service_sync_queue q JOIN services s ON s.id=q.service_id JOIN upstream_accounts a ON a.id=q.account_id
 WHERE q.service_id=$1 AND ((q.lease_until IS NULL AND q.run_at<=statement_timestamp())
 OR (q.lease_until IS NOT NULL AND q.lease_until<=statement_timestamp()))
 FOR UPDATE OF q SKIP LOCKED`, serviceID).Scan(&c.serviceID, &c.accountID, &c.pluginID, &c.remoteID)
	if err == sql.ErrNoRows {
		return claimedSync{}, false, nil
	}
	if err != nil {
		return claimedSync{}, false, err
	}
	err = tx.QueryRowContext(ctx, `UPDATE service_sync_queue
 SET lease_until=clock_timestamp()+interval '30 seconds',lease_token=lease_token+1,attempts=attempts+1,updated_at=clock_timestamp()
 WHERE service_id=$1 RETURNING lease_token`, serviceID).Scan(&c.leaseToken)
	if err != nil {
		return claimedSync{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return claimedSync{}, false, err
	}
	return c, true, nil
}

// SyncServiceNow immediately runs one queued/manual status and host-detail sync.
// The returned boolean is true when the remote sync completed without error.
func (w *Worker) SyncServiceNow(ctx context.Context, serviceID string) (bool, error) {
	if _, err := w.DB.ExecContext(ctx, `INSERT INTO service_sync_queue(service_id,account_id,run_at,requested_manual,updated_at)
 SELECT s.id,s.account_id,clock_timestamp(),true,clock_timestamp() FROM services s
 JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.id=$1 AND s.remote_id IS NOT NULL AND a.status='enabled'
 ON CONFLICT(service_id) DO UPDATE SET run_at=clock_timestamp(),requested_manual=true,updated_at=clock_timestamp()`, serviceID); err != nil {
		return false, err
	}
	c, ok, err := w.claimSyncForService(ctx, serviceID)
	if err != nil || !ok {
		return false, err
	}
	if c.remoteID == "" {
		_, err = w.DB.ExecContext(ctx, "DELETE FROM service_sync_queue WHERE service_id=$1 AND lease_token=$2", c.serviceID, c.leaseToken)
		return false, err
	}
	adapter, err := w.Registry.Resolve(c.pluginID, w.Environment)
	if err != nil {
		_, _ = w.DB.ExecContext(ctx, `UPDATE service_sync_queue SET lease_until=NULL,run_at=clock_timestamp()+interval '5 minutes',
 last_error='adapter_unavailable',updated_at=clock_timestamp() WHERE service_id=$1 AND lease_token=$2`, c.serviceID, c.leaseToken)
		_, _ = w.DB.ExecContext(ctx, `UPDATE services SET last_sync_at=clock_timestamp(),last_sync_result='failed',
 last_sync_error='adapter_unavailable' WHERE id=$1`, c.serviceID)
		return false, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	snap, host, callErr := readStatusOrDetail(callCtx, adapter, c.accountID, c.remoteID)
	if err := w.applySyncSnapshot(ctx, c, snap, host, callErr); err != nil {
		return false, err
	}
	var result string
	if err := w.DB.QueryRowContext(ctx, "SELECT last_sync_result FROM services WHERE id=$1", serviceID).Scan(&result); err != nil {
		return false, err
	}
	return result == "ok", nil
}

func (w *Worker) claimCheckpoint(ctx context.Context, name string, interval time.Duration) (bool, error) {
	secs := interval.Seconds()
	if _, err := w.DB.ExecContext(ctx, `INSERT INTO worker_checkpoints(name,last_run_at,next_run_at)
 VALUES($1,clock_timestamp(),clock_timestamp()+make_interval(secs=>$2)) ON CONFLICT(name) DO NOTHING`, name, secs); err != nil {
		return false, err
	}
	var claimed string
	err := w.DB.QueryRowContext(ctx, `UPDATE worker_checkpoints SET last_run_at=clock_timestamp(),
 next_run_at=clock_timestamp()+make_interval(secs=>$2),updated_at=clock_timestamp()
 WHERE name=$1 AND next_run_at<=clock_timestamp() RETURNING name`, name, secs).Scan(&claimed)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// RunScheduledSync runs periodic detail sync and read-only status audit on their
// own cadence using database checkpoints so restarts do not duplicate them.
func (w *Worker) RunScheduledSync(ctx context.Context) error {
	if err := w.RunDetailSync(ctx); err != nil {
		return err
	}
	return w.RunStatusAudit(ctx)
}

// RunDetailSync runs every 5 minutes and reads host details (or SyncStatus when
// unsupported) for live remote instances to refresh IP, configuration and expiry.
func (w *Worker) RunDetailSync(ctx context.Context) error {
	ok, err := w.claimCheckpoint(ctx, "detail-sync", 5*time.Minute)
	if err != nil || !ok {
		return err
	}
	if _, err := w.DB.ExecContext(ctx, `INSERT INTO service_sync_queue(service_id,account_id,run_at,requested_manual,updated_at)
 SELECT s.id,s.account_id,clock_timestamp(),false,clock_timestamp()
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.status IN ('active','suspended') AND s.remote_id IS NOT NULL AND a.status='enabled' AND a.plugin_id<>'placeholder'
 ORDER BY s.last_sync_at NULLS FIRST,s.id LIMIT 500
 ON CONFLICT(service_id) DO UPDATE SET run_at=LEAST(service_sync_queue.run_at,clock_timestamp()),
 updated_at=clock_timestamp() WHERE service_sync_queue.lease_until IS NULL`); err != nil {
		return err
	}
	for range 500 {
		worked, err := w.SyncOnce(ctx)
		if err != nil {
			return err
		}
		if !worked {
			break
		}
	}
	return nil
}

// RunStatusAudit runs every 60 minutes. It compares local lifecycle status and
// expiry with upstream host reads and only records audit logs; it never mutates
// instance state or power.
func (w *Worker) RunStatusAudit(ctx context.Context) error {
	ok, err := w.claimCheckpoint(ctx, "status-audit", 60*time.Minute)
	if err != nil || !ok {
		return err
	}
	rows, err := w.DB.QueryContext(ctx, `SELECT s.id,s.account_id,a.plugin_id,s.remote_id,s.status,s.expires_at
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.status IN ('active','suspended') AND s.remote_id IS NOT NULL AND a.status='enabled'
 ORDER BY s.id LIMIT 500`)
	if err != nil {
		return err
	}
	type auditTarget struct {
		id, accountID, pluginID, remoteID, status string
		expiresAt                                 sql.NullTime
	}
	var targets []auditTarget
	for rows.Next() {
		var t auditTarget
		if err := rows.Scan(&t.id, &t.accountID, &t.pluginID, &t.remoteID, &t.status, &t.expiresAt); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range targets {
		adapter, err := w.Registry.Resolve(t.pluginID, w.Environment)
		if err != nil {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		snap, _, readErr := readStatusOrDetail(callCtx, adapter, t.accountID, t.remoteID)
		cancel()
		if readErr != nil || !snap.Found {
			continue
		}
		mismatches := map[string]any{}
		if snap.Status != upstream.StatusUnknown && snap.Status != t.status {
			mismatches["status"] = map[string]string{"local": t.status, "upstream": snap.Status}
		}
		if snap.ExpiresAt != nil && t.expiresAt.Valid {
			diff := snap.ExpiresAt.UTC().Sub(t.expiresAt.Time.UTC())
			if diff < 0 {
				diff = -diff
			}
			if diff > time.Minute {
				mismatches["expiresAt"] = map[string]string{
					"local":    t.expiresAt.Time.UTC().Format(time.RFC3339),
					"upstream": snap.ExpiresAt.UTC().Format(time.RFC3339),
				}
			}
		}
		if len(mismatches) == 0 {
			continue
		}
		raw, _ := json.Marshal(mismatches)
		if _, err := w.DB.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES('service.status_audit',$1,'failure',gen_random_uuid(),$2::jsonb)`, t.id, string(raw)); err != nil {
			return err
		}
	}
	return nil
}
