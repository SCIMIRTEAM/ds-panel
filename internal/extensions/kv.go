package extensions

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// PGKVStore implements strictly plugin-isolated private KV storage in
// PostgreSQL with serialized per-plugin quota enforcement.
type PGKVStore struct {
	DB *sql.DB
}

func (k PGKVStore) Get(ctx context.Context, pluginID, key string) ([]byte, bool, error) {
	var val []byte
	err := k.DB.QueryRowContext(ctx, `SELECT value FROM plugin_kv WHERE plugin_id=$1 AND key=$2`, pluginID, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return val, err == nil, err
}

func (k PGKVStore) Put(ctx context.Context, pluginID, key string, val []byte, maxKeys, maxBytes int) error {
	if len(val) > 65536 {
		return ErrKVQuotaExceeded
	}
	tx, err := k.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "ds-panel/plugin-kv/"+pluginID); err != nil {
		return err
	}
	var count, totalBytes int
	var existingBytes int
	var exists bool
	err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(octet_length(value)),0),
 coalesce(max(CASE WHEN key=$2 THEN octet_length(value) END),0),
 coalesce(bool_or(key=$2),false)
 FROM plugin_kv WHERE plugin_id=$1`, pluginID, key).Scan(&count, &totalBytes, &existingBytes, &exists)
	if err != nil {
		return err
	}
	nextKeys := count
	if !exists {
		nextKeys++
	}
	nextBytes := totalBytes - existingBytes + len(val)
	if (maxKeys > 0 && nextKeys > maxKeys) || (maxBytes > 0 && nextBytes > maxBytes) {
		return ErrKVQuotaExceeded
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO plugin_kv(plugin_id,key,value,revision,updated_at)
 VALUES($1,$2,$3,1,clock_timestamp())
 ON CONFLICT(plugin_id,key) DO UPDATE SET value=EXCLUDED.value,revision=plugin_kv.revision+1,updated_at=clock_timestamp()`,
		pluginID, key, val)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (k PGKVStore) Delete(ctx context.Context, pluginID, key string) error {
	_, err := k.DB.ExecContext(ctx, `DELETE FROM plugin_kv WHERE plugin_id=$1 AND key=$2`, pluginID, key)
	return err
}

type kvSnapshotItem struct {
	Key   string `json:"key"`
	Value string `json:"value"` // base64
}

func backupKV(ctx context.Context, tx *sql.Tx, pluginID, fromVersion, toVersion string) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT key,value FROM plugin_kv WHERE plugin_id=$1 ORDER BY key`, pluginID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	items := []kvSnapshotItem{}
	for rows.Next() {
		var key string
		var val []byte
		if err = rows.Scan(&key, &val); err != nil {
			return "", err
		}
		items = append(items, kvSnapshotItem{Key: key, Value: base64.StdEncoding.EncodeToString(val)})
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRowContext(ctx, `INSERT INTO plugin_kv_backups(plugin_id,from_version,to_version,kv_snapshot)
 VALUES($1,$2,$3,$4::jsonb) RETURNING id`, pluginID, fromVersion, toVersion, string(raw)).Scan(&id)
	return id, err
}

func restoreKV(ctx context.Context, tx *sql.Tx, pluginID, backupID string) error {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "ds-panel/plugin-kv/"+pluginID); err != nil {
		return err
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT kv_snapshot FROM plugin_kv_backups WHERE id=$1 AND plugin_id=$2`, backupID, pluginID).Scan(&raw); err != nil {
		return err
	}
	var items []kvSnapshotItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM plugin_kv WHERE plugin_id=$1`, pluginID); err != nil {
		return err
	}
	for _, it := range items {
		val, err := base64.StdEncoding.DecodeString(it.Value)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO plugin_kv(plugin_id,key,value,revision,updated_at)
 VALUES($1,$2,$3,1,clock_timestamp())`, pluginID, it.Key, val); err != nil {
			return err
		}
	}
	return nil
}
