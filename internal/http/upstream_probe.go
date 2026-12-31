package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
	"ds-panel/internal/upstream/mofangfinance"
	"ds-panel/internal/upstream/mofangv10"
	"ds-panel/internal/upstream/rest"
)

type staticRestLoader struct{ acc rest.ResolvedAccount }

func (l staticRestLoader) Load(_ context.Context, id string) (rest.ResolvedAccount, error) {
	acc := l.acc
	acc.AccountID = id
	return acc, nil
}

func validProbeSecret(s string) bool {
	return len(s) <= 512 && !strings.ContainsAny(s, "\r\n\x00")
}

// testUpstreamConnection runs a read-only login and catalog overview check
// against form values before saving. New credentials require recent reauth,
// matching account save rules; a blank secret reuses the stored credential.
func (a *auth) testUpstreamConnection(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) {
	var in catalog.Account
	if !decode(w, r, &in, 64<<10) {
		return
	}
	in.EndpointID = strings.TrimSpace(in.EndpointID)
	recent := strings.TrimSpace(in.APISecret) != "" || strings.TrimSpace(in.OperatePassword) != ""
	var (
		mcfg mofang.Config
		rcfg rest.Config
		ep   platform.EndpointPolicy
		cred mofang.Credentials
		rsec []byte
	)
	ctx := r.Context()
	res, err := identity.Audited(ctx, run.DB, token, "admin.upstream.test", "catalog.manage", recent, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		if !mofang.Builtin(in.PluginID) && in.PluginID != rest.PluginID {
			return nil, "", access.Problem{Status: 422, Code: "catalog_unsupported"}
		}
		err := tx.QueryRowContext(ctx, `SELECT id,base_url,status,allow_local FROM authorized_endpoints WHERE id=$1`, in.EndpointID).
			Scan(&ep.ID, &ep.BaseURL, &ep.Status, &ep.AllowLocal)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", access.Problem{Status: 422, Code: "endpoint_unauthorized"}
		}
		if err != nil {
			return nil, "", err
		}
		if _, err := platform.ValidateEndpointPolicy(ep, run.Settings.Mode); err != nil {
			switch {
			case errors.Is(err, platform.ErrLocalForbidden):
				return nil, "", access.Problem{Status: 403, Code: "local_endpoint_forbidden"}
			case errors.Is(err, platform.ErrEndpointDisabled):
				return nil, "", access.Problem{Status: 409, Code: "endpoint_disabled"}
			case errors.Is(err, platform.ErrSSRFBlocked):
				return nil, "", access.Problem{Status: 422, Code: "endpoint_ssrf_blocked"}
			default:
				return nil, "", access.Problem{Status: 422, Code: "endpoint_unauthorized"}
			}
		}
		store := catalog.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, Vault: run.Vault}
		if mofang.Builtin(in.PluginID) {
			mcfg = in.Config
			if in.GatewayInput != nil {
				mcfg.Gateway = *in.GatewayInput
			}
			if !mcfg.Normalize(in.PluginID) {
				return nil, "", access.Problem{Status: 422, Code: "invalid_input"}
			}
			cred = mofang.Credentials{APISecret: strings.TrimSpace(in.APISecret), OperatePassword: in.OperatePassword}
			if cred.APISecret == "" && catalog.ValidID(in.ID) {
				api, op, err := store.SavedCredentials(ctx, in.ID, in.PluginID)
				if err != nil {
					return nil, "", err
				}
				cred.APISecret = api
				if strings.TrimSpace(in.OperatePassword) == "" {
					cred.OperatePassword = op
				}
			}
			if !validProbeSecret(cred.APISecret) || !validProbeSecret(cred.OperatePassword) {
				return nil, "", access.Problem{Status: 422, Code: "invalid_input"}
			}
		} else {
			rc := rest.DefaultConfig()
			if in.Rest != nil {
				rc = *in.Rest
			}
			var err error
			rcfg, err = rc.ValidateAndNormalize()
			if err != nil {
				return nil, "", access.Problem{Status: 422, Code: "invalid_input"}
			}
			sec := strings.TrimSpace(in.APISecret)
			if sec == "" && catalog.ValidID(in.ID) {
				saved, _, err := store.SavedCredentials(ctx, in.ID, in.PluginID)
				if err != nil {
					return nil, "", err
				}
				sec = saved
			}
			if !validProbeSecret(sec) {
				return nil, "", access.Problem{Status: 422, Code: "invalid_input"}
			}
			rsec = []byte(sec)
		}
		audit.Metadata["pluginId"] = in.PluginID
		target := in.ID
		if target == "" {
			target = in.EndpointID
		}
		return payload{}, target, nil
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	if res.Status != 200 {
		respond(w, res.Status, res.Body)
		return
	}
	defer clear(rsec)

	probeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	proxy := &platform.OutboundProxy{Environment: run.Settings.Mode, MaxResponseBytes: 4 << 20, MaxTimeout: time.Minute}
	probeID := in.ID
	if probeID == "" {
		probeID = "unsaved-probe"
	}
	ref := upstream.AccountRef{AccountID: probeID, PluginID: in.PluginID, Environment: run.Settings.Mode, SiteID: run.SiteID}
	var tester upstream.CatalogTester
	if mofang.Builtin(in.PluginID) {
		loader := func(context.Context, string) (mofang.Account, error) {
			return mofang.Account{Config: mcfg, Endpoint: ep, Version: in.Version, Credentials: cred}, nil
		}
		if in.PluginID == mofang.Finance {
			tester = mofangfinance.New(loader, proxy)
		} else {
			tester = mofangv10.New(loader, proxy)
		}
	} else {
		acc := rest.ResolvedAccount{AccountID: probeID, Endpoint: ep, Config: rcfg, Secret: rsec}
		tester = &rest.Adapter{Loader: staticRestLoader{acc: acc}, Proxy: proxy}
	}
	ov, testErr := tester.TestCatalog(probeCtx, ref)
	if testErr != nil {
		ce := upstream.ClassifyCatalogError(upstream.StageGroups, testErr)
		logID := in.ID
		if !catalog.ValidID(logID) {
			logID = "unsaved"
		}
		log.Printf("catalog connection test failed account=%s stage=%s category=%s http_status=%d", logID, ce.Stage, ce.Category, ce.HTTPStatus)
		cat := ce.Category
		if errors.Is(testErr, upstream.ErrUnsupported) {
			cat = upstream.CatCatalogUnsupported
		}
		respond(w, 200, payload{"ok": false, "message": upstream.CatalogFailureMessage(cat), "category": cat, "stage": ce.Stage})
		return
	}
	respond(w, 200, payload{"ok": true, "groups": ov.Groups, "products": ov.Products})
}
