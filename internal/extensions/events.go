package extensions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	sdkv1 "ds-panel/sdk/v1"
)

// EventBackoffSteps matches PLAN.md 6.3: 10s, 1m, 5m, 30m, 2h.
var EventBackoffSteps = []time.Duration{
	10 * time.Second,
	1 * time.Minute,
	5 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
}

var (
	ErrHookUnavailable = access.Problem{Status: 503, Code: "hook_unavailable"}
	ErrHookRejected    = access.Problem{Status: 409, Code: "hook_rejected"}
)

type hookRegistration struct {
	pluginID string
	version  string
	handler  string
	priority int
}

func (h *Host) resolveHookSubscribers(ctx context.Context, hookName string) ([]hookRegistration, error) {
	rows, err := h.DB.QueryContext(ctx, `SELECT p.plugin_id,p.active_version,pv.manifest
 FROM plugins p JOIN plugin_versions pv ON pv.plugin_id=p.plugin_id AND pv.version=p.active_version
 WHERE p.state='enabled' AND (p.circuit_open_until IS NULL OR p.circuit_open_until<=clock_timestamp())`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	regs := []hookRegistration{}
	for rows.Next() {
		var id, ver string
		var raw []byte
		if err = rows.Scan(&id, &ver, &raw); err != nil {
			return nil, err
		}
		var m Manifest
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		for _, hk := range m.Hooks {
			if hk.Name == hookName {
				regs = append(regs, hookRegistration{pluginID: id, version: ver, handler: hk.Handler, priority: hk.Priority})
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(regs, func(a, b hookRegistration) int {
		if a.priority != b.priority {
			if a.priority < b.priority {
				return -1
			}
			return 1
		}
		return strings.Compare(a.pluginID, b.pluginID)
	})
	return regs, nil
}

// RunValidationHook executes blocking validation hooks (order.beforeCreate,
// payment.beforeStart, service.beforeTerminate) sorted by priority ASC + pluginId,
// enforcing 100ms per-plugin and 300ms total read-only budgets.
func (h *Host) RunValidationHook(ctx context.Context, hookName string, summary any) (sdkv1.ValidationResult, error) {
	if h == nil || h.DB == nil || h.Sandbox == nil {
		return sdkv1.ValidationResult{Allow: true}, nil
	}
	regs, err := h.resolveHookSubscribers(ctx, hookName)
	if err != nil || len(regs) == 0 {
		return sdkv1.ValidationResult{Allow: true}, nil
	}
	totalBudget := h.Sandbox.Limits.HookTotalBudget
	if totalBudget <= 0 {
		totalBudget = 300 * time.Millisecond
	}
	perBudget := h.Sandbox.Limits.HookTimeout
	if perBudget <= 0 {
		perBudget = 100 * time.Millisecond
	}
	deadline := time.Now().Add(totalBudget)
	hookCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	for _, reg := range regs {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return sdkv1.ValidationResult{Allow: false, ReasonCode: "hook_timeout"}, ErrHookUnavailable
		}
		budget := perBudget
		if remaining < budget {
			budget = remaining
		}
		tx, err := h.DB.BeginTx(hookCtx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return sdkv1.ValidationResult{Allow: false, ReasonCode: "hook_unavailable"}, ErrHookUnavailable
		}
		mod, err := h.loadModuleForCall(hookCtx, tx, reg.pluginID, reg.version)
		tx.Rollback()
		if err != nil {
			return sdkv1.ValidationResult{Allow: false, ReasonCode: "hook_unavailable"}, ErrHookUnavailable
		}
		res, err := h.invokeAndRecord(hookCtx, mod, reg.handler, summary, []string{"settings.read"}, true, budget)
		if err != nil {
			return sdkv1.ValidationResult{Allow: false, ReasonCode: "hook_unavailable"}, ErrHookUnavailable
		}
		var vr sdkv1.ValidationResult
		if json.Unmarshal(res.Raw, &vr) != nil {
			return sdkv1.ValidationResult{Allow: false, ReasonCode: "hook_invalid_response"}, ErrHookUnavailable
		}
		if !vr.Allow {
			if vr.ReasonCode == "" {
				vr.ReasonCode = "hook_rejected"
			}
			return vr, ErrHookRejected
		}
	}
	return sdkv1.ValidationResult{Allow: true}, nil
}

var allowedIcons = map[string]bool{
	"check": true, "clock": true, "layers": true, "server": true, "monitor": true, "alert": true, "sliders": true,
}

// RunDecorationHook executes non-blocking display hooks (catalog.decorate,
// service.decorate). Failures or timeouts gracefully degrade without impacting core views.
func (h *Host) RunDecorationHook(ctx context.Context, hookName string, summary any) []sdkv1.DecorationTag {
	if h == nil || h.DB == nil || h.Sandbox == nil {
		return nil
	}
	regs, err := h.resolveHookSubscribers(ctx, hookName)
	if err != nil || len(regs) == 0 {
		return nil
	}
	totalBudget := h.Sandbox.Limits.HookTotalBudget
	if totalBudget <= 0 {
		totalBudget = 300 * time.Millisecond
	}
	perBudget := h.Sandbox.Limits.HookTimeout
	if perBudget <= 0 {
		perBudget = 100 * time.Millisecond
	}
	deadline := time.Now().Add(totalBudget)
	hookCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	out := []sdkv1.DecorationTag{}
	for _, reg := range regs {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		budget := perBudget
		if remaining < budget {
			budget = remaining
		}
		tx, err := h.DB.BeginTx(hookCtx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			continue
		}
		mod, err := h.loadModuleForCall(hookCtx, tx, reg.pluginID, reg.version)
		tx.Rollback()
		if err != nil {
			continue
		}
		res, err := h.invokeAndRecord(hookCtx, mod, reg.handler, summary, []string{"settings.read"}, true, budget)
		if err != nil {
			continue // degrade gracefully on display hooks
		}
		var dr sdkv1.DecorationResult
		if json.Unmarshal(res.Raw, &dr) != nil {
			continue
		}
		for _, t := range dr.Tags {
			label := strings.TrimSpace(t.Label)
			note := strings.TrimSpace(t.Note)
			if label == "" || utf8.RuneCountInString(label) > 32 || utf8.RuneCountInString(note) > 64 {
				continue
			}
			icon := t.Icon
			if !allowedIcons[icon] {
				icon = "layers"
			}
			out = append(out, sdkv1.DecorationTag{Label: label, Icon: icon, Note: note})
			if len(out) >= 8 {
				return out
			}
		}
	}
	return out
}

// EmitEvent persists a post-commit domain event and fans out ordered
// deliveries to every enabled plugin subscribed to eventType with active
// events.subscribe grant. Third-party failures never block core transactions.
func EmitEvent(ctx context.Context, tx *sql.Tx, eventType, aggregateID string, sequence int64, traceID string, data map[string]any) (string, error) {
	if !slices.Contains(AllowedEvents, eventType) || !catalog.ValidID(aggregateID) || sequence < 1 {
		return "", ErrInvalidInput
	}
	if data == nil {
		data = map[string]any{}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	if traceID == "" || !catalog.ValidID(traceID) {
		_ = tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&traceID)
	}
	var eventID string
	err = tx.QueryRowContext(ctx, `INSERT INTO plugin_events(type,schema_version,aggregate_id,sequence,trace_id,data)
 VALUES($1,1,$2,$3,$4,$5::jsonb)
 ON CONFLICT(aggregate_id,type,sequence) DO NOTHING
 RETURNING event_id::text`, eventType, aggregateID, sequence, traceID, string(raw)).Scan(&eventID)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `SELECT event_id::text FROM plugin_events
 WHERE aggregate_id=$1 AND type=$2 AND sequence=$3`, aggregateID, eventType, sequence).Scan(&eventID)
	}
	if err != nil {
		return "", err
	}

	// Fan out to all enabled plugins that declare this event AND hold events.subscribe grant.
	rows, err := tx.QueryContext(ctx, `SELECT p.plugin_id,pv.manifest
 FROM plugins p
 JOIN plugin_versions pv ON pv.plugin_id=p.plugin_id AND pv.version=p.active_version
 WHERE p.state='enabled' AND EXISTS(
   SELECT FROM plugin_grants g WHERE g.plugin_id=p.plugin_id AND g.version=p.active_version
     AND g.capability='events.subscribe' AND g.revoked_at IS NULL
 )`)
	if err != nil {
		return eventID, err
	}
	type sub struct{ pluginID, handler string }
	subs := []sub{}
	for rows.Next() {
		var pid string
		var mRaw []byte
		if err = rows.Scan(&pid, &mRaw); err != nil {
			rows.Close()
			return eventID, err
		}
		var m Manifest
		if json.Unmarshal(mRaw, &m) != nil {
			continue
		}
		for _, ev := range m.Events {
			if ev.Type == eventType {
				subs = append(subs, sub{pluginID: pid, handler: ev.Handler})
			}
		}
	}
	rows.Close()
	for _, s := range subs {
		if _, err = tx.ExecContext(ctx, `INSERT INTO plugin_event_deliveries(event_id,plugin_id,handler,aggregate_id,sequence)
 VALUES($1,$2,$3,$4,$5) ON CONFLICT(event_id,plugin_id) DO NOTHING`,
			eventID, s.pluginID, s.handler, aggregateID, sequence); err != nil {
			return eventID, err
		}
	}
	return eventID, nil
}

type claimedDelivery struct {
	eventID     string
	pluginID    string
	version     string
	handler     string
	eventType   string
	schemaVer   int
	occurredAt  time.Time
	aggregateID string
	sequence    int64
	traceID     string
	dataRaw     []byte
	attempts    int
	leaseToken  int64
}

func (h *Host) claimEventDelivery(ctx context.Context) (claimedDelivery, bool, error) {
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return claimedDelivery{}, false, err
	}
	defer tx.Rollback()

	var c claimedDelivery
	// Enforce strict per-(plugin_id, aggregate_id) sequence order while skipping locked rows.
	err = tx.QueryRowContext(ctx, `SELECT d.event_id,d.plugin_id,p.active_version,d.handler,
 e.type,e.schema_version,e.occurred_at,d.aggregate_id,d.sequence,e.trace_id,e.data,d.attempts
 FROM plugin_event_deliveries d
 JOIN plugin_events e ON e.event_id=d.event_id
 JOIN plugins p ON p.plugin_id=d.plugin_id
 WHERE p.state='enabled'
   AND (p.circuit_open_until IS NULL OR p.circuit_open_until<=statement_timestamp())
   AND ((d.state='queued' AND d.next_run_at<=statement_timestamp())
        OR (d.state='running' AND d.lease_until<=statement_timestamp()))
   AND NOT EXISTS (
     SELECT 1 FROM plugin_event_deliveries prev
     WHERE prev.plugin_id=d.plugin_id AND prev.aggregate_id=d.aggregate_id
       AND prev.sequence<d.sequence AND prev.state IN ('queued','running','isolated')
   )
 ORDER BY d.next_run_at,d.aggregate_id,d.sequence,d.event_id LIMIT 1 FOR UPDATE OF d SKIP LOCKED`).Scan(
		&c.eventID, &c.pluginID, &c.version, &c.handler,
		&c.eventType, &c.schemaVer, &c.occurredAt, &c.aggregateID, &c.sequence, &c.traceID, &c.dataRaw, &c.attempts,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return claimedDelivery{}, false, nil
	}
	if err != nil {
		return claimedDelivery{}, false, err
	}
	err = tx.QueryRowContext(ctx, `UPDATE plugin_event_deliveries
 SET state='running',lease_until=clock_timestamp()+interval '30 seconds',lease_token=lease_token+1,
 attempts=attempts+1,updated_at=clock_timestamp()
 WHERE event_id=$1 AND plugin_id=$2 RETURNING lease_token,attempts`, c.eventID, c.pluginID).Scan(&c.leaseToken, &c.attempts)
	if err != nil {
		return claimedDelivery{}, false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE plugins SET in_flight=in_flight+1 WHERE plugin_id=$1`, c.pluginID); err != nil {
		return claimedDelivery{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return claimedDelivery{}, false, err
	}
	c.occurredAt = c.occurredAt.UTC()
	return c, true, nil
}

// ProcessOneEvent delivers one ordered async event to one plugin outside DB tx.
func (h *Host) ProcessOneEvent(ctx context.Context) (bool, error) {
	c, ok, err := h.claimEventDelivery(ctx)
	if err != nil || !ok {
		return false, err
	}
	defer func() {
		_, _ = h.DB.ExecContext(context.Background(), `UPDATE plugins SET in_flight=GREATEST(in_flight-1,0) WHERE plugin_id=$1`, c.pluginID)
	}()

	rtx, err := h.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return true, err
	}
	mod, modErr := h.loadModuleForCall(ctx, rtx, c.pluginID, c.version)
	rtx.Rollback()

	var dataObj any
	_ = json.Unmarshal(c.dataRaw, &dataObj)
	env := sdkv1.EventEnvelope{
		EventID:       c.eventID,
		Type:          c.eventType,
		SchemaVersion: c.schemaVer,
		OccurredAt:    c.occurredAt,
		AggregateID:   c.aggregateID,
		Sequence:      c.sequence,
		TraceID:       c.traceID,
		Data:          dataObj,
	}

	var failed bool
	var lastErr string
	var durMs int
	if modErr != nil {
		failed, lastErr = true, "module_unavailable"
	} else {
		res, callErr := h.invokeAndRecord(ctx, mod, c.handler, env, []string{"settings.read", "kv.own", "events.subscribe"}, false, 10*time.Second)
		durMs = int(res.Duration.Milliseconds())
		if callErr != nil {
			failed, lastErr = true, callErr.Error()
		} else {
			var lr sdkv1.LifecycleResult
			if json.Unmarshal(res.Raw, &lr) != nil || !lr.OK {
				failed = true
				lastErr = lr.Error
				if lastErr == "" {
					lastErr = "handler_rejected_event"
				}
			}
		}
	}

	ftx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return true, err
	}
	defer ftx.Rollback()

	if !failed {
		if _, err = ftx.ExecContext(ctx, `UPDATE plugin_event_deliveries
 SET state='done',lease_until=NULL,last_error='',last_duration_ms=$4,confirmed_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE event_id=$1 AND plugin_id=$2 AND lease_token=$3 AND state='running'`, c.eventID, c.pluginID, c.leaseToken, durMs); err != nil {
			return true, err
		}
		return true, ftx.Commit()
	}

	// Failure: retry using 10s, 1m, 5m, 30m, 2h; after 5 retries (6th attempt), isolate.
	if c.attempts <= len(EventBackoffSteps) {
		delay := EventBackoffSteps[c.attempts-1]
		nextRun := time.Now().UTC().Add(delay)
		if _, err = ftx.ExecContext(ctx, `UPDATE plugin_event_deliveries
 SET state='queued',lease_until=NULL,next_run_at=$4,last_error=$5,last_duration_ms=$6,updated_at=clock_timestamp()
 WHERE event_id=$1 AND plugin_id=$2 AND lease_token=$3 AND state='running'`,
			c.eventID, c.pluginID, c.leaseToken, nextRun, truncateErr(lastErr), durMs); err != nil {
			return true, err
		}
	} else {
		if _, err = ftx.ExecContext(ctx, `UPDATE plugin_event_deliveries
 SET state='isolated',lease_until=NULL,last_error=$4,last_duration_ms=$5,updated_at=clock_timestamp()
 WHERE event_id=$1 AND plugin_id=$2 AND lease_token=$3 AND state='running'`,
			c.eventID, c.pluginID, c.leaseToken, truncateErr(lastErr), durMs); err != nil {
			return true, err
		}
		if _, err = ftx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES('plugin.event_isolated',$1,'failure',gen_random_uuid(),jsonb_build_object('eventId',$2::text,'attempts',$3::int))`,
			c.pluginID, c.eventID, c.attempts); err != nil {
			return true, err
		}
	}
	return true, ftx.Commit()
}

func truncateErr(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

func (h *Host) DrainEvents(ctx context.Context) error {
	for range 32 {
		worked, err := h.ProcessOneEvent(ctx)
		if err != nil {
			return err
		}
		if !worked {
			break
		}
	}
	return nil
}

type EventDeliveryView struct {
	EventID        string     `json:"eventId"`
	PluginID       string     `json:"pluginId"`
	Type           string     `json:"type"`
	Handler        string     `json:"handler"`
	AggregateID    string     `json:"aggregateId"`
	Sequence       int64      `json:"sequence"`
	TraceID        string     `json:"traceId"`
	State          string     `json:"state"`
	Attempts       int        `json:"attempts"`
	NextRunAt      time.Time  `json:"nextRunAt"`
	LastError      string     `json:"lastError,omitempty"`
	LastDurationMs int        `json:"lastDurationMs"`
	OccurredAt     time.Time  `json:"occurredAt"`
	ConfirmedAt    *time.Time `json:"confirmedAt,omitempty"`
}

func (h *Host) ListEventDeliveries(ctx context.Context, tx *sql.Tx, pluginID, state string, offset int) ([]EventDeliveryView, error) {
	if pluginID != "" && !pluginIDPattern.MatchString(pluginID) {
		return nil, ErrInvalidInput
	}
	if !slices.Contains([]string{"", "queued", "running", "done", "isolated"}, state) || offset < 0 || offset > 1000000 {
		return nil, ErrInvalidInput
	}
	rows, err := tx.QueryContext(ctx, `SELECT d.event_id,d.plugin_id,e.type,d.handler,d.aggregate_id,d.sequence,e.trace_id,
 d.state,d.attempts,d.next_run_at,d.last_error,d.last_duration_ms,e.occurred_at,d.confirmed_at
 FROM plugin_event_deliveries d JOIN plugin_events e ON e.event_id=d.event_id
 WHERE ($1='' OR d.plugin_id=$1) AND ($2='' OR d.state=$2)
 ORDER BY (d.state='isolated') DESC,(d.state<>'done') DESC,e.occurred_at DESC,d.sequence DESC LIMIT 50 OFFSET $3`,
		pluginID, state, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventDeliveryView{}
	for rows.Next() {
		var v EventDeliveryView
		var conf sql.NullTime
		if err = rows.Scan(&v.EventID, &v.PluginID, &v.Type, &v.Handler, &v.AggregateID, &v.Sequence, &v.TraceID,
			&v.State, &v.Attempts, &v.NextRunAt, &v.LastError, &v.LastDurationMs, &v.OccurredAt, &conf); err != nil {
			return nil, err
		}
		v.NextRunAt = v.NextRunAt.UTC()
		v.OccurredAt = v.OccurredAt.UTC()
		if conf.Valid {
			t := conf.Time.UTC()
			v.ConfirmedAt = &t
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ReplayDelivery re-queues an isolated or failed event delivery preserving the
// exact original eventId (PLAN.md 6.3: 重新投递不生成新事件 ID).
func (h *Host) ReplayDelivery(ctx context.Context, tx *sql.Tx, eventID, pluginID string) error {
	if !catalog.ValidID(eventID) || !pluginIDPattern.MatchString(pluginID) {
		return ErrInvalidInput
	}
	r, err := tx.ExecContext(ctx, `UPDATE plugin_event_deliveries
 SET state='queued',attempts=0,next_run_at=clock_timestamp(),lease_until=NULL,last_error='',updated_at=clock_timestamp()
 WHERE event_id=$1 AND plugin_id=$2 AND state IN ('isolated','queued')`, eventID, pluginID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}
