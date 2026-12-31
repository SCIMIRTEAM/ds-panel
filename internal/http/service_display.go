package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/services"
	"ds-panel/internal/upstream"
)

var instanceKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,80}$`)

type instanceActionInput struct {
	ServiceID        string `json:"serviceId"`
	ServiceIDSnake   string `json:"service_id"`
	Action           string `json:"action"`
	Password         string `json:"password"`
	OSID             string `json:"osId"`
	OSIDSnake        string `json:"os_id"`
	OSGroup          string `json:"osGroup"`
	OSName           string `json:"osName"`
	ForceShutdown    bool   `json:"forceShutdown"`
	ForceShutdownOld bool   `json:"force_shutdown"`
	Confirm          bool   `json:"confirm"`
	Backup           bool   `json:"backup"`
}

func (in instanceActionInput) sid() string {
	if in.ServiceID != "" {
		return in.ServiceID
	}
	return in.ServiceIDSnake
}

func (in instanceActionInput) osID() string {
	if in.OSID != "" {
		return in.OSID
	}
	return in.OSIDSnake
}

func decodeOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength == 0 {
		return true
	}
	return decode(w, r, v, 16<<10)
}

func respondProblem(w http.ResponseWriter, res identity.Result, err error) {
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	respond(w, res.Status, res.Body)
}

func displayStore(tx *sql.Tx, run *install.Runtime, userID string) services.Store {
	return services.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, User: userID}
}

func (a *auth) instanceDisplayRoute(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	if r.Method == http.MethodGet {
		for _, prefix := range []string{"services/", "admin/services/"} {
			if strings.HasPrefix(trimmed, prefix) && strings.HasSuffix(trimmed, "/vnc/ws") {
				id := strings.TrimSuffix(strings.TrimPrefix(trimmed, prefix), "/vnc/ws")
				if catalog.ValidID(id) {
					proxyVNCWebsocket(w, r, id)
					return true
				}
			}
		}
	}
	if r.Method == http.MethodPost && trimmed == "admin/upstreams/sync" {
		a.syncUpstreamAccount(w, r, run, token)
		return true
	}

	switch r.Method + " " + trimmed {
	case "POST services/power", "POST admin/services/power",
		"POST services/password", "POST admin/services/password",
		"POST services/reinstall", "POST admin/services/reinstall",
		"POST services/vnc", "POST admin/services/vnc":
		admin := strings.HasPrefix(trimmed, "admin/")
		var in instanceActionInput
		if !decode(w, r, &in, 16<<10) {
			return true
		}
		id := in.sid()
		if !catalog.ValidID(id) {
			reject(w, 422, "invalid_service")
			return true
		}
		switch strings.TrimPrefix(trimmed, "admin/") {
		case "services/power":
			a.instancePower(w, r, run, token, id, in.Action, admin)
		case "services/password":
			a.instancePassword(w, r, run, token, id, in.Password, admin)
		case "services/reinstall":
			a.instanceReinstall(w, r, run, token, id, in, admin)
		case "services/vnc":
			a.instanceVNC(w, r, run, token, id, admin)
		}
		return true
	}

	admin := false
	rest := ""
	if strings.HasPrefix(trimmed, "admin/services/") {
		admin = true
		rest = strings.TrimPrefix(trimmed, "admin/services/")
	} else if strings.HasPrefix(trimmed, "services/") {
		rest = strings.TrimPrefix(trimmed, "services/")
	} else {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 1 || !catalog.ValidID(parts[0]) {
		return false
	}
	id := parts[0]
	if len(parts) == 1 {
		if r.Method == http.MethodGet {
			a.instanceDetail(w, r, run, token, id, admin)
			return true
		}
		return false
	}
	if len(parts) != 2 {
		return false
	}
	switch parts[1] {
	case "power":
		if r.Method == http.MethodPost {
			var in instanceActionInput
			if decode(w, r, &in, 16<<10) {
				a.instancePower(w, r, run, token, id, in.Action, admin)
			}
			return true
		}
	case "status":
		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			a.instanceStatus(w, r, run, token, id, admin)
			return true
		}
	case "password":
		if r.Method == http.MethodPost {
			var in instanceActionInput
			if decode(w, r, &in, 16<<10) {
				a.instancePassword(w, r, run, token, id, in.Password, admin)
			}
			return true
		}
	case "reinstall":
		if r.Method == http.MethodPost {
			var in instanceActionInput
			if decode(w, r, &in, 16<<10) {
				a.instanceReinstall(w, r, run, token, id, in, admin)
			}
			return true
		}
	case "os":
		if r.Method == http.MethodGet {
			a.instanceOS(w, r, run, token, id, admin)
			return true
		}
	case "vnc":
		if r.Method == http.MethodPost || r.Method == http.MethodGet {
			a.instanceVNC(w, r, run, token, id, admin)
			return true
		}
	case "monitor":
		if r.Method == http.MethodGet {
			a.instanceMonitor(w, r, run, token, id, admin)
			return true
		}
	case "logs":
		if r.Method == http.MethodGet {
			a.instanceLogs(w, r, run, token, id, admin)
			return true
		}
	}
	return false
}

func instancePerms(admin bool, manage bool) (string, string) {
	if admin {
		if manage {
			return "service.manage", "admin.service.instance"
		}
		return "delivery.read", "admin.services.read"
	}
	return "service.use", "services.read"
}

func (a *auth) authorizeTargetUser(ctx context.Context, run *install.Runtime, token, serviceID string, admin bool, perm, event string) (services.ServiceTarget, string, identity.Result, error) {
	var target services.ServiceTarget
	var userID string
	res, err := identity.Authorized(ctx, run.DB, token, event, perm, func(tx *sql.Tx, actor access.Account) (map[string]any, string, error) {
		store := displayStore(tx, run, actor.ID)
		t, err := store.FindServiceTarget(ctx, serviceID, admin)
		target = t
		userID = actor.ID
		if err != nil {
			return nil, "", err
		}
		return payload{}, serviceID, nil
	})
	return target, userID, res, err
}

func (a *auth) authorizeAdminAccount(ctx context.Context, run *install.Runtime, token string, admin bool, perm, event, accountID string, needAccount bool) (string, identity.Result, error) {
	var actorID string
	res, err := identity.Authorized(ctx, run.DB, token, event, perm, func(tx *sql.Tx, actor access.Account) (map[string]any, string, error) {
		actorID = actor.ID
		if needAccount {
			var enabled bool
			err := tx.QueryRowContext(ctx, `SELECT status='enabled' FROM upstream_accounts WHERE id=$1`, accountID).Scan(&enabled)
			if err != nil || !enabled {
				return nil, "", catalog.Unavailable
			}
		}
		return payload{}, accountID, nil
	})
	return actorID, res, err
}

func detailPayload(d services.ServiceDetail) payload {
	b, _ := json.Marshal(d)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	m["service"] = d
	return payload(m)
}

func buildStoredDetail(ctx context.Context, tx *sql.Tx, run *install.Runtime, userID, serviceID string, admin bool, capsMap map[string]bool) (services.ServiceDetail, error) {
	store := displayStore(tx, run, userID)
	t, err := store.FindServiceTarget(ctx, serviceID, admin)
	if err != nil {
		return services.ServiceDetail{}, err
	}
	d := services.ServiceDetail{Service: t.Service}
	d.Capabilities = capsMap
	d.Actions = services.InstanceActions(capsMap, t.Service.Actions, len(t.Service.Actions) > 0)
	d.DaysLeft = services.ComputeDaysLeft(d.ExpiresAt)
	return d, nil
}

func (a *auth) loadStoredDetail(ctx context.Context, run *install.Runtime, userID, serviceID string, admin bool, capsMap map[string]bool) (services.ServiceDetail, error) {
	tx, err := run.DB.BeginTx(ctx, nil)
	if err != nil {
		return services.ServiceDetail{}, err
	}
	defer tx.Rollback()
	d, err := buildStoredDetail(ctx, tx, run, userID, serviceID, admin, capsMap)
	if err != nil {
		return d, err
	}
	return d, tx.Commit()
}

func (a *auth) instanceDetail(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID string, admin bool) {
	perm, event := instancePerms(admin, false)
	target, actorID, res, err := a.authorizeTargetUser(r.Context(), run, token, serviceID, admin, perm, event)
	if err != nil || res.Status != 200 {
		respondProblem(w, res, err)
		return
	}
	ctx := r.Context()
	d, err := a.loadStoredDetail(ctx, run, actorID, serviceID, admin, map[string]bool{})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	adapter, resolveErr := a.registry(run).Resolve(target.PluginID, run.Settings.Mode)
	if resolveErr == nil && adapter != nil {
		d.Capabilities = services.InstanceCapabilities(adapter, nil)
	}
	now := time.Now().UTC()
	detailAt := now
	if resolveErr == nil && adapter != nil && target.Enabled && target.Service.RemoteID != "" && target.Service.Status != upstream.StatusTerminated {
		ref := upstream.InstanceRef{AccountID: target.AccountID, RemoteID: target.Service.RemoteID}
		if reader, ok := adapter.(upstream.HostDetailReader); ok {
			callCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			h, callErr := reader.HostDetail(callCtx, ref)
			cancel()
			if callErr == nil && (h.RemoteID == "" || h.RemoteID == ref.RemoteID) {
				tx, txErr := run.DB.BeginTx(ctx, nil)
				if txErr == nil {
					store := displayStore(tx, run, actorID)
					saveErr := store.SaveHostCache(ctx, serviceID, h, upstream.PowerInfo{})
					if saveErr == nil {
						fresh, freshErr := buildStoredDetail(ctx, tx, run, actorID, serviceID, admin, d.Capabilities)
						if freshErr == nil && tx.Commit() == nil {
							d = fresh
						} else {
							_ = tx.Rollback()
						}
					} else {
						_ = tx.Rollback()
					}
				}
				d.Live = true
				d.DetailAt = &detailAt
				d.Password = ""
				if !admin {
					d.Password = h.Password
				}
			}
		} else if ps, ok := adapter.(upstream.PowerStatusReader); ok {
			callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			info, callErr := ps.PowerStatus(callCtx, ref)
			cancel()
			if callErr == nil {
				info = info.WithLabel()
				tx, txErr := run.DB.BeginTx(ctx, nil)
				if txErr == nil {
					if displayStore(tx, run, actorID).SavePowerState(ctx, serviceID, info) == nil {
						_ = tx.Commit()
						d.Power = info
					} else {
						_ = tx.Rollback()
					}
				}
				d.Live = true
				d.DetailAt = &detailAt
			}
		}
	}
	moduleActions := d.Service.Actions
	d.Actions = services.InstanceActions(d.Capabilities, moduleActions, len(moduleActions) > 0)
	d.DaysLeft = services.ComputeDaysLeft(d.ExpiresAt)
	if d.Password == "" {
		// Never leak a cached password (none is stored); ensure omitted field.
		d.Password = ""
	}
	respond(w, http.StatusOK, detailPayload(d))
}

func (a *auth) instanceStatus(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID string, admin bool) {
	perm, event := instancePerms(admin, false)
	target, actorID, res, err := a.authorizeTargetUser(r.Context(), run, token, serviceID, admin, perm, event)
	if err != nil || res.Status != 200 {
		respondProblem(w, res, err)
		return
	}
	adapter, resolveErr := a.registry(run).Resolve(target.PluginID, run.Settings.Mode)
	if resolveErr != nil || adapter == nil || target.Service.RemoteID == "" {
		reject(w, 409, "operation_unsupported")
		return
	}
	ref := upstream.InstanceRef{AccountID: target.AccountID, RemoteID: target.Service.RemoteID}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var info upstream.PowerInfo
	called := false
	if ps, ok := adapter.(upstream.PowerStatusReader); ok {
		info, err = ps.PowerStatus(ctx, ref)
		called = true
	} else if hd, ok := adapter.(upstream.HostDetailReader); ok {
		var h upstream.HostDetail
		h, err = hd.HostDetail(ctx, ref)
		info = upstream.MapUpstreamPower(h.PowerStatus, h.PowerDes)
		called = true
	}
	if !called || err != nil {
		reject(w, 409, "operation_unsupported")
		return
	}
	info = info.WithLabel()
	tx, err := run.DB.BeginTx(r.Context(), nil)
	if err == nil {
		err = displayStore(tx, run, actorID).SavePowerState(r.Context(), serviceID, info)
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	respond(w, 200, payload{"power": info, "powerStatus": info.Status})
}

func (a *auth) instancePower(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID, action string, admin bool) {
	if !upstream.ValidPowerAction(action) {
		reject(w, 422, "invalid_service")
		return
	}
	var in instanceActionInput
	in.Action = action
	a.executeInstanceMutation(w, r, run, token, "power", serviceID, admin, in)
}

func (a *auth) instancePassword(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID, password string, admin bool) {
	if !services.ValidInstancePassword(password) {
		reject(w, 422, "invalid_password")
		return
	}
	a.executeInstanceMutation(w, r, run, token, "password", serviceID, admin, instanceActionInput{Password: password})
}

func (a *auth) instanceReinstall(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID string, in instanceActionInput, admin bool) {
	osID := in.osID()
	if !services.ValidOSID(osID) {
		reject(w, 422, "invalid_service")
		return
	}
	if in.Password != "" && !services.ValidInstancePassword(in.Password) {
		reject(w, 422, "invalid_password")
		return
	}
	in.OSID, in.OSIDSnake = osID, ""
	a.executeInstanceMutation(w, r, run, token, "reinstall", serviceID, admin, in)
}

func (a *auth) executeInstanceMutation(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, kind, serviceID string, admin bool, in instanceActionInput) {
	if !catalog.ValidID(serviceID) {
		reject(w, 422, "invalid_service")
		return
	}
	perm := "service.use"
	event := "service." + kind
	if admin {
		perm = "service.manage"
		event = "admin.service." + kind
	}
	key := ""
	if headers := r.Header.Values("Idempotency-Key"); len(headers) == 1 {
		key = headers[0]
		if !instanceKeyPattern.MatchString(key) {
			reject(w, 400, "idempotency_required")
			return
		}
	}
	ctx := r.Context()
	var target services.DirectOpTarget
	var replay *services.OperationSummary
	var opID, reqKey string
	prep, err := identity.Audited(ctx, run.DB, token, event+".read", perm, false, func(tx *sql.Tx, actor access.Account, _ identity.Audit) (payload, string, error) {
		store := displayStore(tx, run, actor.ID)
		if key == "" {
			if err := tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&key); err != nil {
				return nil, "", err
			}
		}
		reqKey = kind + ":" + serviceID + ":" + key
		t, existing, err := store.PrepareDirectOp(ctx, serviceID, reqKey, admin)
		if err != nil {
			return nil, "", err
		}
		if existing != nil {
			replay = &*existing
			return payload{}, serviceID, nil
		}
		target = t
		if err := tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&opID); err != nil {
			return nil, "", err
		}
		return payload{}, serviceID, nil
	})
	if err != nil || prep.Status != 200 {
		respondProblem(w, prep, err)
		return
	}
	if replay != nil {
		respond(w, 200, payload{"operation": *replay, "replay": true})
		return
	}

	adapter, resolveErr := a.registry(run).Resolve(target.PluginID, run.Settings.Mode)
	var raw upstream.OperationResult
	var callErr error
	caps := upstream.CapabilitySet{}
	payloadMap := map[string]any{"remoteId": target.RemoteID}
	header := upstream.OperationHeader{OperationID: opID, IdempotencyKey: reqKey, ServiceID: serviceID, ExpectedVersion: target.Version}
	ref := upstream.InstanceRef{AccountID: target.AccountID, RemoteID: target.RemoteID}

	if resolveErr != nil || adapter == nil {
		reject(w, 409, "upstream_disabled")
		return
	}
	{
		capCtx, capCancel := context.WithTimeout(ctx, 5*time.Second)
		caps, _ = adapter.Capabilities(capCtx, upstream.AccountRef{AccountID: target.AccountID, PluginID: target.PluginID, Environment: run.Settings.Mode})
		capCancel()
		callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		switch kind {
		case "power":
			pc, ok := adapter.(upstream.PowerController)
			if !ok {
				callErr = upstream.ErrUnsupported
			} else {
				payloadMap["action"] = in.Action
				raw, callErr = pc.Power(callCtx, upstream.PowerRequest{OperationHeader: header, Instance: ref, Action: in.Action})
			}
		case "reinstall":
			ri, ok := adapter.(upstream.Reinstaller)
			if !ok {
				callErr = upstream.ErrUnsupported
			} else {
				osLabel := in.OSName
				if len(osLabel) > 128 {
					osLabel = ""
				}
				payloadMap["osId"], payloadMap["osGroup"] = in.osID(), in.OSGroup
				payloadMap["osLabel"] = osLabel
				raw, callErr = ri.Reinstall(callCtx, upstream.ReinstallRequest{
					OperationHeader: header, Instance: ref, OSID: in.osID(), OSGroup: in.OSGroup, Password: in.Password,
				})
			}
		case "password":
			pr, ok := adapter.(upstream.PasswordResetter)
			if !ok {
				callErr = upstream.ErrUnsupported
			} else {
				raw, callErr = pr.ResetPassword(callCtx, upstream.ResetPasswordRequest{
					OperationHeader: header, Instance: ref, Password: in.Password,
				})
			}
		}
	}
	norm := upstream.NormalizeResult(kind, raw, callErr, nil)
	actorID := ""
	var op services.OperationSummary
	rec, recErr := identity.Audited(ctx, run.DB, token, event, perm, false, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		actorID = actor.ID
		store := displayStore(tx, run, actor.ID)
		var err error
		op, err = store.RecordDirectOp(ctx, target, kind, reqKey, payloadMap, norm, caps.AsyncQuery)
		if err != nil {
			return nil, "", err
		}
		audit.Metadata["operationId"] = op.ID
		audit.Metadata["outcome"] = string(norm.Outcome)
		return payload{"operation": op}, serviceID, nil
	})
	if recErr != nil || rec.Status != 200 {
		respondProblem(w, rec, recErr)
		return
	}
	if norm.ErrorCode == upstream.ErrNotSupported {
		respond(w, 409, payload{"error": "operation_unsupported", "operation": op})
		return
	}
	if norm.Outcome == upstream.OutcomeRejected {
		respond(w, 409, payload{"error": "upstream_rejected", "operation": op})
		return
	}
	capsMap := services.InstanceCapabilities(adapter, nil)
	detail, _ := a.loadStoredDetail(ctx, run, actorID, serviceID, admin, capsMap)
	_ = actorID
	respond(w, 200, payload{"ok": true, "operation": op, "result": norm, "service": detail})
}

func (a *auth) instanceOS(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID string, admin bool) {
	perm, event := instancePerms(admin, false)
	target, _, res, err := a.authorizeTargetUser(r.Context(), run, token, serviceID, admin, perm, event)
	if err != nil || res.Status != 200 {
		respondProblem(w, res, err)
		return
	}
	adapter, resolveErr := a.registry(run).Resolve(target.PluginID, run.Settings.Mode)
	lister, ok := adapter.(upstream.OSLister)
	if resolveErr != nil || adapter == nil || !ok {
		reject(w, 409, "operation_unsupported")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	list, callErr := lister.OSList(ctx, upstream.InstanceRef{AccountID: target.AccountID, RemoteID: target.Service.RemoteID})
	if callErr != nil {
		if errors.Is(callErr, upstream.ErrUnsupported) {
			reject(w, 409, "operation_unsupported")
		} else {
			reject(w, 502, "os_unavailable")
		}
		return
	}
	if list == nil {
		list = []upstream.OSImage{}
	}
	respond(w, 200, payload{"items": list})
}

func validWebURL(raw, wantScheme string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Hostname() == "" {
		return false
	}
	if wantScheme != "" {
		return u.Scheme == wantScheme
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func (a *auth) instanceVNC(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID string, admin bool) {
	perm := "service.use"
	if admin {
		perm = "service.manage"
	}
	target, actorID, res, err := a.authorizeTargetUser(r.Context(), run, token, serviceID, admin, perm, "service.vnc")
	if err != nil || res.Status != 200 {
		respondProblem(w, res, err)
		return
	}
	adapter, resolveErr := a.registry(run).Resolve(target.PluginID, run.Settings.Mode)
	vnc, ok := adapter.(upstream.VNCProvider)
	if resolveErr != nil || adapter == nil || !ok || target.Service.RemoteID == "" {
		reject(w, 409, "operation_unsupported")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	info, callErr := vnc.VNC(ctx, upstream.InstanceRef{AccountID: target.AccountID, RemoteID: target.Service.RemoteID})
	if callErr != nil {
		if errors.Is(callErr, upstream.ErrUnsupported) {
			reject(w, 409, "operation_unsupported")
		} else {
			reject(w, 502, "vnc_unavailable")
		}
		return
	}
	if info.PageURL != "" && validWebURL(info.PageURL, "") {
		respond(w, 200, payload{"mode": "page", "url": info.PageURL, "password": info.Password})
		return
	}
	if info.WebsocketURL != "" && (validWebURL(info.WebsocketURL, "ws") || validWebURL(info.WebsocketURL, "wss")) {
		ticket := issueConsoleTicket(actorID, serviceID, info.WebsocketURL, info.Headers)
		prefix := "services/"
		if admin {
			prefix = "admin/services/"
		}
		respond(w, 200, payload{
			"mode":     "proxy",
			"path":     "/api/v1/" + prefix + serviceID + "/vnc/ws?ticket=" + url.QueryEscape(ticket),
			"password": info.Password,
		})
		return
	}
	reject(w, 502, "vnc_unavailable")
}

func (a *auth) instanceMonitor(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID string, admin bool) {
	q := r.URL.Query()
	for k, vals := range q {
		if len(vals) != 1 || (k != "metric" && k != "range") {
			reject(w, 422, "invalid_monitor")
			return
		}
	}
	metric := q.Get("metric")
	if metric == "" {
		metric = "cpu"
	}
	if metric == "traffic" {
		metric = "net"
	}
	if metric != "cpu" && metric != "memory" && metric != "disk" && metric != "net" {
		reject(w, 422, "invalid_monitor")
		return
	}
	rangeKey := q.Get("range")
	if rangeKey == "" {
		rangeKey = "1h"
	}
	if rangeKey != "1h" && rangeKey != "24h" && rangeKey != "7d" {
		reject(w, 422, "invalid_monitor")
		return
	}
	perm, event := instancePerms(admin, false)
	target, _, res, err := a.authorizeTargetUser(r.Context(), run, token, serviceID, admin, perm, event)
	if err != nil || res.Status != 200 {
		respondProblem(w, res, err)
		return
	}
	adapter, resolveErr := a.registry(run).Resolve(target.PluginID, run.Settings.Mode)
	mc, ok := adapter.(upstream.MonitorChart)
	if resolveErr != nil || adapter == nil || !ok {
		reject(w, 409, "operation_unsupported")
		return
	}
	cacheKey := serviceID + "|" + metric + "|" + rangeKey
	if pts, unit, hit := instanceCharts.get(cacheKey, time.Now()); hit {
		respond(w, 200, payload{"metric": metric, "unit": unit, "points": pts, "cached": true})
		return
	}
	end := time.Now().UTC()
	dur := time.Hour
	if rangeKey == "24h" {
		dur = 24 * time.Hour
	} else if rangeKey == "7d" {
		dur = 7 * 24 * time.Hour
	}
	start := end.Add(-dur)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	pts, unit, callErr := mc.MonitorChart(ctx, upstream.InstanceRef{AccountID: target.AccountID, RemoteID: target.Service.RemoteID}, metric, start, end)
	if callErr != nil {
		if errors.Is(callErr, upstream.ErrUnsupported) {
			reject(w, 409, "operation_unsupported")
		} else {
			reject(w, 502, "monitor_unavailable")
		}
		return
	}
	if pts == nil {
		pts = []upstream.MetricPoint{}
	}
	instanceCharts.put(cacheKey, pts, unit, time.Now())
	respond(w, 200, payload{"metric": metric, "unit": unit, "points": pts, "cached": false})
}

func (a *auth) instanceLogs(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, serviceID string, admin bool) {
	perm, event := instancePerms(admin, false)
	var items []services.InstanceLogEntry
	target, _, res, err := identityAuthorizedTargetLogs(r.Context(), run, token, serviceID, admin, perm, event, &items)
	if err != nil || res.Status != 200 {
		respondProblem(w, res, err)
		return
	}
	adapter, resolveErr := a.registry(run).Resolve(target.PluginID, run.Settings.Mode)
	logger, hasLogger := adapter.(upstream.HostLogger)
	if resolveErr == nil && adapter != nil && hasLogger && target.Enabled && target.Service.RemoteID != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		remoteLogs, callErr := logger.Logs(ctx, upstream.InstanceRef{AccountID: target.AccountID, RemoteID: target.Service.RemoteID})
		cancel()
		if callErr == nil {
			for i, row := range remoteLogs {
				id := row.ID
				if id == "" {
					id = strconv.Itoa(i + 1)
				}
				t := row.Time
				if t.IsZero() {
					t = time.Now().UTC()
				}
				detail := row.Detail
				hasHan := strings.IndexFunc(detail, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
				lower := strings.ToLower(detail)
				if !hasHan || strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || len(detail) > 200 {
					detail = "上游平台记录了实例变更"
				}
				items = append(items, services.InstanceLogEntry{
					ID: "upstream-" + id, Kind: "upstream", Action: "", Detail: detail, CreatedAt: t.UTC(), Source: "upstream",
				})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	if len(items) > 100 {
		items = items[:100]
	}
	if items == nil {
		items = []services.InstanceLogEntry{}
	}
	respond(w, 200, payload{"items": items, "logs": items})
}

func identityAuthorizedTargetLogs(ctx context.Context, run *install.Runtime, token, serviceID string, admin bool, perm, event string, items *[]services.InstanceLogEntry) (services.ServiceTarget, string, identity.Result, error) {
	var target services.ServiceTarget
	res, err := identity.Authorized(ctx, run.DB, token, event, perm, func(tx *sql.Tx, actor access.Account) (map[string]any, string, error) {
		store := displayStore(tx, run, actor.ID)
		t, err := store.FindServiceTarget(ctx, serviceID, admin)
		if err != nil {
			return nil, "", err
		}
		target = t
		logs, err := store.LocalLogs(ctx, serviceID)
		*items = logs
		return payload{}, serviceID, err
	})
	return target, "", res, err
}

func (a *auth) syncUpstreamAccount(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) {
	var in struct {
		AccountID string `json:"accountId"`
		ID        string `json:"id"`
	}
	if !decode(w, r, &in, 4<<10) {
		return
	}
	if in.AccountID == "" {
		in.AccountID = in.ID
	}
	if !catalog.ValidID(in.AccountID) {
		reject(w, 422, "invalid_catalog")
		return
	}
	_, res, err := a.authorizeAdminAccount(r.Context(), run, token, false, "catalog.manage", "admin.upstream.sync", in.AccountID, true)
	if err != nil || res.Status != 200 {
		respondProblem(w, res, err)
		return
	}
	err = catalogFetcher(run, a.pluginHost(run), a.registry(run)).Fetch(r.Context(), in.AccountID, true, false)
	if err != nil {
		var p access.Problem
		if errors.As(err, &p) {
			reject(w, p.Status, p.Code)
		} else {
			reject(w, 502, "catalog_failed")
		}
		return
	}
	var lastAt, nextAt any
	var status, errText string
	_ = run.DB.QueryRowContext(r.Context(), `SELECT last_sync_at,next_sync_at,last_sync_status,last_sync_error FROM upstream_accounts WHERE id=$1`, in.AccountID).Scan(&lastAt, &nextAt, &status, &errText)
	respond(w, 200, payload{"ok": true, "sync": payload{"lastSyncAt": lastAt, "nextSyncAt": nextAt, "status": status, "error": errText}})
}
