package httpapi

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/extensions"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
)

// Only explicit refresh and package review can go online. Resolve and authorize
// the endpoint first, release the transaction during IO, then recheck both the
// session and source before accepting any bytes.
func (a *auth) marketFetch(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string, review bool) {
	var input extensions.MarketPackage
	var directory struct {
		Catalog       json.RawMessage `json:"catalog"`
		CatalogBase64 string          `json:"catalogBase64"`
	}
	event, path, limit := "admin.market.refresh", "/catalog.json", extensions.MaxCatalogBytes
	if review {
		if !decode(w, r, &input, 15<<20) {
			return
		}
		event, limit = "admin.market.review", extensions.MaxPackageBytes
	} else if !decode(w, r, &directory, 2<<20) {
		return
	}
	if directory.CatalogBase64 != "" {
		b, err := base64.StdEncoding.DecodeString(directory.CatalogBase64)
		if err != nil || len(b) == 0 || len(directory.Catalog) > 0 {
			reject(w, 422, "catalog_invalid")
			return
		}
		directory.Catalog = b
	}
	h := a.pluginHost(run)
	ctx := r.Context()
	var cfg extensions.MarketConfig
	var ep platform.EndpointPolicy
	check, err := identity.Audited(ctx, run.DB, token, event+".read", "extensions.manage", true, func(tx *sql.Tx, _ access.Account, _ identity.Audit) (payload, string, error) {
		var err error
		cfg, err = h.MarketConfig(ctx, tx)
		if err != nil {
			return nil, "", err
		}
		if cfg.Mode == "off" {
			return nil, "", extensions.ErrMarketOff
		}
		if review {
			item, err := h.MarketEntry(ctx, tx, cfg, input)
			if err != nil {
				return nil, "", err
			}
			path = "/packages/" + item.PackageDigest + ".zip"
		}
		if cfg.Mode == "remote" {
			ep, err = h.MarketEndpoint(ctx, tx, cfg)
			if input.PackageBase64 != "" || len(directory.Catalog) > 0 {
				err = extensions.ErrInvalidInput
			}
		}
		return payload{}, "", err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	if check.Status != 200 {
		respond(w, check.Status, check.Body)
		return
	}
	var failed bool
	if cfg.Mode == "remote" {
		proxy := a.productionMarket
		if run.Settings.Mode == "demo" {
			proxy = a.demoMarket
		}
		res, err := proxy.Do(ctx, platform.OutboundRequest{Endpoint: ep, Method: "GET", Path: path, Timeout: 5 * time.Second})
		failed = err != nil || res.StatusCode != 200 || len(res.Body) > limit
		if !failed {
			if review {
				input.PackageBase64 = base64.StdEncoding.EncodeToString(res.Body)
			} else {
				directory.Catalog = res.Body
			}
		}
	}
	result, err := identity.Audited(ctx, run.DB, token, event, "extensions.manage", true, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
		if failed {
			return nil, "", extensions.ErrMarketUnavailable
		}
		current, err := h.MarketConfig(ctx, tx)
		if err != nil {
			return nil, "", err
		}
		if current != cfg {
			return nil, "", extensions.ErrConflict
		}
		if cfg.Mode == "remote" {
			currentEP, err := h.MarketEndpoint(ctx, tx, cfg)
			if err != nil || currentEP != ep {
				return nil, "", extensions.ErrMarketUnavailable
			}
		}
		if review {
			digest, err := h.ReviewMarketPackage(ctx, tx, cfg, input)
			return payload{"packageBase64": input.PackageBase64, "packageDigest": digest}, input.ID, err
		}
		n, err := h.RefreshMarket(ctx, tx, cfg, directory.Catalog)
		audit.Metadata["count"] = n
		return payload{"count": n}, cfg.CatalogKey, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	respond(w, result.Status, result.Body)
}

func marketProxy(environment string) *platform.OutboundProxy {
	return &platform.OutboundProxy{Environment: environment, MaxConcurrency: 2, MaxResponseBytes: extensions.MaxPackageBytes}
}
