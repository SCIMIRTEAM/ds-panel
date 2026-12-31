package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/extensions"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
)

func (a *auth) pluginHost(run *install.Runtime) *extensions.Host {
	return &extensions.Host{
		DB:          run.DB,
		Vault:       run.Vault,
		Sandbox:     a.sandbox,
		SiteID:      run.SiteID,
		DataDir:     run.DataDir,
		Environment: run.Settings.Mode,
	}
}

const adminAPIPrefix = "admin/"

func adminAPIRoute(method, sub string) string {
	return method + " " + adminAPIPrefix + sub
}

func canViewAdminAppearance(viewer access.Account) bool {
	for _, perm := range []string{
		"overview.read", "order.summary", "extensions.manage", "users.read",
		"ledger.reconcile", "catalog.manage", "refund.review", "content.manage",
		"site.manage", "delivery.read", "ticket.reply", "ticket.manage",
	} {
		if viewer.Has(perm) {
			return true
		}
	}
	return false
}

func (a *auth) plugins(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/")
	switch route {
	case "GET home/appearance", "GET appearance", adminAPIRoute("GET", "appearance"):
		viewer, err := identity.Session(r.Context(), run.DB, token)
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		area := "portal"
		switch route {
		case "GET home/appearance":
			area = "home"
		case adminAPIRoute("GET", "appearance"):
			if !canViewAdminAppearance(viewer) {
				reject(w, 403, "forbidden")
				return true
			}
			area = "admin"
		}
		h := a.pluginHost(run)
		slots, _ := h.Slots(r.Context(), viewer, area)
		respond(w, 200, payload{"area": area, "theme": h.ActiveTheme(r.Context(), area), "slots": slots})
		return true
	case adminAPIRoute("POST", "plugins/market/refresh"), adminAPIRoute("POST", "plugins/market/review"):
		a.marketFetch(w, r, run, token, route == adminAPIRoute("POST", "plugins/market/review"))
		return true
	case adminAPIRoute("POST", "plugins/test"), adminAPIRoute("POST", "plugins/enable"), adminAPIRoute("POST", "plugins/disable"), adminAPIRoute("POST", "plugins/upgrade"):
		a.pluginLifecycle(w, r, run, token, route)
		return true
	}

	var (
		configIn  extensions.MarketConfig
		packageIn extensions.MarketPackage
		keyIn     extensions.TrustKeyInput
		revokeIn  struct {
			KeyID string `json:"keyId"`
		}
		epIn       extensions.EndpointInput
		importIn   extensions.ImportInput
		grantIn    extensions.GrantInput
		settingsIn extensions.SettingsInput
		restoreIn  extensions.RestoreSettingsInput
		lifeIn     extensions.LifecycleInput
		bindIn     extensions.ThemeBindInput
		replayIn   struct {
			EventID  string `json:"eventId"`
			PluginID string `json:"pluginId"`
		}
		event  string
		recent bool
		form   any
		maxLen int64 = 64 << 10
	)

	switch route {
	case adminAPIRoute("GET", "themes"):
		event = "admin.themes.read"
	case adminAPIRoute("POST", "themes/bind"):
		event, recent, form = "admin.theme.bind", true, &bindIn
	case adminAPIRoute("GET", "plugins/market"):
		event = "admin.market.read"
	case adminAPIRoute("POST", "plugins/market/config"):
		event, recent, form = "admin.market.config", true, &configIn
	case adminAPIRoute("POST", "plugins/market/install"):
		event, recent, form, maxLen = "admin.market.install", true, &packageIn, 15<<20
	case adminAPIRoute("POST", "plugins/preview"):
		event, form = "admin.theme.preview.read", &lifeIn
	case adminAPIRoute("GET", "plugins"):
		event = "admin.plugins.read"
	case adminAPIRoute("GET", "plugins/events"):
		event = "admin.plugins.events.read"
	case adminAPIRoute("POST", "plugins/keys"):
		event, recent, form = "admin.plugin.key.add", true, &keyIn
	case adminAPIRoute("POST", "plugins/keys/revoke"):
		event, recent, form = "admin.plugin.key.revoke", true, &revokeIn
	case adminAPIRoute("POST", "plugins/endpoints"):
		event, recent, form = "admin.plugin.endpoint.save", true, &epIn
	case adminAPIRoute("POST", "plugins/import"):
		event, recent, form, maxLen = "admin.plugin.import", true, &importIn, 15<<20
	case adminAPIRoute("POST", "plugins/grants"):
		event, recent, form = "admin.plugin.grants", true, &grantIn
	case adminAPIRoute("POST", "plugins/settings"):
		event, recent, form = "admin.plugin.settings", true, &settingsIn
	case adminAPIRoute("POST", "plugins/settings/restore"):
		event, recent, form = "admin.plugin.settings.restore", true, &restoreIn
	case adminAPIRoute("POST", "plugins/isolate"):
		event, recent, form = "admin.plugin.isolate", true, &lifeIn
	case adminAPIRoute("POST", "plugins/uninstall"):
		event, recent, form = "admin.plugin.uninstall", true, &lifeIn
	case adminAPIRoute("POST", "plugins/events/replay"):
		event, recent, form = "admin.plugin.event.replay", true, &replayIn
	default:
		return false
	}

	if form != nil && !decode(w, r, form, maxLen) {
		return true
	}

	ctx := r.Context()
	host := a.pluginHost(run)
	var conflictBody payload

	out, err := identity.Audited(ctx, run.DB, token, event, "extensions.manage", recent, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		switch route {
		case adminAPIRoute("GET", "themes"):
			bindings, err := host.ThemeBindings(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			all, err := host.ListPlugins(ctx, tx, "")
			if err != nil {
				return nil, "", err
			}
			themes := []extensions.PluginView{}
			for _, p := range all {
				if p.Kind == "theme" {
					themes = append(themes, p)
				}
			}
			return payload{"bindings": bindings, "themes": themes}, "", nil
		case adminAPIRoute("POST", "themes/bind"):
			bindings, err := host.BindThemeArea(ctx, tx, actor.ID, bindIn)
			if err == nil {
				audit.Metadata["area"] = bindIn.Area
				audit.Metadata["pluginId"] = bindIn.PluginID
			}
			target := bindIn.Area
			if bindIn.PluginID != "" {
				target = bindIn.Area + ":" + bindIn.PluginID
			}
			return payload{"bindings": bindings}, target, err
		case adminAPIRoute("GET", "plugins/market"):
			cfg, err := host.MarketConfig(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			items, err := host.MarketItems(ctx, tx, cfg)
			if errors.Is(err, extensions.ErrSignatureRejected) {
				return payload{"config": cfg, "entries": []extensions.MarketItem{}, "invalidKey": true}, "", nil
			}
			return payload{"config": cfg, "entries": items, "core": extensions.HostCoreVersion, "api": extensions.HostAPIVersion}, "", err
		case "POST admin/plugins/market/config":
			err := host.ConfigureMarket(ctx, tx, configIn)
			return payload{"config": configIn}, configIn.Mode, err
		case "POST admin/plugins/market/install":
			cfg, err := host.MarketConfig(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			v, order, err := host.InstallMarketPackage(ctx, tx, actor.ID, cfg, packageIn)
			audit.Metadata["version"] = v.Version
			audit.Metadata["digest"] = v.Digest
			return payload{"version": v, "installOrder": order}, packageIn.ID, err
		case "POST admin/plugins/preview":
			t, err := host.PreviewTheme(ctx, tx, lifeIn.PluginID, lifeIn.Version)
			return payload{"theme": t}, lifeIn.PluginID, err
		case "GET admin/plugins":
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return nil, "", access.Problem{Status: 400, Code: "invalid_filter"}
			}
			for k, vs := range q {
				if k != "id" || len(vs) != 1 || len(vs[0]) > 128 {
					return nil, "", access.Problem{Status: 400, Code: "invalid_filter"}
				}
			}
			list, err := host.ListPlugins(ctx, tx, q.Get("id"))
			if err != nil {
				return nil, "", err
			}
			keys, err := host.ListTrustKeys(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			eps, err := host.ListEndpoints(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			bindings, err := host.ThemeBindings(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			return payload{"plugins": list, "trustKeys": keys, "endpoints": eps, "themeBindings": bindings, "demoMode": run.Settings.Mode == "demo"}, "", nil

		case "GET admin/plugins/events":
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return nil, "", access.Problem{Status: 400, Code: "invalid_filter"}
			}
			for k, vs := range q {
				if (k != "plugin" && k != "state" && k != "offset") || len(vs) != 1 || len(vs[0]) > 128 {
					return nil, "", access.Problem{Status: 400, Code: "invalid_filter"}
				}
			}
			off, _ := strconv.Atoi("0" + q.Get("offset"))
			list, err := host.ListEventDeliveries(ctx, tx, q.Get("plugin"), q.Get("state"), off)
			return payload{"deliveries": list}, "", err

		case "POST admin/plugins/keys":
			k, err := host.AddTrustKey(ctx, tx, actor.ID, keyIn)
			return payload{"key": k}, k.KeyID, err

		case "POST admin/plugins/keys/revoke":
			err := host.RevokeTrustKey(ctx, tx, actor.ID, revokeIn.KeyID)
			return payload{"revoked": true}, revokeIn.KeyID, err

		case "POST admin/plugins/endpoints":
			ep, err := host.SaveEndpoint(ctx, tx, actor.ID, epIn)
			return payload{"endpoint": ep}, ep.ID, err

		case "POST admin/plugins/import":
			ver, order, err := host.ImportPackage(ctx, tx, actor.ID, importIn)
			if err == nil {
				audit.Metadata["version"] = ver.Version
				audit.Metadata["digest"] = ver.Digest
			}
			return payload{"version": ver, "installOrder": order}, ver.Manifest.ID, err

		case "POST admin/plugins/grants":
			granted, err := host.SetGrants(ctx, tx, actor.ID, grantIn)
			if err == nil {
				audit.Metadata["version"] = grantIn.Version
				audit.Metadata["count"] = len(granted)
			}
			return payload{"grants": granted}, grantIn.PluginID, err

		case "POST admin/plugins/settings":
			rev, err := host.SaveSettings(ctx, tx, actor.ID, settingsIn)
			var sc extensions.SettingsConflictError
			if errors.As(err, &sc) {
				conflictBody = payload{
					"error":           "settings_conflict",
					"currentRevision": sc.CurrentRevision,
					"diff":            sc.Diff,
				}
				return nil, settingsIn.PluginID, access.Problem{Status: 409, Code: "settings_conflict"}
			}
			if err == nil {
				audit.Metadata["revision"] = rev.Revision
			}
			return payload{"settings": rev}, settingsIn.PluginID, err

		case "POST admin/plugins/settings/restore":
			rev, err := host.RestoreSettings(ctx, tx, actor.ID, restoreIn)
			if err == nil {
				audit.Metadata["restoredFrom"] = restoreIn.TargetRevision
				audit.Metadata["revision"] = rev.Revision
			}
			return payload{"settings": rev}, restoreIn.PluginID, err

		case "POST admin/plugins/isolate":
			err := host.EmergencyIsolate(ctx, tx, actor.ID, lifeIn.PluginID)
			return payload{"isolated": true}, lifeIn.PluginID, err

		case "POST admin/plugins/uninstall":
			err := host.Uninstall(ctx, tx, actor.ID, lifeIn.PluginID, lifeIn.PurgeData)
			if err == nil {
				audit.Metadata["purgeData"] = lifeIn.PurgeData
			}
			return payload{"uninstalled": true}, lifeIn.PluginID, err

		case "POST admin/plugins/events/replay":
			err := host.ReplayDelivery(ctx, tx, replayIn.EventID, replayIn.PluginID)
			if err == nil {
				audit.Metadata["eventId"] = replayIn.EventID
			}
			return payload{"replayed": true, "eventId": replayIn.EventID}, replayIn.PluginID, err
		}
		return nil, "", access.Problem{Status: 404, Code: "not_found"}
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return true
	}
	if conflictBody != nil && out.Status == 409 {
		respond(w, 409, conflictBody)
		return true
	}
	respond(w, out.Status, out.Body)
	return true
}

// pluginLifecycle handles operations that execute Wasm modules strictly outside
// database transactions (test, enable, disable/drain, upgrade/rollback).
func (a *auth) pluginLifecycle(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, route string) {
	var in extensions.LifecycleInput
	if !decode(w, r, &in, 16<<10) {
		return
	}
	recent := route != "POST admin/plugins/test"
	eventMap := map[string]string{
		"POST admin/plugins/test":    "admin.plugin.test",
		"POST admin/plugins/enable":  "admin.plugin.enable",
		"POST admin/plugins/disable": "admin.plugin.disable",
		"POST admin/plugins/upgrade": "admin.plugin.upgrade",
	}
	event := eventMap[route]

	ctx := r.Context()
	// Phase 1: verify session, extensions.manage permission and recent reauth.
	var actorID string
	check, err := identity.Audited(ctx, run.DB, token, event+".read", "extensions.manage", recent, func(_ *sql.Tx, actor access.Account, _ identity.Audit) (payload, string, error) {
		actorID = actor.ID
		return payload{}, in.PluginID, nil
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	if check.Status != 200 {
		respond(w, check.Status, check.Body)
		return
	}

	// Phase 2: execute Wasm lifecycle step outside any database transaction.
	host := a.pluginHost(run)
	var body payload
	var opErr error
	var approvalErr extensions.CapabilityApprovalError
	var hasApprovalErr bool

	switch route {
	case "POST admin/plugins/test":
		res, durMs, err := host.TestConnection(ctx, in.PluginID, in.Version)
		opErr = err
		body = payload{"result": res, "durationMs": durMs}
	case adminAPIRoute("POST", "plugins/enable"):
		opErr = host.EnableForAreas(ctx, actorID, in.PluginID, in.Version, in.Area, in.Areas)
		body = payload{"enabled": true, "version": in.Version}
	case "POST admin/plugins/disable":
		opErr = host.Disable(ctx, actorID, in.PluginID)
		body = payload{"disabled": true}
	case "POST admin/plugins/upgrade":
		opErr = host.Upgrade(ctx, actorID, in.PluginID, in.Version, in.ApproveCapabilities)
		if errors.As(opErr, &approvalErr) {
			hasApprovalErr = true
		}
		body = payload{"upgraded": true, "version": in.Version}
	}

	// Phase 3: write final audit entry and return structured status.
	auditRes, aerr := identity.Audited(ctx, run.DB, token, event, "extensions.manage", recent, func(_ *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
		if in.Version != "" {
			audit.Metadata["version"] = in.Version
		}
		if hasApprovalErr {
			return nil, in.PluginID, extensions.ErrCapabilityApproval
		}
		if opErr != nil {
			var p access.Problem
			if errors.As(opErr, &p) {
				return nil, in.PluginID, p
			}
			return nil, in.PluginID, access.Problem{Status: 409, Code: "plugin_operation_failed"}
		}
		return body, in.PluginID, nil
	})
	if aerr != nil {
		reject(w, 503, "unavailable")
		return
	}
	if hasApprovalErr && auditRes.Status == 409 {
		respond(w, 409, payload{
			"error":   "capability_approval_required",
			"added":   approvalErr.Added,
			"removed": approvalErr.Removed,
		})
		return
	}
	respond(w, auditRes.Status, auditRes.Body)
}

// runSyncHook checks whether any enabled plugin registers hookName, validates
// the caller's session/permission and runs the blocking sync hook BEFORE the
// core business transaction starts.
func (a *auth) runSyncHook(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, hookName, permission string, summary any) bool {
	if a.sandbox == nil {
		return true
	}
	var hasHook bool
	if run.DB.QueryRowContext(r.Context(), `SELECT EXISTS(
 SELECT FROM plugins p JOIN plugin_versions pv ON pv.plugin_id=p.plugin_id AND pv.version=p.active_version
 WHERE p.state='enabled' AND (p.circuit_open_until IS NULL OR p.circuit_open_until<=clock_timestamp())
   AND EXISTS(SELECT FROM jsonb_array_elements(pv.manifest->'hooks') h WHERE h->>'name'=$1))`, hookName).Scan(&hasHook) != nil || !hasHook {
		return true
	}
	// Core authorization must run before invoking any sync hook (PLAN.md 6.3).
	authRes, err := identity.Authorized(r.Context(), run.DB, token, "hook.preflight.read", permission, func(_ *sql.Tx, _ access.Account) (payload, string, error) {
		return payload{}, "", nil
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return false
	}
	if authRes.Status != 200 {
		respond(w, authRes.Status, authRes.Body)
		return false
	}
	vr, hookErr := a.pluginHost(run).RunValidationHook(r.Context(), hookName, summary)
	if hookErr != nil {
		if errors.Is(hookErr, extensions.ErrHookRejected) {
			respond(w, 409, payload{"error": "hook_rejected", "reasonCode": vr.ReasonCode, "message": vr.Message})
			return false
		}
		respond(w, 503, payload{"error": "hook_unavailable", "reasonCode": vr.ReasonCode, "message": "扩展校验超时或暂不可用，请稍后重试。"})
		return false
	}
	return true
}
