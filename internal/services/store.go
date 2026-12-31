package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/orders"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
	"ds-panel/internal/upstream/mofang"
	"ds-panel/internal/upstream/rest"
	"github.com/lib/pq"
)

type Store struct {
	Tx          *sql.Tx
	Currency    string
	Environment string
	User        string
}

func cleanText(s string, max int) bool {
	s = strings.TrimSpace(s)
	return s != "" && utf8.RuneCountInString(s) <= max && strings.IndexFunc(s, unicode.IsControl) == -1
}

func (s Store) List(ctx context.Context, q url.Values, admin bool) ([]Service, error) {
	for k, vs := range q {
		if len(vs) != 1 || len(vs[0]) > 64 || strings.ContainsRune(vs[0], 0) {
			return nil, ErrInvalid
		}
		switch k {
		case "id", "status", "offset":
		case "user", "account":
			if !admin {
				return nil, ErrInvalid
			}
		default:
			return nil, ErrInvalid
		}
	}
	offset, err := strconv.Atoi("0" + q.Get("offset"))
	id, user, account, status := q.Get("id"), q.Get("user"), q.Get("account"), q.Get("status")
	if err != nil || offset < 0 || offset > 1000000 ||
		(id != "" && !catalog.ValidID(id)) ||
		(user != "" && !catalog.ValidID(user)) ||
		(account != "" && !catalog.ValidID(account)) ||
		(status != "" && !upstream.ValidServiceStatus(status)) {
		return nil, ErrInvalid
	}
	if !admin {
		user = s.User
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT s.id,s.service_no,s.user_id,s.origin_item_id,s.product_id,
 s.account_id,a.name,a.plugin_id,coalesce(s.remote_id,''),s.name,s.cycle,s.options,s.status,s.last_trusted_status,
 s.raw_remote_status,s.suspend_reason,s.expires_at,s.remote_revision,s.observed_at,s.last_change_at,s.last_sync_at,
 coalesce(s.termination_intent_id::text,''),s.termination_reason,s.termination_requested_at,s.version,s.created_at,
 op.id,op.action,op.state,op.error_code,op.safe_message,op.attempts,
 s.ip,s.ips,s.remote_detail,s.power_status,s.power_task,s.power_des,s.power_updated_at,s.last_sync_error,s.last_sync_result
 FROM services s
 JOIN upstream_accounts a ON a.id=s.account_id
 LEFT JOIN LATERAL (
   SELECT id,action,state,error_code,safe_message,attempts FROM service_operations
   WHERE service_id=s.id AND state IN ('queued','running','pending','checking','uncertain','manual')
   ORDER BY created_at DESC LIMIT 1
 ) op ON true
 WHERE ($1='' OR s.id=nullif($1,'')::uuid)
   AND ($2='' OR s.user_id=nullif($2,'')::uuid)
   AND ($3='' OR s.account_id=nullif($3,'')::uuid)
   AND ($4='' OR s.status=$4)
 ORDER BY s.created_at DESC,s.id LIMIT 30 OFFSET $5`, id, user, account, status, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Service{}
	for rows.Next() {
		var sv Service
		var optRaw []byte
		var expiresAt, observedAt, lastChangeAt, lastSyncAt, termReqAt sql.NullTime
		var opID, opAction, opState, opErr, opMsg sql.NullString
		var opAttempts sql.NullInt64
		var ips pq.StringArray
		var detailRaw []byte
		var powerStatus, powerTask, powerDes string
		var powerUpdatedAt sql.NullTime
		if err = rows.Scan(
			&sv.ID, &sv.ServiceNo, &sv.UserID, &sv.OriginOrderID, &sv.ProductID,
			&sv.AccountID, &sv.AccountName, &sv.PluginID, &sv.RemoteID, &sv.Name, &sv.Cycle, &optRaw,
			&sv.Status, &sv.LastTrustedStatus, &sv.RawRemoteStatus, &sv.SuspendReason,
			&expiresAt, &sv.RemoteRevision, &observedAt, &lastChangeAt, &lastSyncAt,
			&sv.TerminationIntentID, &sv.TerminationReason, &termReqAt, &sv.Version, &sv.CreatedAt,
			&opID, &opAction, &opState, &opErr, &opMsg, &opAttempts,
			&sv.IP, &ips, &detailRaw, &powerStatus, &powerTask, &powerDes, &powerUpdatedAt, &sv.LastSyncError, &sv.LastSyncResult,
		); err != nil {
			return nil, err
		}
		sv.CreatedAt = sv.CreatedAt.UTC()
		sv.Options = map[string]string{}
		_ = json.Unmarshal(optRaw, &sv.Options)
		if expiresAt.Valid {
			t := expiresAt.Time.UTC()
			sv.ExpiresAt = &t
		}
		if observedAt.Valid {
			t := observedAt.Time.UTC()
			sv.ObservedAt = &t
		}
		if lastChangeAt.Valid {
			t := lastChangeAt.Time.UTC()
			sv.LastChangeAt = &t
		}
		if lastSyncAt.Valid {
			t := lastSyncAt.Time.UTC()
			sv.LastSyncAt = &t
		}
		if termReqAt.Valid {
			t := termReqAt.Time.UTC()
			sv.TerminationRequestedAt = &t
		}
		sv.IPs = append([]string{}, ips...)
		applyCachedDetail(&sv, detailRaw)
		pw := upstream.PowerInfo{Status: powerStatus, Task: powerTask, Des: powerDes}
		_ = powerUpdatedAt
		if powerStatus != "" || powerTask != "" {
			pw = pw.WithLabel()
		}
		sv.Power = pw
		if sv.IP != "" && len(sv.IPs) == 0 {
			sv.IPs = []string{sv.IP}
		}
		if opID.Valid {
			sv.ActiveOperation = &OperationSummary{
				ID: opID.String, Action: opAction.String, State: opState.String,
				ErrorCode: opErr.String, SafeMessage: opMsg.String, Attempts: int(opAttempts.Int64),
			}
		}
		if !admin {
			sv.UserID = ""
			sv.AccountID = ""
			sv.AccountName = ""
			sv.PluginID = ""
		}
		out = append(out, sv)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if id != "" && len(out) == 0 {
		return nil, ErrMissing
	}
	if id != "" && len(out) == 1 {
		ops, err := s.serviceOperations(ctx, out[0].ID, admin)
		if err != nil {
			return nil, err
		}
		out[0].Operations = ops
	}
	return out, nil
}

func (s Store) serviceOperations(ctx context.Context, serviceID string, admin bool) ([]Operation, error) {
	rows, err := s.Tx.QueryContext(ctx, `SELECT op.id,op.service_id,s.service_no,s.name,s.status,
 op.account_id,a.name,a.plugin_id,coalesce(op.order_item_id::text,''),coalesce(o.order_no,''),
 coalesce(o.pay_state,''),coalesce(o.delivery_state,''),op.action,op.request_key,op.adapter_version,
 coalesce(s.remote_id,''),op.remote_task_id,op.state,op.expected_version,op.reason_code,
 coalesce(op.intent_id::text,''),op.result_outcome,op.error_code,op.safe_message,
 op.attempts,op.lookup_attempts,op.first_sent_at,op.next_check_at,op.completed_at,op.created_at
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 LEFT JOIN orders o ON o.id=op.order_item_id
 WHERE op.service_id=$1 ORDER BY op.created_at DESC,op.id LIMIT 20`, serviceID)
	if err != nil {
		return nil, err
	}
	ops, err := scanOperations(rows, !admin)
	if err != nil {
		return nil, err
	}
	for i := range ops {
		if ops[i].Events, err = s.operationEvents(ctx, ops[i].ID, !admin); err != nil {
			return nil, err
		}
		if admin {
			if ops[i].Interventions, err = s.operationInterventions(ctx, ops[i].ID); err != nil {
				return nil, err
			}
		}
	}
	return ops, nil
}

func (s Store) ListOperations(ctx context.Context, q url.Values) ([]Operation, error) {
	for k, vs := range q {
		if len(vs) != 1 || len(vs[0]) > 64 || strings.ContainsRune(vs[0], 0) {
			return nil, ErrInvalid
		}
		switch k {
		case "id", "service", "state", "manual", "offset":
		default:
			return nil, ErrInvalid
		}
	}
	offset, err := strconv.Atoi("0" + q.Get("offset"))
	id, serviceID, state, manual := q.Get("id"), q.Get("service"), q.Get("state"), q.Get("manual")
	validStates := []string{"", "queued", "running", "pending", "checking", "uncertain", "succeeded", "rejected", "manual", "refunded"}
	if err != nil || offset < 0 || offset > 1000000 ||
		(id != "" && !catalog.ValidID(id)) ||
		(serviceID != "" && !catalog.ValidID(serviceID)) ||
		!slices.Contains(validStates, state) ||
		(manual != "" && manual != "true" && manual != "false") {
		return nil, ErrInvalid
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT op.id,op.service_id,s.service_no,s.name,s.status,
 op.account_id,a.name,a.plugin_id,coalesce(op.order_item_id::text,''),coalesce(o.order_no,''),
 coalesce(o.pay_state,''),coalesce(o.delivery_state,''),op.action,op.request_key,op.adapter_version,
 coalesce(s.remote_id,''),op.remote_task_id,op.state,op.expected_version,op.reason_code,
 coalesce(op.intent_id::text,''),op.result_outcome,op.error_code,op.safe_message,
 op.attempts,op.lookup_attempts,op.first_sent_at,op.next_check_at,op.completed_at,op.created_at
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 LEFT JOIN orders o ON o.id=op.order_item_id
 WHERE ($1='' OR op.id=nullif($1,'')::uuid)
   AND ($2='' OR op.service_id=nullif($2,'')::uuid)
   AND ($3='' OR op.state=$3)
   AND ($4<>'true' OR op.state IN ('manual','uncertain','checking','rejected'))
 ORDER BY (op.state='manual') DESC,(op.state IN ('uncertain','checking','rejected')) DESC,op.created_at DESC,op.id
 LIMIT 50 OFFSET $5`, id, serviceID, state, manual, offset)
	if err != nil {
		return nil, err
	}
	ops, err := scanOperations(rows, false)
	if err != nil {
		return nil, err
	}
	if id != "" && len(ops) == 0 {
		return nil, ErrMissing
	}
	for i := range ops {
		if ops[i].Events, err = s.operationEvents(ctx, ops[i].ID, false); err != nil {
			return nil, err
		}
		if ops[i].Interventions, err = s.operationInterventions(ctx, ops[i].ID); err != nil {
			return nil, err
		}
	}
	return ops, nil
}

func scanOperations(rows *sql.Rows, redact bool) ([]Operation, error) {
	defer rows.Close()
	out := []Operation{}
	for rows.Next() {
		var op Operation
		var firstSent, completed sql.NullTime
		if err := rows.Scan(
			&op.ID, &op.ServiceID, &op.ServiceNo, &op.ServiceName, &op.ServiceStatus,
			&op.AccountID, &op.AccountName, &op.PluginID, &op.OrderID, &op.OrderNo,
			&op.OrderPayState, &op.OrderDelivery, &op.Action, &op.RequestKey, &op.AdapterVersion,
			&op.RemoteID, &op.RemoteTaskID, &op.State, &op.ExpectedVersion, &op.ReasonCode,
			&op.IntentID, &op.ResultOutcome, &op.ErrorCode, &op.SafeMessage,
			&op.Attempts, &op.LookupAttempts, &firstSent, &op.NextCheckAt, &completed, &op.CreatedAt,
		); err != nil {
			return nil, err
		}
		op.NextCheckAt = op.NextCheckAt.UTC()
		op.CreatedAt = op.CreatedAt.UTC()
		if firstSent.Valid {
			t := firstSent.Time.UTC()
			op.FirstSentAt = &t
		}
		if completed.Valid {
			t := completed.Time.UTC()
			op.CompletedAt = &t
		}
		if redact {
			op.AccountID = ""
			op.AccountName = ""
			op.PluginID = ""
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s Store) operationEvents(ctx context.Context, opID string, redact bool) ([]OperationEvent, error) {
	rows, err := s.Tx.QueryContext(ctx, `SELECT id,kind,outcome,error_code,message,coalesce(actor::text,''),evidence,occurred_at
 FROM service_operation_events WHERE operation_id=$1 ORDER BY occurred_at ASC,id LIMIT 50`, opID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OperationEvent{}
	for rows.Next() {
		var e OperationEvent
		var raw []byte
		if err = rows.Scan(&e.ID, &e.Kind, &e.Outcome, &e.ErrorCode, &e.Message, &e.Actor, &raw, &e.OccurredAt); err != nil {
			return nil, err
		}
		e.OccurredAt = e.OccurredAt.UTC()
		if !redact && len(raw) > 0 && string(raw) != "{}" {
			_ = json.Unmarshal(raw, &e.Evidence)
		}
		if redact {
			e.Actor = ""
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s Store) operationInterventions(ctx context.Context, opID string) ([]Intervention, error) {
	rows, err := s.Tx.QueryContext(ctx, `SELECT id,actor,action,reason,evidence,coalesce(remote_id,''),request_id,created_at
 FROM manual_interventions WHERE operation_id=$1 ORDER BY created_at DESC,id LIMIT 20`, opID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intervention{}
	for rows.Next() {
		var iv Intervention
		if err = rows.Scan(&iv.ID, &iv.Actor, &iv.Action, &iv.Reason, &iv.Evidence, &iv.RemoteID, &iv.RequestID, &iv.CreatedAt); err != nil {
			return nil, err
		}
		iv.CreatedAt = iv.CreatedAt.UTC()
		out = append(out, iv)
	}
	return out, rows.Err()
}

func (s Store) ListUpstreams(ctx context.Context) ([]UpstreamSummary, error) {
	rows, err := s.Tx.QueryContext(ctx, `SELECT a.id,a.name,a.plugin_id,a.status,a.sync_minutes,a.version,
 (SELECT count(*) FROM services sv WHERE sv.account_id=a.id),
 a.endpoint_id,a.secret_ref IS NOT NULL,a.secret_rotated_at,a.config,
 coalesce(e.name,''),coalesce(e.base_url,''),coalesce(e.allow_local,false),
 c.last_error_code,c.last_error_stage,c.last_error_status,c.last_error_at,a.last_sync_at,a.next_sync_at,a.last_sync_status,a.last_sync_error,c.last_sync
 FROM upstream_accounts a
 LEFT JOIN authorized_endpoints e ON e.id=a.endpoint_id
 LEFT JOIN upstream_catalogs c ON c.account_id=a.id
 ORDER BY a.name,a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UpstreamSummary{}
	for rows.Next() {
		var u UpstreamSummary
		var epID sql.NullString
		var hasSecret, epLocal bool
		var rotAt sql.NullTime
		var cfgRaw []byte
		var epName, epURL string
		var errCode, errStage sql.NullString
		var errStatus sql.NullInt64
		var errAt, lastSync, nextSync, stockSync sql.NullTime
		if err = rows.Scan(&u.ID, &u.Name, &u.PluginID, &u.Status, &u.SyncMinutes, &u.Version, &u.ServiceCount,
			&epID, &hasSecret, &rotAt, &cfgRaw, &epName, &epURL, &epLocal,
			&errCode, &errStage, &errStatus, &errAt,
			&lastSync, &nextSync, &u.LastSyncStatus, &u.LastSyncError, &stockSync); err != nil {
			return nil, err
		}
		if errCode.Valid && errCode.String != "" {
			issue := &upstream.CatalogIssue{Code: errCode.String, Stage: errStage.String, Status: int(errStatus.Int64), Message: upstream.CatalogFailureMessage(errCode.String)}
			if errAt.Valid {
				t := errAt.Time.UTC()
				issue.At = &t
			}
			u.LastCatalogError = issue
		}
		setNullTime(&u.LastSyncAt, lastSync)
		setNullTime(&u.NextSyncAt, nextSync)
		setNullTime(&u.StockSyncedAt, stockSync)
		if mofang.Builtin(u.PluginID) {
			summary := &mofang.Summary{EndpointID: epID.String, EndpointName: epName, SecretConfigured: hasSecret}
			if err := json.Unmarshal(cfgRaw, &summary.Config); err != nil {
				return nil, err
			}
			u.Mofang = summary
			caps := mofang.Capabilities(u.PluginID)
			u.Capabilities = &caps
		}
		if u.PluginID == rest.PluginID {
			cfg := rest.ParseStoredConfig(cfgRaw)
			summary := &rest.ConfigSummary{
				EndpointID:       epID.String,
				EndpointName:     epName,
				EndpointBaseURL:  epURL,
				EndpointLocal:    epLocal,
				SecretConfigured: hasSecret,
				Config:           cfg,
			}
			if rotAt.Valid {
				t := rotAt.Time.UTC()
				summary.SecretRotatedAt = &t
			}
			u.Rest = summary
			caps := upstream.CapabilitySet{
				Catalog:        true,
				AdapterVersion: "generic-rest/v1",
				Cycles:         cfg.SupportedCycles(),
				Provision:      true,
				Renew:          true,
				Suspend:        true,
				Resume:         cfg.SupportsResume,
				Terminate:      true,
				SyncStatus:     true,
				Idempotent:     true,
				AsyncQuery:     cfg.SupportsLookup,
			}
			u.Capabilities = &caps
		}
		out = append(out, u)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].PluginID == "mock" && s.Environment == "demo" {
			st, err := mock.ReadState(ctx, s.Tx, out[i].ID)
			if err == nil {
				out[i].Mock = &st
				caps := upstream.CapabilitySet{
					Catalog:        true,
					AdapterVersion: "mock/v1",
					Cycles:         []string{"month", "quarter", "year"},
					Provision:      true,
					Renew:          true,
					Suspend:        true,
					Resume:         st.SupportsResume,
					Terminate:      true,
					SyncStatus:     true,
					Power:          true,
					Reinstall:      true,
					ResetPassword:  true,
					VNC:            true,
					Monitor:        true,
					OSList:         true,
					HostDetail:     true,
					PowerStatus:    true,
					Idempotent:     true,
					AsyncQuery:     st.SupportsLookup,
				}
				out[i].Capabilities = &caps
			}
		}
	}
	return out, nil
}

func (s Store) ConfigureMock(ctx context.Context, in MockControlInput) (mock.State, error) {
	if s.Environment != "demo" {
		return mock.State{}, ErrMockForbidden
	}
	var demo bool
	if err := s.Tx.QueryRowContext(ctx, "SELECT environment='demo' FROM installation WHERE singleton").Scan(&demo); err != nil {
		return mock.State{}, err
	}
	if !demo {
		return mock.State{}, ErrMockForbidden
	}
	if !catalog.ValidID(in.AccountID) {
		return mock.State{}, ErrInvalid
	}
	if in.AdvanceSeconds < 0 || in.AdvanceSeconds > 365*86400 {
		return mock.State{}, ErrInvalid
	}
	var pluginID string
	err := s.Tx.QueryRowContext(ctx, "SELECT plugin_id FROM upstream_accounts WHERE id=$1 FOR UPDATE", in.AccountID).Scan(&pluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return mock.State{}, ErrMissing
	}
	if err != nil {
		return mock.State{}, err
	}
	if pluginID != "mock" {
		return mock.State{}, ErrConflict
	}
	if err = mock.EnsureAccount(ctx, s.Tx, in.AccountID, nil); err != nil {
		return mock.State{}, err
	}
	cur, err := mock.ReadState(ctx, s.Tx, in.AccountID)
	if err != nil {
		return mock.State{}, err
	}
	cfg := cur.Config
	if in.Mode != "" {
		if !mock.ValidMode(in.Mode) {
			return mock.State{}, ErrInvalid
		}
		cfg.Mode = in.Mode
	}
	if in.DelaySeconds != nil {
		if *in.DelaySeconds < 0 || *in.DelaySeconds > 3600 {
			return mock.State{}, ErrInvalid
		}
		cfg.DelaySeconds = *in.DelaySeconds
	}
	if in.SupportsResume != nil {
		cfg.SupportsResume = *in.SupportsResume
	}
	if in.SupportsLookup != nil {
		cfg.SupportsLookup = *in.SupportsLookup
	}
	if in.UnknownStatus != nil {
		cfg.UnknownStatus = *in.UnknownStatus
	}
	if err = mock.EnsureAccount(ctx, s.Tx, in.AccountID, &cfg); err != nil {
		return mock.State{}, err
	}
	if in.AdvanceSeconds > 0 {
		if _, err = mock.AdvanceClock(ctx, s.Tx, in.AccountID, in.AdvanceSeconds); err != nil {
			return mock.State{}, err
		}
	}
	return mock.ReadState(ctx, s.Tx, in.AccountID)
}

func (s Store) CreateRenewOrder(ctx context.Context, in RenewInput, key string) (orders.Order, error) {
	if !validKey.MatchString(key) {
		return orders.Order{}, ErrKeyRequired
	}
	if !catalog.ValidID(in.ServiceID) || in.Version < 1 || (in.Cycle != "" && !upstream.ValidCycle(in.Cycle)) {
		return orders.Order{}, ErrInvalid
	}
	digest := sha256.Sum256([]byte("renew/v1/" + in.ServiceID + "/" + strconv.FormatInt(in.Version, 10) + "/" + in.Cycle))
	var existing []byte
	var existingID string
	err := s.Tx.QueryRowContext(ctx, `SELECT request_digest,result_ref FROM idempotency_keys WHERE principal=$1 AND action='service.renew' AND key=$2`,
		s.User, key).Scan(&existing, &existingID)
	if err == nil {
		if !bytes.Equal(existing, digest[:]) {
			return orders.Order{}, access.Problem{Status: 409, Code: "idempotency_conflict"}
		}
		return s.loadOrder(ctx, existingID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return orders.Order{}, err
	}

	var svc struct {
		id, serviceNo, productID, mappingID, accountID, name, cycle, status string
		remoteID                                                            sql.NullString
		expiresAt                                                           sql.NullTime
		version                                                             int64
		optRaw                                                              []byte
		accountEnabled                                                      bool
		pluginID                                                            string
		mappingRev                                                          int
		sku                                                                 string
		originSnap                                                          []byte
		activeTerminate                                                     bool
	}
	err = s.Tx.QueryRowContext(ctx, `SELECT s.id,s.service_no,s.product_id,s.mapping_id,s.account_id,s.name,s.cycle,s.status,
 s.remote_id,s.expires_at,s.version,s.options,a.status='enabled',a.plugin_id,m.revision,p.sku,oi.snapshot,
 EXISTS(SELECT FROM service_operations WHERE service_id=s.id AND action='terminate' AND state IN ('queued','running','pending','checking','uncertain','manual'))
 FROM services s
 JOIN upstream_accounts a ON a.id=s.account_id
 JOIN product_mappings m ON m.id=s.mapping_id
 JOIN products p ON p.id=s.product_id
 JOIN order_items oi ON oi.order_id=s.origin_item_id
 WHERE s.id=$1 AND s.user_id=$2 FOR UPDATE OF s`, in.ServiceID, s.User).Scan(
		&svc.id, &svc.serviceNo, &svc.productID, &svc.mappingID, &svc.accountID, &svc.name, &svc.cycle, &svc.status,
		&svc.remoteID, &svc.expiresAt, &svc.version, &svc.optRaw, &svc.accountEnabled, &svc.pluginID,
		&svc.mappingRev, &svc.sku, &svc.originSnap, &svc.activeTerminate,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return orders.Order{}, ErrMissing
	}
	if err != nil {
		return orders.Order{}, err
	}
	if svc.version != in.Version {
		return orders.Order{}, ErrConflict
	}
	if svc.status == upstream.StatusTerminating || svc.status == upstream.StatusTerminated || svc.activeTerminate {
		return orders.Order{}, ErrTerminating
	}
	if !svc.remoteID.Valid || !svc.expiresAt.Valid || svc.status == upstream.StatusProvisioning {
		return orders.Order{}, ErrConflict
	}
	if !svc.accountEnabled || svc.pluginID == "placeholder" {
		return orders.Order{}, ErrUpstreamDisabled
	}
	cycle := in.Cycle
	if cycle == "" {
		cycle = svc.cycle
	}

	var renewMinor int64
	var priceRev int
	var validFrom time.Time
	err = s.Tx.QueryRowContext(ctx, `SELECT renew_minor,revision,valid_from FROM product_prices
 WHERE product_id=$1 AND currency=$2 AND cycle=$3 AND valid_from<=statement_timestamp()
 ORDER BY revision DESC LIMIT 1`, svc.productID, s.Currency, cycle).Scan(&renewMinor, &priceRev, &validFrom)
	if errors.Is(err, sql.ErrNoRows) {
		// Fall back to the frozen renewal price from the origin order item if matching cycle.
		var orig catalog.Snapshot
		if json.Unmarshal(svc.originSnap, &orig) != nil || orig.Cycle != cycle || orig.Currency != s.Currency {
			return orders.Order{}, catalog.Unavailable
		}
		renewMinor, priceRev, validFrom = orig.Renew, orig.Revision, orig.ValidFrom
	} else if err != nil {
		return orders.Order{}, err
	}

	var now time.Time
	if err = s.Tx.QueryRowContext(ctx, "SELECT statement_timestamp()").Scan(&now); err != nil {
		return orders.Order{}, err
	}
	prevExp := svc.expiresAt.Time.UTC()
	base := prevExp
	if now.UTC().After(base) {
		base = now.UTC()
	}
	targetEnd := upstream.AddCycle(base, cycle, 1)

	opts := map[string]string{}
	_ = json.Unmarshal(svc.optRaw, &opts)
	snap := catalog.Snapshot{
		Price: catalog.Price{
			Cycle:     cycle,
			Currency:  s.Currency,
			Amount:    renewMinor,
			Renew:     renewMinor,
			Revision:  priceRev,
			ValidFrom: validFrom.UTC(),
		},
		ProductID:         svc.productID,
		Name:              svc.name + " · 续费",
		SKU:               svc.sku,
		Options:           opts,
		Version:           svc.version,
		MappingRevision:   svc.mappingRev,
		ExpiresAt:         now.UTC().Add(30 * time.Minute),
		ServiceID:         svc.id,
		ServiceNo:         svc.serviceNo,
		PreviousExpiresAt: &prevExp,
		TargetPeriodEnd:   &targetEnd,
	}
	rawSnap, err := json.Marshal(snap)
	if err != nil {
		return orders.Order{}, err
	}

	var orderID string
	err = s.Tx.QueryRowContext(ctx, `INSERT INTO orders(user_id,kind,amount_minor,currency,delivery_state)
 VALUES($1,'renew',$2,$3,'waiting') RETURNING id`, s.User, renewMinor, s.Currency).Scan(&orderID)
	if err != nil {
		return orders.Order{}, err
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO order_items(order_id,product_id,target_service_id,snapshot,mapping_id)
 VALUES($1,$2,$3,$4::jsonb,$5)`, orderID, svc.productID, svc.id, string(rawSnap), svc.mappingID); err != nil {
		return orders.Order{}, err
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO idempotency_keys(principal,action,key,request_digest,result_ref)
 VALUES($1,'service.renew',$2,$3,$4)`, s.User, key, digest[:], orderID); err != nil {
		return orders.Order{}, err
	}
	return s.loadOrder(ctx, orderID)
}

func (s Store) loadOrder(ctx context.Context, id string) (orders.Order, error) {
	list, err := (orders.Store{Store: catalog.Store{Tx: s.Tx, Currency: s.Currency}, User: s.User}).List(ctx, url.Values{"id": {id}}, false, false)
	if err != nil {
		return orders.Order{}, err
	}
	if len(list) == 0 {
		return orders.Order{}, ErrMissing
	}
	return list[0], nil
}

func (s Store) RequestSuspend(ctx context.Context, in SuspendInput, key string, admin bool) (OperationSummary, error) {
	if !validKey.MatchString(key) {
		return OperationSummary{}, ErrKeyRequired
	}
	if !catalog.ValidID(in.ServiceID) || in.Version < 1 {
		return OperationSummary{}, ErrInvalid
	}
	reason := in.Reason
	if !admin {
		if reason == "" {
			reason = "user_request"
		}
		if reason != "user_request" {
			return OperationSummary{}, ErrInvalid
		}
	} else {
		switch reason {
		case "overdue", "risk_control", "admin_hold", "user_request":
		default:
			return OperationSummary{}, ErrInvalid
		}
	}
	reqKey := "suspend:" + in.ServiceID + ":" + key
	if existing, found, err := s.existingOpSummary(ctx, reqKey, in.ServiceID, admin); err != nil || found {
		return existing, err
	}
	var svc struct {
		accountID, pluginID, status string
		remoteID                    sql.NullString
		version                     int64
		enabled                     bool
	}
	err := s.Tx.QueryRowContext(ctx, `SELECT s.account_id,a.plugin_id,s.status,s.remote_id,s.version,a.status='enabled'
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.id=$1 AND ($2 OR s.user_id=$3) FOR UPDATE OF s`, in.ServiceID, admin, s.User).Scan(
		&svc.accountID, &svc.pluginID, &svc.status, &svc.remoteID, &svc.version, &svc.enabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, ErrMissing
	}
	if err != nil {
		return OperationSummary{}, err
	}
	if mofang.Builtin(svc.pluginID) {
		return OperationSummary{}, ErrOperationUnsupported
	}
	if svc.version != in.Version || svc.status != upstream.StatusActive || !svc.remoteID.Valid {
		return OperationSummary{}, ErrConflict
	}
	if !svc.enabled || svc.pluginID == "placeholder" {
		return OperationSummary{}, ErrUpstreamDisabled
	}
	payload, err := json.Marshal(map[string]any{"remoteId": svc.remoteID.String, "reasonCode": reason})
	if err != nil {
		return OperationSummary{}, err
	}
	return s.insertOperation(ctx, in.ServiceID, svc.accountID, "suspend", reqKey, svc.pluginID+"/v1", svc.version, string(payload), reason, "", "已创建暂停操作并入队")
}

func (s Store) RequestResume(ctx context.Context, in ResumeInput, key string, admin bool) (OperationSummary, error) {
	if !validKey.MatchString(key) {
		return OperationSummary{}, ErrKeyRequired
	}
	if !catalog.ValidID(in.ServiceID) || in.Version < 1 {
		return OperationSummary{}, ErrInvalid
	}
	reqKey := "resume:" + in.ServiceID + ":" + key
	if existing, found, err := s.existingOpSummary(ctx, reqKey, in.ServiceID, admin); err != nil || found {
		return existing, err
	}
	var svc struct {
		accountID, pluginID, status, suspendReason string
		remoteID                                   sql.NullString
		expiresAt                                  sql.NullTime
		version                                    int64
		enabled                                    bool
		now                                        time.Time
	}
	err := s.Tx.QueryRowContext(ctx, `SELECT s.account_id,a.plugin_id,s.status,s.suspend_reason,s.remote_id,s.expires_at,
 s.version,a.status='enabled',clock_timestamp()
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.id=$1 AND ($2 OR s.user_id=$3) FOR UPDATE OF s`, in.ServiceID, admin, s.User).Scan(
		&svc.accountID, &svc.pluginID, &svc.status, &svc.suspendReason, &svc.remoteID, &svc.expiresAt,
		&svc.version, &svc.enabled, &svc.now,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, ErrMissing
	}
	if err != nil {
		return OperationSummary{}, err
	}
	if mofang.Builtin(svc.pluginID) {
		return OperationSummary{}, ErrOperationUnsupported
	}
	if svc.version != in.Version || svc.status != upstream.StatusSuspended || !svc.remoteID.Valid {
		return OperationSummary{}, ErrConflict
	}
	if !svc.enabled || svc.pluginID == "placeholder" {
		return OperationSummary{}, ErrUpstreamDisabled
	}

	reason := in.Reason
	if !admin {
		switch svc.suspendReason {
		case "risk_control", "admin_hold":
			return OperationSummary{}, ErrRiskSuspendLocked
		case "overdue":
			if !svc.expiresAt.Valid || !svc.expiresAt.Time.After(svc.now) {
				return OperationSummary{}, ErrOverdueUnpaid
			}
			reason = "payment_received"
		default:
			reason = "user_request"
		}
	} else {
		switch svc.suspendReason {
		case "risk_control":
			if reason != "risk_cleared" {
				return OperationSummary{}, ErrRiskSuspendLocked
			}
		case "admin_hold":
			if reason != "admin_release" {
				return OperationSummary{}, ErrReasonMismatch
			}
		case "overdue":
			if reason != "payment_received" && reason != "admin_release" {
				return OperationSummary{}, ErrReasonMismatch
			}
		default:
			if reason == "" {
				reason = "admin_release"
			}
			if reason != "user_request" && reason != "admin_release" && reason != "payment_received" {
				return OperationSummary{}, ErrInvalid
			}
		}
	}

	// Check capability before accepting resume; never auto-provision a replacement.
	if svc.pluginID == "mock" {
		if s.Environment != "demo" {
			return OperationSummary{}, ErrMockForbidden
		}
		st, err := mock.ReadState(ctx, s.Tx, svc.accountID)
		if err == nil && !st.SupportsResume {
			return OperationSummary{}, ErrResumeNotSupported
		}
	} else if svc.pluginID == rest.PluginID {
		var cfgRaw []byte
		if err := s.Tx.QueryRowContext(ctx, "SELECT config FROM upstream_accounts WHERE id=$1", svc.accountID).Scan(&cfgRaw); err == nil {
			if !rest.ParseStoredConfig(cfgRaw).SupportsResume {
				return OperationSummary{}, ErrResumeNotSupported
			}
		}
	}

	payload, err := json.Marshal(map[string]any{"remoteId": svc.remoteID.String, "reasonCode": reason})
	if err != nil {
		return OperationSummary{}, err
	}
	return s.insertOperation(ctx, in.ServiceID, svc.accountID, "resume", reqKey, svc.pluginID+"/v1", svc.version, string(payload), reason, "", "已创建恢复操作并入队")
}

// RequestTerminateUser records an audited, reauthenticated termination intent
// by the instance owner and immediately blocks renewals while operations executes.
func (s Store) RequestTerminateUser(ctx context.Context, in TerminateInput) (string, error) {
	if !catalog.ValidID(in.ServiceID) || in.Version < 1 {
		return "", ErrInvalid
	}
	switch in.Reason {
	case "customer_request", "no_longer_needed", "other":
	default:
		return "", ErrInvalid
	}
	var serviceNo, status, plugin string
	var version int64
	err := s.Tx.QueryRowContext(ctx, `SELECT s.service_no,s.status,s.version,a.plugin_id FROM services s JOIN upstream_accounts a ON a.id=s.account_id WHERE s.id=$1 AND s.user_id=$2 FOR UPDATE OF s`,
		in.ServiceID, s.User).Scan(&serviceNo, &status, &version, &plugin)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrMissing
	}
	if err != nil {
		return "", err
	}
	if mofang.Builtin(plugin) {
		return "", ErrOperationUnsupported
	}
	if version != in.Version {
		return "", ErrConflict
	}
	if status == upstream.StatusTerminating || status == upstream.StatusTerminated || status == upstream.StatusProvisioning {
		return "", ErrConflict
	}
	if strings.TrimSpace(in.ConfirmNo) != serviceNo {
		return "", ErrConfirmMismatch
	}
	var intentID string
	err = s.Tx.QueryRowContext(ctx, `UPDATE services SET status='terminating',last_trusted_status='terminating',
 termination_intent_id=gen_random_uuid(),termination_reason=$2,termination_requested_at=clock_timestamp(),
 termination_requested_by=$3,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND version=$4 RETURNING termination_intent_id::text`, in.ServiceID, in.Reason, s.User, version).Scan(&intentID)
	return intentID, err
}

// ExecuteTerminateAdmin dispatches an authorized upstream termination with
// double confirmation, reauthentication and an independent intent ID.
func (s Store) ExecuteTerminateAdmin(ctx context.Context, in TerminateInput, key string) (OperationSummary, error) {
	if !validKey.MatchString(key) {
		return OperationSummary{}, ErrKeyRequired
	}
	if !catalog.ValidID(in.ServiceID) || in.Version < 1 {
		return OperationSummary{}, ErrInvalid
	}
	switch in.Reason {
	case "customer_request", "overdue", "risk_control", "admin_terminate":
	default:
		return OperationSummary{}, ErrInvalid
	}
	reqKey := "terminate:" + in.ServiceID + ":" + key
	if existing, found, err := s.existingOpSummary(ctx, reqKey, in.ServiceID, true); err != nil || found {
		return existing, err
	}
	var svc struct {
		serviceNo, accountID, pluginID, status string
		remoteID, intentID                     sql.NullString
		version                                int64
		enabled                                bool
	}
	err := s.Tx.QueryRowContext(ctx, `SELECT s.service_no,s.account_id,a.plugin_id,s.status,s.remote_id,
 s.termination_intent_id::text,s.version,a.status='enabled'
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.id=$1 FOR UPDATE OF s`, in.ServiceID).Scan(
		&svc.serviceNo, &svc.accountID, &svc.pluginID, &svc.status, &svc.remoteID, &svc.intentID, &svc.version, &svc.enabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, ErrMissing
	}
	if err != nil {
		return OperationSummary{}, err
	}
	if svc.pluginID == mofang.Finance {
		return OperationSummary{}, ErrOperationUnsupported
	}
	if svc.version != in.Version || svc.status == upstream.StatusTerminated || !svc.remoteID.Valid {
		return OperationSummary{}, ErrConflict
	}
	if !svc.enabled || svc.pluginID == "placeholder" {
		return OperationSummary{}, ErrUpstreamDisabled
	}
	if strings.TrimSpace(in.ConfirmNo) != svc.serviceNo {
		return OperationSummary{}, ErrConfirmMismatch
	}
	var intentID string
	var nextVersion int64
	err = s.Tx.QueryRowContext(ctx, `UPDATE services SET status='terminating',last_trusted_status=CASE WHEN $4 THEN last_trusted_status ELSE 'terminating' END,
 termination_intent_id=coalesce(termination_intent_id,gen_random_uuid()),
 termination_reason=CASE WHEN termination_reason='' THEN $2 ELSE termination_reason END,
 termination_requested_at=coalesce(termination_requested_at,clock_timestamp()),
 version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND version=$3 RETURNING termination_intent_id::text,version`, in.ServiceID, in.Reason, svc.version, svc.pluginID == mofang.V10).Scan(&intentID, &nextVersion)
	if err != nil {
		return OperationSummary{}, err
	}
	payload, err := json.Marshal(map[string]any{
		"remoteId":   svc.remoteID.String,
		"intentId":   intentID,
		"reasonCode": in.Reason,
	})
	if err != nil {
		return OperationSummary{}, err
	}
	message := "已授权终止操作并入队"
	if svc.pluginID == mofang.V10 {
		message = "停用申请已入队，等待上游确认"
	}
	return s.insertOperation(ctx, in.ServiceID, svc.accountID, "terminate", reqKey, svc.pluginID+"/v1", nextVersion, string(payload), in.Reason, intentID, message)
}

// EnqueueSync coalesces manual refresh into the shared periodic sync queue.
func (s Store) EnqueueSync(ctx context.Context, serviceID string, admin bool) error {
	if !catalog.ValidID(serviceID) {
		return ErrInvalid
	}
	var accountID, status, pluginID string
	var remoteID sql.NullString
	var enabled bool
	err := s.Tx.QueryRowContext(ctx, `SELECT s.account_id,s.status,a.plugin_id,s.remote_id,a.status='enabled'
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.id=$1 AND ($2 OR s.user_id=$3) FOR SHARE OF s`, serviceID, admin, s.User).Scan(
		&accountID, &status, &pluginID, &remoteID, &enabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	if status == upstream.StatusTerminated || !remoteID.Valid {
		return ErrConflict
	}
	if !enabled || pluginID == "placeholder" {
		return ErrUpstreamDisabled
	}
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO service_sync_queue(service_id,account_id,run_at,requested_manual,updated_at)
 VALUES($1,$2,clock_timestamp(),true,clock_timestamp())
 ON CONFLICT(service_id) DO UPDATE SET run_at=LEAST(service_sync_queue.run_at,clock_timestamp()),
 requested_manual=true,updated_at=clock_timestamp()`, serviceID, accountID)
	return err
}

func (s Store) existingOpSummary(ctx context.Context, reqKey, serviceID string, admin bool) (OperationSummary, bool, error) {
	var out OperationSummary
	err := s.Tx.QueryRowContext(ctx, `SELECT op.id,op.action,op.state,op.error_code,op.safe_message,op.attempts
 FROM service_operations op JOIN services sv ON sv.id=op.service_id
 WHERE op.request_key=$1 AND op.service_id=$2 AND ($3 OR sv.user_id=$4)`, reqKey, serviceID, admin, s.User).Scan(
		&out.ID, &out.Action, &out.State, &out.ErrorCode, &out.SafeMessage, &out.Attempts,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, false, nil
	}
	return out, err == nil, err
}

func (s Store) insertOperation(ctx context.Context, serviceID, accountID, action, reqKey, adapterVer string, expectedVersion int64, payload, reason, intentID, msg string) (OperationSummary, error) {
	var out OperationSummary
	err := s.Tx.QueryRowContext(ctx, `INSERT INTO service_operations(
 service_id,account_id,action,request_key,adapter_version,state,expected_version,request_payload,reason_code,intent_id,actor)
 VALUES($1,$2,$3,$4,$5,'queued',$6,$7::jsonb,$8,nullif($9,'')::uuid,$10)
 RETURNING id,action,state,error_code,safe_message,attempts`,
		serviceID, accountID, action, reqKey, adapterVer, expectedVersion, payload, reason, intentID, s.User).Scan(
		&out.ID, &out.Action, &out.State, &out.ErrorCode, &out.SafeMessage, &out.Attempts,
	)
	if err != nil {
		var p *pq.Error
		if errors.As(err, &p) && p.Code == "23505" {
			return OperationSummary{}, ErrOperationBusy
		}
		return OperationSummary{}, err
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,message,actor)
 VALUES($1,$2,'created',$3,$4)`, out.ID, serviceID, msg, s.User); err != nil {
		return OperationSummary{}, err
	}
	return out, nil
}
