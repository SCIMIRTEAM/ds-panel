package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	sdkv1 "ds-panel/sdk/v1"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

const (
	hostErrDenied         int32 = -1
	hostErrCallLimit      int32 = -2
	hostErrInvalidRequest int32 = -3
	hostErrKVQuota        int32 = -4
	hostErrBufferSmall    int32 = -5
	hostErrHookForbidden  int32 = -6
)

var (
	ErrResponseTooLarge    = errors.New("plugin response exceeds 256 KiB limit")
	ErrConcurrencyLimit    = errors.New("plugin concurrency limit exceeded")
	ErrCircuitOpen         = errors.New("plugin circuit breaker is open")
	ErrCapabilityDenied    = errors.New("plugin capability denied")
	ErrHostCallLimit       = errors.New("plugin exceeded host call limit")
	ErrKVQuotaExceeded     = errors.New("plugin private KV quota exceeded")
	ErrTimeout             = errors.New("plugin execution timed out")
	ErrInvalidPluginOutput = errors.New("plugin returned invalid JSON output")
)

type SandboxLimits struct {
	MemoryPages      uint32        // default 512 pages = 32 MiB
	MaxResponseBytes uint32        // default 262144 bytes = 256 KiB
	MaxConcurrency   int           // default 2 per plugin
	DefaultTimeout   time.Duration // default 20s
	HookTimeout      time.Duration // default 100ms
	HookTotalBudget  time.Duration // default 300ms
	MaxHostCalls     int           // default 32 per invocation
	MaxKVKeys        int           // default 128 per plugin
	MaxKVBytes       int           // default 1 MiB per plugin
	CircuitThreshold int           // default 5 consecutive failures
	CircuitCooldown  time.Duration // default 60s
}

func DefaultSandboxLimits() SandboxLimits {
	return SandboxLimits{
		MemoryPages:      512,
		MaxResponseBytes: 256 << 10,
		MaxConcurrency:   2,
		DefaultTimeout:   20 * time.Second,
		HookTimeout:      100 * time.Millisecond,
		HookTotalBudget:  300 * time.Millisecond,
		MaxHostCalls:     32,
		MaxKVKeys:        128,
		MaxKVBytes:       1 << 20,
		CircuitThreshold: 5,
		CircuitCooldown:  60 * time.Second,
	}
}

// KVStore provides strictly plugin-isolated private key/value storage.
type KVStore interface {
	Get(ctx context.Context, pluginID, key string) ([]byte, bool, error)
	Put(ctx context.Context, pluginID, key string, val []byte, maxKeys, maxBytes int) error
	Delete(ctx context.Context, pluginID, key string) error
}

type InvokeRequest struct {
	CallID       string
	PluginID     string
	Version      string
	Digest       string
	SiteID       string
	Scope        string
	Operation    string
	Payload      any
	WasmBytes    []byte
	ManifestCaps []string
	GrantedCaps  []string
	ScenarioCaps []string
	IsSyncHook   bool
	Settings     map[string]any // sanitized non-secret settings ONLY
	KV           KVStore
	Timeout      time.Duration
}

type InvokeResponse struct {
	Raw          []byte
	Duration     time.Duration
	HostCalls    int
	Denials      []string
	LimitReached string
}

type circuitState struct {
	failures  int
	openUntil time.Time
}

// Sandbox executes untrusted WebAssembly modules in isolated per-call instances
// with strict memory, timeout, concurrency, host-call and capability bounds.
type Sandbox struct {
	Limits SandboxLimits

	mu       sync.Mutex
	sem      map[string]chan struct{}
	circuits map[string]*circuitState
	runtime  wazero.Runtime
	compiled map[string]wazero.CompiledModule
}

func NewSandbox(limits SandboxLimits) *Sandbox {
	if limits.MemoryPages == 0 {
		limits = DefaultSandboxLimits()
	}
	return &Sandbox{
		Limits:   limits,
		sem:      map[string]chan struct{}{},
		circuits: map[string]*circuitState{},
		compiled: map[string]wazero.CompiledModule{},
	}
}

func (s *Sandbox) Close(ctx context.Context) error {
	s.mu.Lock()
	rt := s.runtime
	s.runtime = nil
	s.compiled = map[string]wazero.CompiledModule{}
	s.mu.Unlock()
	if rt != nil {
		return rt.Close(ctx)
	}
	return nil
}

// EffectiveCapabilities computes manifest ∩ adminGrants ∩ scenarioAllowed.
// Deny-first: any capability absent from any layer is denied.
func EffectiveCapabilities(manifestCaps, grantedCaps, scenarioCaps []string) map[string]bool {
	out := map[string]bool{}
	for _, c := range manifestCaps {
		if slices.Contains(grantedCaps, c) && slices.Contains(scenarioCaps, c) {
			out[c] = true
		}
	}
	return out
}

func (s *Sandbox) ResetCircuit(pluginID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.circuits, pluginID)
}

func (s *Sandbox) CircuitInfo(pluginID string) (failures int, openUntil time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.circuits[pluginID]; c != nil {
		return c.failures, c.openUntil
	}
	return 0, time.Time{}
}

func (s *Sandbox) checkCircuit(pluginID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.circuits[pluginID]
	if c != nil && now.Before(c.openUntil) {
		return ErrCircuitOpen
	}
	return nil
}

func (s *Sandbox) recordOutcome(pluginID string, failed bool, now time.Time) (int, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.circuits[pluginID]
	if c == nil {
		c = &circuitState{}
		s.circuits[pluginID] = c
	}
	if !failed {
		c.failures = 0
		c.openUntil = time.Time{}
		return 0, time.Time{}
	}
	c.failures++
	threshold := s.Limits.CircuitThreshold
	if threshold <= 0 {
		threshold = 5
	}
	cooldown := s.Limits.CircuitCooldown
	if cooldown <= 0 {
		cooldown = 60 * time.Second
	}
	if c.failures >= threshold {
		c.openUntil = now.Add(cooldown)
	}
	return c.failures, c.openUntil
}

func (s *Sandbox) acquireSlot(pluginID string) (func(), error) {
	s.mu.Lock()
	ch := s.sem[pluginID]
	if ch == nil {
		capN := s.Limits.MaxConcurrency
		if capN <= 0 {
			capN = 2
		}
		ch = make(chan struct{}, capN)
		s.sem[pluginID] = ch
	}
	s.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	default:
		return nil, ErrConcurrencyLimit
	}
}

type callContextKey struct{}

type callState struct {
	req          InvokeRequest
	effective    map[string]bool
	hostCalls    int
	maxHostCalls int
	maxKVKeys    int
	maxKVBytes   int
	denials      []string
	limitErr     string
}

func (s *Sandbox) ensureRuntime(ctx context.Context) (wazero.Runtime, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runtime != nil {
		return s.runtime, nil
	}
	cfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(s.Limits.MemoryPages)
	rt := wazero.NewRuntimeWithConfig(context.Background(), cfg)
	// Register ONLY the restricted DS-Panel host ABI; never instantiate WASI.
	_, err := rt.NewHostModuleBuilder("env").
		NewFunctionBuilder().
		WithFunc(hostCallBridge).
		Export("host_call").
		Instantiate(context.Background())
	if err != nil {
		rt.Close(context.Background())
		return nil, err
	}
	s.runtime = rt
	return rt, nil
}

func hostCallBridge(ctx context.Context, mod api.Module, opPtr, opLen, reqPtr, reqLen, respPtr, respCap uint32) int32 {
	st, ok := ctx.Value(callContextKey{}).(*callState)
	if !ok || st == nil {
		return hostErrDenied
	}
	st.hostCalls++
	if st.hostCalls > st.maxHostCalls {
		st.limitErr = "host_call_limit_exceeded"
		return hostErrCallLimit
	}
	mem := mod.Memory()
	if mem == nil || opLen > 64 || reqLen > 65536 {
		return hostErrInvalidRequest
	}
	opBytes, ok := mem.Read(opPtr, opLen)
	if !ok {
		return hostErrInvalidRequest
	}
	reqBytes, ok := mem.Read(reqPtr, reqLen)
	if !ok {
		return hostErrInvalidRequest
	}
	op := string(opBytes)

	writeResp := func(b []byte) int32 {
		if uint32(len(b)) > respCap {
			return hostErrBufferSmall
		}
		if !mem.Write(respPtr, b) {
			return hostErrBufferSmall
		}
		return int32(len(b))
	}

	switch op {
	case "settings.read":
		if !st.effective["settings.read"] {
			st.denials = append(st.denials, "capability_denied:settings.read")
			return hostErrDenied
		}
		// Never expose raw secret values; Settings only holds sanitized non-secret fields.
		vals := st.req.Settings
		if vals == nil {
			vals = map[string]any{}
		}
		raw, err := json.Marshal(vals)
		if err != nil {
			return hostErrInvalidRequest
		}
		return writeResp(raw)

	case "kv.get":
		if !st.effective["kv.own"] {
			st.denials = append(st.denials, "capability_denied:kv.own")
			return hostErrDenied
		}
		if st.req.KV == nil {
			return hostErrDenied
		}
		var q struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(reqBytes, &q) != nil || q.Key == "" || len(q.Key) > 128 {
			return hostErrInvalidRequest
		}
		val, found, err := st.req.KV.Get(ctx, st.req.PluginID, q.Key)
		if err != nil {
			return hostErrInvalidRequest
		}
		out, _ := json.Marshal(map[string]any{"found": found, "value": string(val)})
		return writeResp(out)

	case "kv.put":
		if st.req.IsSyncHook {
			st.denials = append(st.denials, "hook_write_forbidden:kv.put")
			return hostErrHookForbidden
		}
		if !st.effective["kv.own"] {
			st.denials = append(st.denials, "capability_denied:kv.own")
			return hostErrDenied
		}
		if st.req.KV == nil {
			return hostErrDenied
		}
		var q struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if json.Unmarshal(reqBytes, &q) != nil || q.Key == "" || len(q.Key) > 128 {
			return hostErrInvalidRequest
		}
		if err := st.req.KV.Put(ctx, st.req.PluginID, q.Key, []byte(q.Value), st.maxKVKeys, st.maxKVBytes); err != nil {
			if errors.Is(err, ErrKVQuotaExceeded) {
				st.limitErr = "kv_quota_exceeded"
				return hostErrKVQuota
			}
			return hostErrInvalidRequest
		}
		return writeResp([]byte(`{"ok":true}`))

	case "kv.delete":
		if st.req.IsSyncHook {
			st.denials = append(st.denials, "hook_write_forbidden:kv.delete")
			return hostErrHookForbidden
		}
		if !st.effective["kv.own"] {
			st.denials = append(st.denials, "capability_denied:kv.own")
			return hostErrDenied
		}
		if st.req.KV == nil {
			return hostErrDenied
		}
		var q struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(reqBytes, &q) != nil || q.Key == "" || len(q.Key) > 128 {
			return hostErrInvalidRequest
		}
		if err := st.req.KV.Delete(ctx, st.req.PluginID, q.Key); err != nil {
			return hostErrInvalidRequest
		}
		return writeResp([]byte(`{"ok":true}`))

	case "http.request":
		if st.req.IsSyncHook {
			st.denials = append(st.denials, "hook_network_forbidden:http.request")
			return hostErrHookForbidden
		}
		if !st.effective["http.request"] {
			st.denials = append(st.denials, "capability_denied:http.request")
			return hostErrDenied
		}
		// Outbound proxy is explicitly disabled in Stage 08 host sandbox (enabled in Stage 10).
		st.denials = append(st.denials, "capability_denied:http.request_unconfigured")
		return hostErrDenied

	default:
		st.denials = append(st.denials, "capability_denied:unknown_host_op")
		return hostErrDenied
	}
}

func (s *Sandbox) compile(ctx context.Context, rt wazero.Runtime, key string, wasmBytes []byte) (wazero.CompiledModule, error) {
	s.mu.Lock()
	if mod, ok := s.compiled[key]; ok {
		s.mu.Unlock()
		return mod, nil
	}
	s.mu.Unlock()

	mod, err := rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if len(s.compiled) >= 64 {
		// Evict cache safely when full to bound compilation memory.
		for k, old := range s.compiled {
			_ = old.Close(context.Background())
			delete(s.compiled, k)
			break
		}
	}
	s.compiled[key] = mod
	s.mu.Unlock()
	return mod, nil
}

// Invoke runs a single operation against a fresh, isolated Wasm instance.
func (s *Sandbox) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	started := time.Now().UTC()
	if req.Operation != "healthCheck" && req.Operation != "validateSettings" && req.Operation != "migrateSettings" {
		if err := s.checkCircuit(req.PluginID, started); err != nil {
			return InvokeResponse{}, err
		}
	}
	release, err := s.acquireSlot(req.PluginID)
	if err != nil {
		return InvokeResponse{}, err
	}
	defer release()

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = s.Limits.DefaultTimeout
		if req.IsSyncHook {
			timeout = s.Limits.HookTimeout
		}
	}
	deadline := started.Add(timeout)
	callCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	rt, err := s.ensureRuntime(callCtx)
	if err != nil {
		return InvokeResponse{}, err
	}

	cacheKey := req.PluginID + "@" + req.Version + "@" + req.Digest
	compiled, err := s.compile(callCtx, rt, cacheKey, req.WasmBytes)
	if err != nil {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return InvokeResponse{Duration: time.Since(started)}, fmt.Errorf("compile wasm: %w", err)
	}

	st := &callState{
		req:          req,
		effective:    EffectiveCapabilities(req.ManifestCaps, req.GrantedCaps, req.ScenarioCaps),
		maxHostCalls: s.Limits.MaxHostCalls,
		maxKVKeys:    s.Limits.MaxKVKeys,
		maxKVBytes:   s.Limits.MaxKVBytes,
	}
	if st.maxHostCalls <= 0 {
		st.maxHostCalls = 32
	}
	callCtx = context.WithValue(callCtx, callContextKey{}, st)

	inst, err := rt.InstantiateModule(callCtx, compiled, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return InvokeResponse{Duration: time.Since(started)}, ErrTimeout
		}
		return InvokeResponse{Duration: time.Since(started)}, fmt.Errorf("instantiate wasm: %w", err)
	}
	defer inst.Close(context.Background())

	allocFn := inst.ExportedFunction("alloc")
	invokeFn := inst.ExportedFunction("invoke")
	mem := inst.Memory()
	if allocFn == nil || invokeFn == nil || mem == nil {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return InvokeResponse{Duration: time.Since(started)}, errors.New("wasm module missing required ABI exports (memory, alloc, invoke)")
	}

	envJSON, err := json.Marshal(sdkv1.CallEnvelope{
		CallID:   req.CallID,
		PluginID: req.PluginID,
		Version:  req.Version,
		SiteID:   req.SiteID,
		Deadline: deadline,
		Scope:    req.Scope,
		Payload:  req.Payload,
	})
	if err != nil {
		return InvokeResponse{Duration: time.Since(started)}, err
	}
	opBytes := []byte(req.Operation)

	opPtr, err := guestAllocAndWrite(callCtx, allocFn, mem, opBytes)
	if err != nil {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return InvokeResponse{Duration: time.Since(started)}, err
	}
	reqPtr, err := guestAllocAndWrite(callCtx, allocFn, mem, envJSON)
	if err != nil {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return InvokeResponse{Duration: time.Since(started)}, err
	}

	results, err := invokeFn.Call(callCtx, uint64(opPtr), uint64(len(opBytes)), uint64(reqPtr), uint64(len(envJSON)))
	dur := time.Since(started)
	resp := InvokeResponse{
		Duration:     dur,
		HostCalls:    st.hostCalls,
		Denials:      st.denials,
		LimitReached: st.limitErr,
	}
	if err != nil {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return resp, ErrTimeout
		}
		return resp, fmt.Errorf("wasm invoke failed: %w", err)
	}
	if st.limitErr == "host_call_limit_exceeded" {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return resp, ErrHostCallLimit
	}
	if st.limitErr == "kv_quota_exceeded" {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return resp, ErrKVQuotaExceeded
	}
	if len(results) != 1 {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return resp, ErrInvalidPluginOutput
	}
	packed := results[0]
	respPtr := uint32(packed >> 32)
	respLen := uint32(packed & 0xffffffff)
	if respLen > s.Limits.MaxResponseBytes {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return resp, ErrResponseTooLarge
	}
	raw, ok := mem.Read(respPtr, respLen)
	if !ok || !utf8.Valid(raw) {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return resp, ErrInvalidPluginOutput
	}
	copied := make([]byte, len(raw))
	copy(copied, raw)
	if !json.Valid(copied) {
		s.recordOutcome(req.PluginID, true, time.Now().UTC())
		return resp, ErrInvalidPluginOutput
	}
	resp.Raw = copied
	s.recordOutcome(req.PluginID, false, time.Now().UTC())
	return resp, nil
}

func guestAllocAndWrite(ctx context.Context, allocFn api.Function, mem api.Memory, data []byte) (uint32, error) {
	if len(data) == 0 {
		return 0, nil
	}
	res, err := allocFn.Call(ctx, uint64(len(data)))
	if err != nil || len(res) != 1 {
		return 0, fmt.Errorf("guest alloc failed: %w", err)
	}
	ptr := uint32(res[0])
	if !mem.Write(ptr, data) {
		return 0, errors.New("guest memory write out of bounds")
	}
	return ptr, nil
}
