package extensions_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"ds-panel/extensions/samples"
	"ds-panel/internal/extensions"
	sdkv1 "ds-panel/sdk/v1"
)

type memKV struct {
	mu   sync.Mutex
	data map[string]map[string][]byte
}

func newMemKV() *memKV { return &memKV{data: map[string]map[string][]byte{}} }

func (m *memKV) Get(_ context.Context, pluginID, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[pluginID][key]
	return append([]byte(nil), v...), ok, nil
}

func (m *memKV) Put(_ context.Context, pluginID, key string, val []byte, maxKeys, maxBytes int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ns := m.data[pluginID]
	if ns == nil {
		ns = map[string][]byte{}
		m.data[pluginID] = ns
	}
	_, exists := ns[key]
	if !exists && len(ns)+1 > maxKeys {
		return extensions.ErrKVQuotaExceeded
	}
	total := len(val)
	for k, existing := range ns {
		if k != key {
			total += len(existing)
		}
	}
	if total > maxBytes {
		return extensions.ErrKVQuotaExceeded
	}
	ns[key] = append([]byte(nil), val...)
	return nil
}

func (m *memKV) Delete(_ context.Context, pluginID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data[pluginID], key)
	return nil
}

func TestSandboxSampleExecutionAndCapabilities(t *testing.T) {
	sb := extensions.NewSandbox(extensions.DefaultSandboxLimits())
	defer sb.Close(t.Context())
	kv := newMemKV()
	wasm := samples.BuildSampleWasm("v1")
	ctx := t.Context()

	// 1. HealthCheck succeeds and reads sanitized settings.
	res, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "c1", PluginID: "org.dspanel.sample", Version: "1.0.0", Digest: "v1",
		SiteID: "site-1", Scope: "site", Operation: "healthCheck", WasmBytes: wasm,
		ManifestCaps: []string{"settings.read", "kv.own"},
		GrantedCaps:  []string{"settings.read", "kv.own"},
		ScenarioCaps: []string{"settings.read", "kv.own"},
		Settings:     map[string]any{"regionMode": "mapped"},
		KV:           kv,
	})
	if err != nil {
		t.Fatalf("healthCheck failed: %v", err)
	}
	var lc sdkv1.LifecycleResult
	if json.Unmarshal(res.Raw, &lc) != nil || !lc.OK {
		t.Fatalf("unexpected healthCheck result: %s", res.Raw)
	}

	// 2. Sync hook order.beforeCreate allows normal orders and blocks BLOCKED SKU.
	allowRes, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "c2", PluginID: "org.dspanel.sample", Version: "1.0.0", Digest: "v1",
		Operation: "beforeOrder", Payload: map[string]any{"sku": "VM-STD"}, WasmBytes: wasm,
		ManifestCaps: []string{"settings.read"}, GrantedCaps: []string{"settings.read"},
		ScenarioCaps: []string{"settings.read"}, IsSyncHook: true,
	})
	if err != nil {
		t.Fatalf("beforeOrder allow failed: %v", err)
	}
	var vr sdkv1.ValidationResult
	if json.Unmarshal(allowRes.Raw, &vr) != nil || !vr.Allow {
		t.Fatalf("expected allow=true, got %s", allowRes.Raw)
	}
	blockRes, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "c3", PluginID: "org.dspanel.sample", Version: "1.0.0", Digest: "v1",
		Operation: "beforeOrder", Payload: map[string]any{"sku": "BLOCKED-SKU"}, WasmBytes: wasm,
		ManifestCaps: []string{"settings.read"}, GrantedCaps: []string{"settings.read"},
		ScenarioCaps: []string{"settings.read"}, IsSyncHook: true,
	})
	if err != nil {
		t.Fatalf("beforeOrder block failed: %v", err)
	}
	if json.Unmarshal(blockRes.Raw, &vr) != nil || vr.Allow || vr.ReasonCode != "policy_blocked" {
		t.Fatalf("expected policy_blocked, got %s", blockRes.Raw)
	}

	// 3. Async event handler writes to isolated plugin KV namespace.
	evRes, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "c4", PluginID: "org.dspanel.sample", Version: "1.0.0", Digest: "v1",
		Operation: "onOrderPaid", Payload: map[string]any{"orderNo": "DS1"}, WasmBytes: wasm,
		ManifestCaps: []string{"kv.own"}, GrantedCaps: []string{"kv.own"},
		ScenarioCaps: []string{"kv.own"}, KV: kv,
	})
	if err != nil || string(evRes.Raw) != `{"ok":true,"status":"healthy"}` {
		t.Fatalf("onOrderPaid event failed: %v %s", err, evRes.Raw)
	}
	got, found, _ := kv.Get(ctx, "org.dspanel.sample", "last_order_event")
	if !found || string(got) != "processed" {
		t.Fatalf("plugin KV write missing: found=%v val=%q", found, got)
	}

	// 4. Sync hook attempting kv.put is DENIED even if kv.own was granted!
	hookWriteRes, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "c5", PluginID: "org.dspanel.sample", Version: "1.0.0", Digest: "v1",
		Operation: "onOrderPaid", WasmBytes: wasm,
		ManifestCaps: []string{"kv.own"}, GrantedCaps: []string{"kv.own"},
		ScenarioCaps: []string{"kv.own"}, IsSyncHook: true, KV: kv,
	})
	if err != nil || len(hookWriteRes.Denials) == 0 {
		t.Fatalf("sync hook write was not denied: %+v %v", hookWriteRes, err)
	}
}

func TestSandboxResourceLimitsAndIsolation(t *testing.T) {
	limits := extensions.DefaultSandboxLimits()
	limits.HookTimeout = 80 * time.Millisecond
	limits.MaxKVBytes = 1024
	limits.CircuitThreshold = 3
	sb := extensions.NewSandbox(limits)
	defer sb.Close(t.Context())
	ctx := t.Context()

	// 1. CPU infinite loop is killed by deadline.
	_, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "loop", PluginID: "org.dspanel.loop", Version: "1.0.0", Digest: "loop",
		Operation: "beforeOrder", WasmBytes: samples.BuildFaultWasm("loop"),
		IsSyncHook: true, Timeout: 80 * time.Millisecond,
	})
	if !errors.Is(err, extensions.ErrTimeout) {
		t.Fatalf("expected ErrTimeout on infinite loop, got %v", err)
	}

	// 2. Memory limit (> 32 MiB / 512 pages) rejected at instantiation.
	if _, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "oom", PluginID: "org.dspanel.oom", Version: "1.0.0", Digest: "oom",
		Operation: "healthCheck", WasmBytes: samples.BuildFaultWasm("oom"),
	}); err == nil {
		t.Fatal("module exceeding 32 MiB memory limit succeeded")
	}

	// 3. WASI import rejected (no WASI exposed).
	if _, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "wasi", PluginID: "org.dspanel.wasi", Version: "1.0.0", Digest: "wasi",
		Operation: "healthCheck", WasmBytes: samples.BuildFaultWasm("wasi"),
	}); err == nil {
		t.Fatal("module requesting WASI instantiated")
	}

	// 4. Oversized response (> 256 KiB) rejected.
	if _, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "big", PluginID: "org.dspanel.bigresp", Version: "1.0.0", Digest: "big",
		Operation: "healthCheck", WasmBytes: samples.BuildFaultWasm("bigresp"),
	}); !errors.Is(err, extensions.ErrResponseTooLarge) {
		t.Fatalf("expected ErrResponseTooLarge, got %v", err)
	}

	// 5. Unauthorized capability calls denied and logged.
	unauthRes, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "unauth", PluginID: "org.dspanel.unauth", Version: "1.0.0", Digest: "unauth",
		Operation: "healthCheck", WasmBytes: samples.BuildFaultWasm("unauth"),
		ManifestCaps: []string{"settings.read"}, GrantedCaps: []string{"settings.read"},
		ScenarioCaps: []string{"settings.read"},
	})
	if err != nil || len(unauthRes.Denials) < 2 {
		t.Fatalf("expected unauthorized denials recorded, got %+v %v", unauthRes, err)
	}

	// 6. Host call flood rejected.
	if _, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "flood", PluginID: "org.dspanel.flood", Version: "1.0.0", Digest: "flood",
		Operation: "healthCheck", WasmBytes: samples.BuildFaultWasm("flood"),
		ManifestCaps: []string{"settings.read"}, GrantedCaps: []string{"settings.read"},
		ScenarioCaps: []string{"settings.read"},
	}); !errors.Is(err, extensions.ErrHostCallLimit) {
		t.Fatalf("expected ErrHostCallLimit, got %v", err)
	}

	// 7. KV quota exceeded rejected.
	kv := newMemKV()
	if _, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "kv", PluginID: "org.dspanel.kvflood", Version: "1.0.0", Digest: "kv",
		Operation: "onOrderPaid", WasmBytes: samples.BuildFaultWasm("kvflood"),
		ManifestCaps: []string{"kv.own"}, GrantedCaps: []string{"kv.own"},
		ScenarioCaps: []string{"kv.own"}, KV: kv,
	}); !errors.Is(err, extensions.ErrKVQuotaExceeded) {
		t.Fatalf("expected ErrKVQuotaExceeded, got %v", err)
	}

	// 8. Consecutive traps open the circuit breaker!
	crashWasm := samples.BuildFaultWasm("crash")
	for range 3 {
		_, _ = sb.Invoke(ctx, extensions.InvokeRequest{
			CallID: "crash", PluginID: "org.dspanel.crash", Version: "1.0.0", Digest: "crash",
			Operation: "beforeOrder", WasmBytes: crashWasm, IsSyncHook: true,
		})
	}
	if _, err := sb.Invoke(ctx, extensions.InvokeRequest{
		CallID: "crash4", PluginID: "org.dspanel.crash", Version: "1.0.0", Digest: "crash",
		Operation: "beforeOrder", WasmBytes: crashWasm, IsSyncHook: true,
	}); !errors.Is(err, extensions.ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen after consecutive failures, got %v", err)
	}

	// 9. Per-plugin concurrency limit (max 2) rejects 3rd simultaneous call!
	loopWasm := samples.BuildFaultWasm("loop")
	wg := sync.WaitGroup{}
	errCh := make(chan error, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := sb.Invoke(ctx, extensions.InvokeRequest{
				CallID: "conc", PluginID: "org.dspanel.conc", Version: "1.0.0", Digest: "conc",
				Operation: "healthCheck", WasmBytes: loopWasm, Timeout: 120 * time.Millisecond,
			})
			errCh <- e
		}()
	}
	wg.Wait()
	close(errCh)
	gotConcErr := false
	for e := range errCh {
		if errors.Is(e, extensions.ErrConcurrencyLimit) {
			gotConcErr = true
		}
	}
	if !gotConcErr {
		t.Fatal("expected at least one ErrConcurrencyLimit under 3 concurrent calls with max=2")
	}
}
