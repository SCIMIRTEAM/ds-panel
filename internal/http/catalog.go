package httpapi

import (
	"database/sql"
	"errors"
	"net/http"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/extensions"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/upstream"
)

func catalogFetcher(run *install.Runtime, h *extensions.Host, reg *upstream.Registry) catalog.Fetcher {
	return catalog.Fetcher{DB: run.DB, Registry: reg, Plugins: h, SiteID: run.SiteID, Environment: run.Settings.Mode}
}

func (a *auth) catalogRoute(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, route string) bool {
	if route == "POST admin/upstreams/test" {
		a.testUpstreamConnection(w, r, run, token)
		return true
	}
	var in catalog.ImportInput
	var req struct {
		AccountID string `json:"accountId"`
	}
	var op string
	switch route {
	case "GET admin/catalog":
		op = "read"
		req.AccountID = r.URL.Query().Get("accountId")
	case "POST admin/catalog/pull", "POST admin/catalog/sync":
		if !decode(w, r, &req, 1024) {
			return true
		}
		op = "pull"
		if route == "POST admin/catalog/sync" {
			op = "sync"
		}
	case "POST admin/catalog/import":
		if !decode(w, r, &in, 2<<20) {
			return true
		}
		op = "import"
		req.AccountID = in.AccountID
	default:
		return false
	}
	ctx := r.Context()
	res, err := identity.Audited(ctx, run.DB, token, "admin.catalog."+op, "catalog.manage", op == "import", func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		s := catalog.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode}
		if !catalog.ValidID(req.AccountID) {
			return nil, "", access.Problem{Status: 422, Code: "invalid_catalog"}
		}
		switch op {
		case "read":
			d, err := s.Directory(ctx, req.AccountID)
			return payload{"directory": d}, req.AccountID, err
		case "import":
			result, err := s.Import(ctx, in)
			audit.Metadata["created"] = result.Created
			audit.Metadata["updated"] = result.Updated
			audit.Metadata["skipped"] = result.Skipped
			audit.Metadata["revision"] = in.Revision
			return payload{"result": result}, in.AccountID, err
		}
		// Authorize the request before making any external call.
		var enabled bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM upstream_accounts WHERE id=$1 AND status='enabled')", req.AccountID).Scan(&enabled); err != nil {
			return nil, "", err
		}
		if !enabled {
			return nil, "", catalog.Unavailable
		}
		return payload{}, req.AccountID, nil
	})
	if err == nil && res.Status == 200 && (op == "pull" || op == "sync") {
		err = catalogFetcher(run, a.pluginHost(run), a.registry(run)).Fetch(ctx, req.AccountID, op == "sync", false)
	}
	var ce *upstream.CatalogError
	var problem access.Problem
	if errors.As(err, &ce) {
		respond(w, 502, payload{"error": "catalog_failed", "message": upstream.CatalogFailureMessage(ce.Category), "category": ce.Category, "stage": ce.Stage})
	} else if errors.As(err, &problem) {
		if problem.Code == catalog.Unsupported.Code {
			respond(w, problem.Status, payload{"error": problem.Code, "message": "该上游未提供商品目录接口"})
		} else {
			reject(w, problem.Status, problem.Code)
		}
	} else if err != nil {
		reject(w, 503, "unavailable")
	} else {
		respond(w, res.Status, res.Body)
	}
	return true
}
