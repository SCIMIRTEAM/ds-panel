package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/extensions"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/services"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
	"ds-panel/internal/upstream/mofang"
	"ds-panel/internal/upstream/mofangfinance"
	"ds-panel/internal/upstream/mofangv10"
	"ds-panel/internal/upstream/rest"
)

func upstreamRegistry(run *install.Runtime) *upstream.Registry {
	reg := upstream.NewRegistry()
	if run.Settings.Mode == "demo" {
		reg.Register("mock", mock.Adapter{DB: run.DB})
	}
	reg.Register(rest.PluginID, &rest.Adapter{
		Loader: rest.PGAccountLoader{
			DB:          run.DB,
			Vault:       run.Vault,
			Environment: run.Settings.Mode,
		},
		Proxy: &platform.OutboundProxy{
			Environment: run.Settings.Mode,
		},
	})
	proxy := &platform.OutboundProxy{Environment: run.Settings.Mode, MaxResponseBytes: 4 << 20, MaxTimeout: time.Minute}
	reg.Register(mofangfinance.PluginID, mofangfinance.New(mofang.PGLoader(run.DB, run.Vault, mofangfinance.PluginID), proxy))
	reg.Register(mofangv10.PluginID, mofangv10.New(mofang.PGLoader(run.DB, run.Vault, mofangv10.PluginID), proxy))
	return reg
}

func (a *auth) registry(run *install.Runtime) *upstream.Registry {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.upstreams == nil || a.upstreamDB != run.DB {
		a.upstreams = upstreamRegistry(run)
		a.upstreamDB = run.DB
	}
	return a.upstreams
}

func (a *auth) services(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	if a.instanceDisplayRoute(w, r, run, token) {
		return true
	}
	route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/")
	switch route {
	case "POST admin/operations/lookup":
		a.manualLookup(w, r, run, token)
		return true
	case "POST admin/operations/link":
		a.manualLink(w, r, run, token)
		return true
	case "POST admin/operations/close":
		a.manualClose(w, r, run, token)
		return true
	}

	var (
		renewIn     services.RenewInput
		suspendIn   services.SuspendInput
		resumeIn    services.ResumeInput
		termIn      services.TerminateInput
		syncIn      services.SyncInput
		mockIn      services.MockControlInput
		epIn        extensions.EndpointInput
		interveneIn services.InterventionInput
		event       string
		permission  string
		recent      bool
		form        any
	)

	switch route {
	case "GET services":
		event, permission = "services.read", "service.use"
	case "POST services/renew":
		event, permission, form = "service.renew.create", "service.use", &renewIn
	case "POST services/suspend":
		event, permission, form = "service.suspend", "service.use", &suspendIn
	case "POST services/resume":
		event, permission, form = "service.resume", "service.use", &resumeIn
	case "POST services/terminate-request":
		event, permission, recent, form = "service.terminate_request", "service.use", true, &termIn
	case "POST services/sync":
		event, permission, form = "service.sync", "service.use", &syncIn
	case "GET admin/upstreams":
		event, permission = "admin.upstreams.read", "catalog.manage"
	case "POST admin/upstreams/endpoints":
		event, permission, recent, form = "admin.upstream.endpoint.save", "extensions.manage", true, &epIn
	case "POST admin/upstreams/mock":
		event, permission, form = "admin.upstream.mock", "catalog.manage", &mockIn
	case "GET admin/services":
		event, permission = "admin.services.read", "delivery.read"
	case "GET admin/operations":
		event, permission = "admin.operations.read", "delivery.read"
	case "POST admin/services/suspend":
		event, permission, form = "admin.service.suspend", "service.manage", &suspendIn
	case "POST admin/services/resume":
		event, permission, form = "admin.service.resume", "service.manage", &resumeIn
	case "POST admin/services/terminate":
		event, permission, recent, form = "admin.service.terminate", "service.terminate", true, &termIn
	case "POST admin/services/sync":
		event, permission, form = "admin.service.sync", "service.manage", &syncIn
	case "POST admin/operations/retry":
		event, permission, recent, form = "admin.operation.retry", "service.manage", true, &interveneIn
	case "POST admin/operations/refund":
		event, permission, recent, form = "admin.operation.refund", "refund.review", true, &interveneIn
	default:
		return false
	}

	if form != nil && !decode(w, r, form, 16<<10) {
		return true
	}
	if route == "POST services/terminate-request" || route == "POST admin/services/terminate" {
		if !a.runSyncHook(w, r, run, token, "service.beforeTerminate", permission, map[string]any{
			"serviceId": termIn.ServiceID, "reason": termIn.Reason, "admin": route == "POST admin/services/terminate",
		}) {
			return true
		}
	}
	key := ""
	if headers := r.Header.Values("Idempotency-Key"); len(headers) == 1 {
		key = headers[0]
	}

	ctx := r.Context()
	// Finance reviewers may inspect operations queue to execute refunds on unexecuted orders.
	effectivePerm := permission
	if route == "GET admin/operations" {
		effectivePerm = "account.read"
	}

	out, err := identity.Audited(ctx, run.DB, token, event, effectivePerm, recent, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		if route == "GET admin/operations" && !actor.Has("delivery.read") && !actor.Has("refund.review") {
			return nil, "", access.Problem{Status: 403, Code: "forbidden"}
		}
		store := services.Store{
			Tx:          tx,
			Currency:    run.Settings.Currency,
			Environment: run.Settings.Mode,
			User:        actor.ID,
		}
		switch route {
		case "GET services", "GET admin/services":
			filters, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return nil, "", access.Problem{Status: 400, Code: "invalid_filter"}
			}
			list, err := store.List(ctx, filters, route == "GET admin/services")
			return payload{"services": list}, "", err

		case "GET admin/operations":
			filters, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return nil, "", access.Problem{Status: 400, Code: "invalid_filter"}
			}
			list, err := store.ListOperations(ctx, filters)
			return payload{"operations": list}, "", err

		case "GET admin/upstreams":
			list, err := store.ListUpstreams(ctx)
			if err != nil {
				return nil, "", err
			}
			endpoints, err := a.pluginHost(run).ListEndpoints(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			rows, err := tx.QueryContext(ctx, "SELECT plugin_id,name FROM plugins WHERE kind='upstream' AND state='enabled' ORDER BY name")
			if err != nil {
				return nil, "", err
			}
			defer rows.Close()
			plugins := []payload{}
			for rows.Next() {
				var id, name string
				if err = rows.Scan(&id, &name); err != nil {
					return nil, "", err
				}
				plugins = append(plugins, payload{"id": id, "name": name})
			}
			if err = rows.Err(); err != nil {
				return nil, "", err
			}
			return payload{
				"plugins":            plugins,
				"upstreams":          list,
				"endpoints":          endpoints,
				"mockAllowed":        run.Settings.Mode == "demo",
				"localAllowed":       run.Settings.Mode == "demo",
				"canManageEndpoints": actor.Has("extensions.manage"),
			}, "", nil

		case "POST admin/upstreams/endpoints":
			ep, err := a.pluginHost(run).SaveEndpoint(ctx, tx, actor.ID, epIn)
			if err == nil {
				audit.Metadata["allowLocal"] = ep.AllowLocal
				audit.Metadata["status"] = ep.Status
			}
			return payload{"endpoint": ep}, ep.ID, err

		case "POST admin/upstreams/mock":
			st, err := store.ConfigureMock(ctx, mockIn)
			if err == nil {
				audit.Metadata["mode"] = st.Mode
			}
			return payload{"mock": st}, mockIn.AccountID, err

		case "POST services/renew":
			o, err := store.CreateRenewOrder(ctx, renewIn, key)
			return payload{"order": o}, o.ID, err

		case "POST services/suspend", "POST admin/services/suspend":
			op, err := store.RequestSuspend(ctx, suspendIn, key, route == "POST admin/services/suspend")
			if err == nil {
				audit.Metadata["operationId"] = op.ID
			}
			return payload{"operation": op}, suspendIn.ServiceID, err

		case "POST services/resume", "POST admin/services/resume":
			op, err := store.RequestResume(ctx, resumeIn, key, route == "POST admin/services/resume")
			if err == nil {
				audit.Metadata["operationId"] = op.ID
			}
			return payload{"operation": op}, resumeIn.ServiceID, err

		case "POST services/terminate-request":
			intentID, err := store.RequestTerminateUser(ctx, termIn)
			if err == nil {
				audit.Metadata["intentId"] = intentID
				audit.Metadata["reason"] = termIn.Reason
			}
			return payload{"intentId": intentID, "status": "terminating"}, termIn.ServiceID, err

		case "POST admin/services/terminate":
			op, err := store.ExecuteTerminateAdmin(ctx, termIn, key)
			if err == nil {
				audit.Metadata["operationId"] = op.ID
				audit.Metadata["reason"] = termIn.Reason
			}
			return payload{"operation": op}, termIn.ServiceID, err

		case "POST services/sync", "POST admin/services/sync":
			err := store.EnqueueSync(ctx, syncIn.ServiceID, route == "POST admin/services/sync")
			return payload{"queued": true}, syncIn.ServiceID, err

		case "POST admin/operations/retry":
			op, err := store.ManualRetry(ctx, audit.RequestID, interveneIn)
			if err == nil {
				audit.Metadata["action"] = "retry"
			}
			return payload{"operation": op}, interveneIn.OperationID, err

		case "POST admin/operations/refund":
			res, err := store.ManualRefund(ctx, audit.RequestID, key, interveneIn)
			if err == nil {
				audit.Metadata["action"] = "refund"
				audit.Metadata["replay"] = res.Replay
			}
			return payload{"settlement": res}, res.OrderID, err
		}
		return nil, "", access.Problem{Status: 404, Code: "not_found"}
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return true
	}
	if route == "GET services" && out.Status == 200 {
		if tags := a.pluginHost(run).RunDecorationHook(ctx, "service.decorate", map[string]any{"surface": "portal"}); len(tags) > 0 {
			out.Body["decorations"] = tags
		}
	}
	if (route == "POST services/sync" || route == "POST admin/services/sync") && out.Status == 200 {
		wk := &services.Worker{DB: run.DB, Registry: a.registry(run), Environment: run.Settings.Mode}
		if ok, syncErr := wk.SyncServiceNow(ctx, syncIn.ServiceID); syncErr == nil {
			out.Body["synced"] = ok
		}
	}
	respond(w, out.Status, out.Body)
	return true
}

func (a *auth) manualLookup(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) {
	var in services.InterventionInput
	if !decode(w, r, &in, 16<<10) {
		return
	}
	ctx := r.Context()
	var target services.LookupTarget
	prep, err := identity.Authorized(ctx, run.DB, token, "admin.operation.lookup.read", "service.manage", func(tx *sql.Tx, actor access.Account) (payload, string, error) {
		store := services.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, User: actor.ID}
		t, err := store.PrepareLookup(ctx, in)
		target = t
		return payload{}, t.OperationID, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	if prep.Status != 200 {
		respond(w, prep.Status, prep.Body)
		return
	}

	// Execute upstream LookupOperation strictly outside database transactions.
	reg := a.registry(run)
	adapter, resErr := reg.Resolve(target.PluginID, run.Settings.Mode)
	var rawRes upstream.OperationResult
	var caps upstream.CapabilitySet
	var callErr error
	if resErr != nil {
		callErr = resErr
	} else {
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		caps, callErr = adapter.Capabilities(callCtx, upstream.AccountRef{
			AccountID: target.AccountID, PluginID: target.PluginID, Environment: run.Settings.Mode,
		})
		if callErr == nil {
			if !caps.AsyncQuery {
				rawRes = upstream.OperationResult{Outcome: upstream.OutcomeUnknown, ErrorCode: upstream.ErrNotSupported, SafeMessage: "upstream adapter does not support lookup"}
			} else {
				rawRes, callErr = adapter.LookupOperation(callCtx, upstream.OperationRef{
					AccountID:      target.AccountID,
					OperationID:    target.OperationID,
					IdempotencyKey: target.RequestKey,
					RemoteTaskID:   target.RemoteTaskID,
					ServiceID:      target.ServiceID,
					Action:         target.Action,
				})
			}
		}
	}
	var prevExp *time.Time
	if target.Action == "renew" && target.SvcExpiresAt.Valid {
		t := target.SvcExpiresAt.Time.UTC()
		prevExp = &t
	}
	norm := upstream.NormalizeResult(target.Action, rawRes, callErr, prevExp)

	out, err := identity.Audited(ctx, run.DB, token, "admin.operation.lookup", "service.manage", false, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		store := services.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, User: actor.ID}
		op, err := store.ApplyManualLookup(ctx, audit.RequestID, in, norm, caps)
		if err == nil {
			audit.Metadata["outcome"] = string(norm.Outcome)
		}
		return payload{"operation": op, "result": norm}, target.OperationID, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	respond(w, out.Status, out.Body)
}

func (a *auth) manualLink(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) {
	var in services.LinkInput
	if !decode(w, r, &in, 16<<10) {
		return
	}
	ctx := r.Context()
	var target services.LookupTarget
	prep, err := identity.Audited(ctx, run.DB, token, "admin.operation.link.read", "service.manage", true, func(tx *sql.Tx, actor access.Account, _ identity.Audit) (payload, string, error) {
		store := services.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, User: actor.ID}
		t, err := store.PrepareLink(ctx, in)
		target = t
		return payload{}, t.OperationID, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	if prep.Status != 200 {
		respond(w, prep.Status, prep.Body)
		return
	}

	// Verify the remote instance exists via SyncStatus outside any database transaction.
	reg := a.registry(run)
	adapter, resErr := reg.Resolve(target.PluginID, run.Settings.Mode)
	if resErr != nil {
		reject(w, 409, "upstream_disabled")
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	snap, callErr := adapter.SyncStatus(callCtx, upstream.InstanceRef{
		AccountID: target.AccountID,
		RemoteID:  strings.TrimSpace(in.RemoteID),
	})
	if callErr != nil {
		reject(w, 503, "unavailable")
		return
	}

	out, err := identity.Audited(ctx, run.DB, token, "admin.operation.link", "service.manage", true, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		store := services.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, User: actor.ID}
		op, err := store.ApplyManualLink(ctx, audit.RequestID, in, snap)
		if err == nil {
			audit.Metadata["remoteId"] = strings.TrimSpace(in.RemoteID)
		}
		return payload{"operation": op}, target.OperationID, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	respond(w, out.Status, out.Body)
}

func (a *auth) manualClose(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) {
	var in services.CloseoutInput
	if !decode(w, r, &in, 16<<10) {
		return
	}
	ctx := r.Context()
	var target services.LookupTarget
	prep, err := identity.Audited(ctx, run.DB, token, "admin.operation.close.read", "service.manage", true, func(tx *sql.Tx, actor access.Account, _ identity.Audit) (payload, string, error) {
		store := services.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, User: actor.ID}
		t, err := store.PrepareClose(ctx, in)
		target = t
		return payload{}, t.OperationID, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	if prep.Status != 200 {
		respond(w, prep.Status, prep.Body)
		return
	}

	// Verify live upstream state outside DB transaction when a remote resource exists.
	var snap *upstream.ServiceSnapshot
	if target.RemoteID.Valid && target.RemoteID.String != "" {
		reg := a.registry(run)
		adapter, resErr := reg.Resolve(target.PluginID, run.Settings.Mode)
		if resErr != nil {
			reject(w, 409, "upstream_disabled")
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		s, callErr := adapter.SyncStatus(callCtx, upstream.InstanceRef{
			AccountID: target.AccountID,
			RemoteID:  target.RemoteID.String,
		})
		if callErr != nil {
			reject(w, 503, "unavailable")
			return
		}
		snap = &s
	}

	out, err := identity.Audited(ctx, run.DB, token, "admin.operation.close", "service.manage", true, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		store := services.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, User: actor.ID}
		op, err := store.ApplyManualClose(ctx, audit.RequestID, in, snap)
		if err == nil {
			audit.Metadata["resolution"] = in.Resolution
		}
		return payload{"operation": op}, target.OperationID, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	respond(w, out.Status, out.Body)
}
