// Package resttest provides a programmable local HTTP test server implementing
// DS-Panel's PLAN.md 7.2 Generic REST upstream contract for automated contract
// tests, integration tests and local demos.
package resttest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Mode string

const (
	ModeSync                  Mode = "sync"
	ModeAsync                 Mode = "async"
	ModeRateLimited           Mode = "rate_limited"
	ModeMissingRemoteID       Mode = "missing_remote_id"
	ModeTimeout               Mode = "timeout"
	ModeInvalidJSON           Mode = "invalid_json"
	ModeQuotaExceeded         Mode = "quota_exceeded"
	ModeDisconnectAfterCommit Mode = "disconnect_after_commit"
)

type Behavior struct {
	Mode              Mode
	RetryAfterSeconds int
	TimeoutDelay      time.Duration
	UnknownStatus     bool
	RawUnknownStatus  string
	SupportsLookup    bool
	SupportsResume    bool
	AsyncReadyAfter   int // number of lookups before async op succeeds (0 => ready immediately on first lookup)
}

type Instance struct {
	RemoteID      string            `json:"remoteId"`
	RemoteSKU     string            `json:"remoteSku"`
	Cycle         string            `json:"cycle"`
	Options       map[string]string `json:"options"`
	Status        string            `json:"status"`
	SuspendReason string            `json:"suspendReason,omitempty"`
	ExpiresAt     time.Time         `json:"expiresAt"`
	Revision      int64             `json:"revision"`
	ObservedAt    time.Time         `json:"observedAt"`
}

type Operation struct {
	IdempotencyKey string
	RemoteTaskID   string
	Action         string
	Outcome        string
	RemoteID       string
	EffectiveAt    time.Time
	ExpiresAt      *time.Time
	Revision       int64
	LookupsLeft    int
	ErrorCode      string
	Message        string
}

type Server struct {
	HTTP *httptest.Server

	mu            sync.Mutex
	authHeader    string
	authValue     string
	behavior      Behavior
	clock         time.Time
	seq           int64
	instances     map[string]*Instance
	operations    map[string]*Operation
	tasks         map[string]*Operation
	lastProvision map[string]any
	requestCount  atomic.Int64
}

func New(authHeader, authValue string) *Server {
	s := &Server{
		authHeader: authHeader,
		authValue:  authValue,
		behavior: Behavior{
			Mode:              ModeSync,
			RetryAfterSeconds: 12,
			TimeoutDelay:      300 * time.Millisecond,
			RawUnknownStatus:  "migrating_v99",
			SupportsLookup:    true,
			SupportsResume:    true,
		},
		clock:      time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC),
		instances:  map[string]*Instance{},
		operations: map[string]*Operation{},
		tasks:      map[string]*Operation{},
	}
	s.HTTP = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	return s
}

func (s *Server) Close() { s.HTTP.Close() }

func (s *Server) URL() string { return s.HTTP.URL }

func (s *Server) SetBehavior(b Behavior) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.Mode == "" {
		b.Mode = ModeSync
	}
	if b.RetryAfterSeconds <= 0 {
		b.RetryAfterSeconds = 12
	}
	if b.TimeoutDelay <= 0 {
		b.TimeoutDelay = 300 * time.Millisecond
	}
	if b.RawUnknownStatus == "" {
		b.RawUnknownStatus = "migrating_v99"
	}
	s.behavior = b
}

func (s *Server) CompleteAllPending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, op := range s.operations {
		if op.Outcome == "pending" {
			op.Outcome = "succeeded"
			op.LookupsLeft = 0
		}
	}
}

func (s *Server) InstanceCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.instances)
}

func (s *Server) LastProvisionBody() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{}
	for k, v := range s.lastProvision {
		out[k] = v
	}
	return out
}

func (s *Server) RequestCount() int64 { return s.requestCount.Load() }

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.requestCount.Add(1)
	s.mu.Lock()
	authH, authV := s.authHeader, s.authValue
	beh := s.behavior
	s.mu.Unlock()

	if authH != "" && r.Header.Get(authH) != authV {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"errorCode": "unauthorized", "message": "invalid credentials"})
		return
	}

	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/catalog":
		if s.applyPreFaults(w, beh) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{{
			"remoteSku": "example", "name": "通用计算示例", "group": "通用型", "cpu": 2, "memoryMB": 2048, "diskGB": 40,
			"bandwidthMbps": 10, "ipCount": 1, "region": "一区", "stock": -1, "available": true, "costs": map[string]string{"month": "1200"},
		}}})
	case r.Method == http.MethodPost && path == "/instances":
		s.handleProvision(w, r, beh)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/instances/"):
		id := strings.TrimPrefix(path, "/instances/")
		s.handleSync(w, id, beh)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/instances/") && strings.HasSuffix(path, "/renewals"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/instances/"), "/renewals")
		s.handleRenew(w, r, id, beh)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/instances/") && strings.HasSuffix(path, "/suspend"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/instances/"), "/suspend")
		s.handleSuspend(w, r, id, beh)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/instances/") && strings.HasSuffix(path, "/resume"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/instances/"), "/resume")
		s.handleResume(w, r, id, beh)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/instances/") && strings.HasSuffix(path, "/termination"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/instances/"), "/termination")
		s.handleTerminate(w, r, id, beh)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/operations/"):
		key := strings.TrimPrefix(path, "/operations/")
		s.handleLookup(w, key, beh)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"errorCode": "not_found", "message": "route not found"})
	}
}

func (s *Server) applyPreFaults(w http.ResponseWriter, beh Behavior) bool {
	switch beh.Mode {
	case ModeRateLimited:
		w.Header().Set("Retry-After", fmt.Sprintf("%d", beh.RetryAfterSeconds))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"errorCode": "rate_limited", "message": "too many requests"})
		return true
	case ModeTimeout:
		time.Sleep(beh.TimeoutDelay)
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{"errorCode": "unavailable", "message": "timed out"})
		return true
	case ModeInvalidJSON:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"outcome":"succeeded", truncated`))
		return true
	case ModeQuotaExceeded:
		writeJSON(w, http.StatusPaymentRequired, map[string]any{"errorCode": "quota_exceeded", "message": "account quota exceeded"})
		return true
	}
	return false
}

func (s *Server) handleProvision(w http.ResponseWriter, r *http.Request, beh Behavior) {
	if s.applyPreFaults(w, beh) {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errorCode": "invalid_request", "message": "bad json"})
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key, _ = body["idempotencyKey"].(string)
	}
	if key == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errorCode": "invalid_request", "message": "missing idempotencyKey"})
		return
	}

	s.mu.Lock()
	s.lastProvision = body
	if existing, ok := s.operations[key]; ok {
		resp := opToMap(existing)
		status := http.StatusOK
		if existing.Outcome == "pending" {
			status = http.StatusAccepted
		}
		s.mu.Unlock()
		writeJSON(w, status, resp)
		return
	}

	if beh.Mode == ModeMissingRemoteID {
		s.mu.Unlock()
		now := time.Now().UTC()
		writeJSON(w, http.StatusOK, map[string]any{
			"outcome":     "succeeded",
			"effectiveAt": now.Format(time.RFC3339),
			"expiresAt":   now.AddDate(0, 1, 0).Format(time.RFC3339),
			"revision":    1,
		})
		return
	}

	s.seq++
	remoteID := fmt.Sprintf("rest-vm-%04d", s.seq)
	taskID := fmt.Sprintf("task-%04d", s.seq)
	now := s.clock
	s.clock = s.clock.Add(time.Second)
	cycle, _ := body["cycle"].(string)
	sku, _ := body["remoteSku"].(string)
	exp := addMappedCycle(now, cycle, 1)
	opts := map[string]string{}
	if m, ok := body["options"].(map[string]any); ok {
		for k, v := range m {
			if str, ok := v.(string); ok {
				opts[k] = str
			}
		}
	}
	inst := &Instance{
		RemoteID: remoteID, RemoteSKU: sku, Cycle: cycle, Options: opts,
		Status: "running", ExpiresAt: exp, Revision: 1, ObservedAt: now,
	}
	s.instances[remoteID] = inst

	outcome := "succeeded"
	lookupsLeft := 0
	if beh.Mode == ModeAsync {
		outcome = "pending"
		lookupsLeft = beh.AsyncReadyAfter
	}
	op := &Operation{
		IdempotencyKey: key, RemoteTaskID: taskID, Action: "provision",
		Outcome: outcome, RemoteID: remoteID, EffectiveAt: now, ExpiresAt: &exp,
		Revision: 1, LookupsLeft: lookupsLeft,
	}
	s.operations[key] = op
	s.tasks[taskID] = op
	resp := opToMap(op)
	s.mu.Unlock()

	if beh.Mode == ModeDisconnectAfterCommit {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"errorCode": "unavailable", "message": "connection dropped after commit"})
		return
	}
	if outcome == "pending" {
		writeJSON(w, http.StatusAccepted, map[string]any{"outcome": "pending", "remoteTaskId": taskID, "retryAfterSeconds": 1})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRenew(w http.ResponseWriter, r *http.Request, id string, beh Behavior) {
	if s.applyPreFaults(w, beh) {
		return
	}
	var body struct {
		IdempotencyKey    string `json:"idempotencyKey"`
		PreviousExpiresAt string `json:"previousExpiresAt"`
		CycleUnit         string `json:"cycleUnit"`
		CycleCount        int    `json:"cycleCount"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errorCode": "invalid_request"})
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = body.IdempotencyKey
	}

	s.mu.Lock()
	if existing, ok := s.operations[key]; ok {
		resp := opToMap(existing)
		status := http.StatusOK
		if existing.Outcome == "pending" {
			status = http.StatusAccepted
		}
		s.mu.Unlock()
		writeJSON(w, status, resp)
		return
	}
	inst, ok := s.instances[id]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"errorCode": "not_found"})
		return
	}
	s.seq++
	taskID := fmt.Sprintf("task-%04d", s.seq)
	now := s.clock
	s.clock = s.clock.Add(time.Second)
	base := inst.ExpiresAt
	if prev, err := time.Parse(time.RFC3339, body.PreviousExpiresAt); err == nil && prev.After(base) {
		base = prev.UTC()
	}
	nextExp := addMappedCycle(base, body.CycleUnit, body.CycleCount)
	inst.ExpiresAt = nextExp
	inst.Revision++
	inst.ObservedAt = now

	outcome := "succeeded"
	lookupsLeft := 0
	if beh.Mode == ModeAsync {
		outcome = "pending"
		lookupsLeft = beh.AsyncReadyAfter
	}
	op := &Operation{
		IdempotencyKey: key, RemoteTaskID: taskID, Action: "renew",
		Outcome: outcome, RemoteID: id, EffectiveAt: now, ExpiresAt: &nextExp,
		Revision: inst.Revision, LookupsLeft: lookupsLeft,
	}
	s.operations[key] = op
	s.tasks[taskID] = op
	resp := opToMap(op)
	s.mu.Unlock()

	if beh.Mode == ModeDisconnectAfterCommit {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"errorCode": "unavailable"})
		return
	}
	if outcome == "pending" {
		writeJSON(w, http.StatusAccepted, map[string]any{"outcome": "pending", "remoteTaskId": taskID, "retryAfterSeconds": 1})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSuspend(w http.ResponseWriter, r *http.Request, id string, beh Behavior) {
	if s.applyPreFaults(w, beh) {
		return
	}
	var body struct {
		IdempotencyKey string `json:"idempotencyKey"`
		ReasonCode     string `json:"reasonCode"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = body.IdempotencyKey
	}

	s.mu.Lock()
	if existing, ok := s.operations[key]; ok {
		resp := opToMap(existing)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	inst, ok := s.instances[id]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"errorCode": "not_found"})
		return
	}
	s.seq++
	taskID := fmt.Sprintf("task-%04d", s.seq)
	now := s.clock
	s.clock = s.clock.Add(time.Second)
	inst.Status = "paused"
	inst.SuspendReason = body.ReasonCode
	inst.Revision++
	inst.ObservedAt = now
	op := &Operation{
		IdempotencyKey: key, RemoteTaskID: taskID, Action: "suspend",
		Outcome: "succeeded", RemoteID: id, EffectiveAt: now, Revision: inst.Revision,
	}
	s.operations[key] = op
	s.tasks[taskID] = op
	resp := opToMap(op)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request, id string, beh Behavior) {
	if !beh.SupportsResume {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"errorCode": "not_supported", "message": "resume unsupported"})
		return
	}
	if s.applyPreFaults(w, beh) {
		return
	}
	var body struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = body.IdempotencyKey
	}

	s.mu.Lock()
	if existing, ok := s.operations[key]; ok {
		resp := opToMap(existing)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	inst, ok := s.instances[id]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"errorCode": "not_found"})
		return
	}
	s.seq++
	taskID := fmt.Sprintf("task-%04d", s.seq)
	now := s.clock
	s.clock = s.clock.Add(time.Second)
	inst.Status = "running"
	inst.SuspendReason = ""
	inst.Revision++
	inst.ObservedAt = now
	op := &Operation{
		IdempotencyKey: key, RemoteTaskID: taskID, Action: "resume",
		Outcome: "succeeded", RemoteID: id, EffectiveAt: now, Revision: inst.Revision,
	}
	s.operations[key] = op
	s.tasks[taskID] = op
	resp := opToMap(op)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTerminate(w http.ResponseWriter, r *http.Request, id string, beh Behavior) {
	if s.applyPreFaults(w, beh) {
		return
	}
	var body struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = body.IdempotencyKey
	}

	s.mu.Lock()
	if existing, ok := s.operations[key]; ok {
		resp := opToMap(existing)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	inst, ok := s.instances[id]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"errorCode": "not_found"})
		return
	}
	s.seq++
	taskID := fmt.Sprintf("task-%04d", s.seq)
	now := s.clock
	s.clock = s.clock.Add(time.Second)
	inst.Status = "destroyed"
	inst.Revision++
	inst.ObservedAt = now
	op := &Operation{
		IdempotencyKey: key, RemoteTaskID: taskID, Action: "terminate",
		Outcome: "succeeded", RemoteID: id, EffectiveAt: now, Revision: inst.Revision,
	}
	s.operations[key] = op
	s.tasks[taskID] = op
	resp := opToMap(op)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSync(w http.ResponseWriter, id string, beh Behavior) {
	if beh.Mode == ModeInvalidJSON {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`not-json`))
		return
	}
	s.mu.Lock()
	inst, ok := s.instances[id]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"errorCode": "not_found"})
		return
	}
	status := inst.Status
	if beh.UnknownStatus {
		status = beh.RawUnknownStatus
	}
	resp := map[string]any{
		"remoteId":      inst.RemoteID,
		"status":        status,
		"suspendReason": inst.SuspendReason,
		"expiresAt":     inst.ExpiresAt.UTC().Format(time.RFC3339),
		"revision":      inst.Revision,
		"observedAt":    inst.ObservedAt.UTC().Format(time.RFC3339),
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleLookup(w http.ResponseWriter, key string, beh Behavior) {
	if !beh.SupportsLookup {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"errorCode": "not_supported", "message": "lookup unsupported"})
		return
	}
	s.mu.Lock()
	op, ok := s.operations[key]
	if !ok {
		op, ok = s.tasks[key]
	}
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"errorCode": "not_found"})
		return
	}
	if op.Outcome == "pending" {
		if op.LookupsLeft > 0 {
			op.LookupsLeft--
		} else {
			op.Outcome = "succeeded"
		}
	}
	resp := opToMap(op)
	status := http.StatusOK
	if op.Outcome == "pending" {
		status = http.StatusAccepted
	}
	s.mu.Unlock()
	writeJSON(w, status, resp)
}

func opToMap(op *Operation) map[string]any {
	m := map[string]any{
		"outcome":      op.Outcome,
		"remoteId":     op.RemoteID,
		"remoteTaskId": op.RemoteTaskID,
		"effectiveAt":  op.EffectiveAt.UTC().Format(time.RFC3339),
		"revision":     op.Revision,
		"errorCode":    op.ErrorCode,
		"message":      op.Message,
	}
	if op.ExpiresAt != nil {
		m["expiresAt"] = op.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return m
}

func addMappedCycle(base time.Time, unit string, count int) time.Time {
	if count <= 0 {
		count = 1
	}
	switch strings.ToLower(unit) {
	case "quarter", "quarterly", "3m":
		return base.UTC().AddDate(0, 3*count, 0)
	case "year", "yearly", "annual", "12m":
		return base.UTC().AddDate(count, 0, 0)
	default:
		return base.UTC().AddDate(0, count, 0)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
