package extensions

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"ds-panel/internal/upstream"
	sdkv1 "ds-panel/sdk/v1"
)

// ListCatalog runs only the enabled, explicitly granted upstream module.
// Like connection tests, the sandbox call holds no database connection.
func (h *Host) ListCatalog(ctx context.Context, account upstream.AccountRef) ([]upstream.CatalogItem, error) {
	tx, err := h.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version string
	err = tx.QueryRowContext(ctx, `SELECT p.active_version FROM plugins p JOIN upstream_accounts a ON a.plugin_id=p.plugin_id
 WHERE a.id=$1 AND a.status='enabled' AND p.plugin_id=$2 AND p.kind='upstream' AND p.state='enabled'`, account.AccountID, account.PluginID).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, upstream.ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	mod, err := h.loadModuleForCall(ctx, tx, account.PluginID, version)
	tx.Rollback()
	if err != nil {
		return nil, err
	}
	const capability = "upstream.catalog"
	if !slices.Contains(mod.manifest.Capabilities, capability) || !slices.Contains(mod.grants, capability) {
		return nil, upstream.ErrUnsupported
	}
	res, err := h.invokeAndRecord(ctx, mod, "listCatalog", sdkv1.CatalogRequest{AccountID: account.AccountID}, []string{capability, "settings.read"}, false, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if len(res.Denials) > 0 || CheckStrictJSON(res.Raw) != nil {
		return nil, ErrEnableFailed
	}
	return upstream.DecodeCatalog(res.Raw)
}
