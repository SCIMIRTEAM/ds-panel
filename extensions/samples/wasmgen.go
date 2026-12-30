// Package samples deterministically generates pure WebAssembly 1.0 MVP sample
// modules and signed offline plugin archives for testing and demonstration.
//
// WARNING: Signing keys in this package are strictly TEST-ONLY fixtures and
// are NEVER installed into production trusted_keys.
package samples

import "bytes"

// Minimal pure-Go WebAssembly 1.0 binary encoder (zero WASI, zero CGO).
type wasmModule struct {
	types      [][]byte
	imports    [][]byte
	funcTypes  []uint32
	memMin     uint32
	memMax     uint32
	hasMemMax  bool
	globals    [][]byte
	exports    [][]byte
	bodies     [][]byte
	dataOffset uint32
	dataBuf    bytes.Buffer
}

func newWasmModule(memMin uint32) *wasmModule {
	return &wasmModule{memMin: memMin, dataOffset: 1024}
}

func uleb(v uint32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			return out
		}
	}
}

func sleb(v int32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		done := (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0)
		if !done {
			b |= 0x80
		}
		out = append(out, b)
		if done {
			return out
		}
	}
}

func sleb64(v int64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		done := (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0)
		if !done {
			b |= 0x80
		}
		out = append(out, b)
		if done {
			return out
		}
	}
}

func encodeStr(s string) []byte {
	out := uleb(uint32(len(s)))
	return append(out, []byte(s)...)
}

func (m *wasmModule) addType(params, results []byte) uint32 {
	var b bytes.Buffer
	b.WriteByte(0x60)
	b.Write(uleb(uint32(len(params))))
	b.Write(params)
	b.Write(uleb(uint32(len(results))))
	b.Write(results)
	m.types = append(m.types, b.Bytes())
	return uint32(len(m.types) - 1)
}

func (m *wasmModule) addImportFunc(mod, name string, typeIdx uint32) uint32 {
	var b bytes.Buffer
	b.Write(encodeStr(mod))
	b.Write(encodeStr(name))
	b.WriteByte(0x00) // func import
	b.Write(uleb(typeIdx))
	m.imports = append(m.imports, b.Bytes())
	return uint32(len(m.imports) - 1)
}

func (m *wasmModule) addGlobalI32Mut(init int32) uint32 {
	var b bytes.Buffer
	b.WriteByte(0x7f) // i32
	b.WriteByte(0x01) // mut
	b.WriteByte(0x41) // i32.const
	b.Write(sleb(init))
	b.WriteByte(0x0b) // end
	m.globals = append(m.globals, b.Bytes())
	return uint32(len(m.globals) - 1)
}

func (m *wasmModule) addData(s string) (ptr, length uint32) {
	ptr = m.dataOffset + uint32(m.dataBuf.Len())
	length = uint32(len(s))
	m.dataBuf.WriteString(s)
	return ptr, length
}

func (m *wasmModule) addFunc(typeIdx uint32, locals []byte, body []byte) uint32 {
	idx := uint32(len(m.imports) + len(m.funcTypes))
	m.funcTypes = append(m.funcTypes, typeIdx)
	var fb bytes.Buffer
	fb.Write(locals)
	fb.Write(body)
	fb.WriteByte(0x0b) // end
	raw := fb.Bytes()
	var sized bytes.Buffer
	sized.Write(uleb(uint32(len(raw))))
	sized.Write(raw)
	m.bodies = append(m.bodies, sized.Bytes())
	return idx
}

func (m *wasmModule) addExport(name string, kind byte, idx uint32) {
	var b bytes.Buffer
	b.Write(encodeStr(name))
	b.WriteByte(kind)
	b.Write(uleb(idx))
	m.exports = append(m.exports, b.Bytes())
}

func section(id byte, payload []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(id)
	b.Write(uleb(uint32(len(payload))))
	b.Write(payload)
	return b.Bytes()
}

func vecSection(id byte, items [][]byte) []byte {
	if len(items) == 0 {
		return nil
	}
	var payload bytes.Buffer
	payload.Write(uleb(uint32(len(items))))
	for _, it := range items {
		payload.Write(it)
	}
	return section(id, payload.Bytes())
}

func (m *wasmModule) bytes() []byte {
	var out bytes.Buffer
	out.Write([]byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00})
	out.Write(vecSection(1, m.types))
	out.Write(vecSection(2, m.imports))
	if len(m.funcTypes) > 0 {
		var p bytes.Buffer
		p.Write(uleb(uint32(len(m.funcTypes))))
		for _, t := range m.funcTypes {
			p.Write(uleb(t))
		}
		out.Write(section(3, p.Bytes()))
	}
	{
		var p bytes.Buffer
		p.Write(uleb(1))
		if m.hasMemMax {
			p.WriteByte(0x01)
			p.Write(uleb(m.memMin))
			p.Write(uleb(m.memMax))
		} else {
			p.WriteByte(0x00)
			p.Write(uleb(m.memMin))
		}
		out.Write(section(5, p.Bytes()))
	}
	out.Write(vecSection(6, m.globals))
	out.Write(vecSection(7, m.exports))
	out.Write(vecSection(10, m.bodies))
	if m.dataBuf.Len() > 0 {
		var seg bytes.Buffer
		seg.WriteByte(0x00) // active memory 0
		seg.WriteByte(0x41) // i32.const
		seg.Write(sleb(int32(m.dataOffset)))
		seg.WriteByte(0x0b) // end
		seg.Write(uleb(uint32(m.dataBuf.Len())))
		seg.Write(m.dataBuf.Bytes())
		out.Write(vecSection(11, [][]byte{seg.Bytes()}))
	}
	return out.Bytes()
}

const (
	tI32 = 0x7f
	tI64 = 0x7e
)

// emitAllocFunc emits bump allocator: alloc(size i32) -> i32 using global 0.
func emitAllocFunc(m *wasmModule) uint32 {
	t := m.addType([]byte{tI32}, []byte{tI32})
	// local 1 = old heap ptr
	locals := []byte{1, 1, tI32}
	var b bytes.Buffer
	// local.set 1 (global.get 0)
	b.Write([]byte{0x23, 0x00, 0x21, 0x01})
	// global.set 0 (i32.add (local.get 1) (local.get 0))
	b.Write([]byte{0x20, 0x01, 0x20, 0x00, 0x6a, 0x24, 0x00})
	// return local.get 1
	b.Write([]byte{0x20, 0x01})
	return m.addFunc(t, locals, b.Bytes())
}

// emitStrEq emits str_eq(p1, l1, p2, l2 i32) -> i32 (1 if equal, 0 else).
func emitStrEq(m *wasmModule) uint32 {
	t := m.addType([]byte{tI32, tI32, tI32, tI32}, []byte{tI32})
	// local 4 = i (i32)
	locals := []byte{1, 1, tI32}
	var b bytes.Buffer
	// if l1 != l2 return 0
	b.Write([]byte{0x20, 0x01, 0x20, 0x03, 0x47, 0x04, 0x40, 0x41, 0x00, 0x0f, 0x0b})
	// block $done { loop $next {
	b.Write([]byte{0x02, 0x40, 0x03, 0x40})
	//   if i >= l1 br $done (depth 1)
	b.Write([]byte{0x20, 0x04, 0x20, 0x01, 0x4f, 0x0d, 0x01})
	//   if load8_u(p1+i) != load8_u(p2+i) return 0
	b.Write([]byte{0x20, 0x00, 0x20, 0x04, 0x6a, 0x2d, 0x00, 0x00})
	b.Write([]byte{0x20, 0x02, 0x20, 0x04, 0x6a, 0x2d, 0x00, 0x00})
	b.Write([]byte{0x47, 0x04, 0x40, 0x41, 0x00, 0x0f, 0x0b})
	//   i = i + 1; br $next (depth 0)
	b.Write([]byte{0x20, 0x04, 0x41, 0x01, 0x6a, 0x21, 0x04, 0x0c, 0x00})
	// } } return 1
	b.Write([]byte{0x0b, 0x0b, 0x41, 0x01})
	return m.addFunc(t, locals, b.Bytes())
}

// emitContains emits contains(hayPtr, hayLen, ndlPtr, ndlLen i32) -> i32.
func emitContains(m *wasmModule) uint32 {
	t := m.addType([]byte{tI32, tI32, tI32, tI32}, []byte{tI32})
	// locals: 4=i, 5=j, 6=limit
	locals := []byte{1, 3, tI32}
	var b bytes.Buffer
	// if ndlLen > hayLen return 0
	b.Write([]byte{0x20, 0x03, 0x20, 0x01, 0x4b, 0x04, 0x40, 0x41, 0x00, 0x0f, 0x0b})
	// limit = hayLen - ndlLen
	b.Write([]byte{0x20, 0x01, 0x20, 0x03, 0x6b, 0x21, 0x06})
	// block $outer_done { loop $outer {
	b.Write([]byte{0x02, 0x40, 0x03, 0x40})
	//   if i > limit br $outer_done
	b.Write([]byte{0x20, 0x04, 0x20, 0x06, 0x4b, 0x0d, 0x01})
	//   j = 0
	b.Write([]byte{0x41, 0x00, 0x21, 0x05})
	//   block $mismatch { loop $inner {
	b.Write([]byte{0x02, 0x40, 0x03, 0x40})
	//     if j >= ndlLen return 1
	b.Write([]byte{0x20, 0x05, 0x20, 0x03, 0x4f, 0x04, 0x40, 0x41, 0x01, 0x0f, 0x0b})
	//     if load8_u(hayPtr+i+j) != load8_u(ndlPtr+j) br $mismatch (depth 1)
	b.Write([]byte{0x20, 0x00, 0x20, 0x04, 0x6a, 0x20, 0x05, 0x6a, 0x2d, 0x00, 0x00})
	b.Write([]byte{0x20, 0x02, 0x20, 0x05, 0x6a, 0x2d, 0x00, 0x00})
	b.Write([]byte{0x47, 0x0d, 0x01})
	//     j = j + 1; br $inner
	b.Write([]byte{0x20, 0x05, 0x41, 0x01, 0x6a, 0x21, 0x05, 0x0c, 0x00})
	//   } }
	b.Write([]byte{0x0b, 0x0b})
	//   i = i + 1; br $outer
	b.Write([]byte{0x20, 0x04, 0x41, 0x01, 0x6a, 0x21, 0x04, 0x0c, 0x00})
	// } } return 0
	b.Write([]byte{0x0b, 0x0b, 0x41, 0x00})
	return m.addFunc(t, locals, b.Bytes())
}

func emitReturnPacked(b *bytes.Buffer, ptr, length uint32) {
	packed := (int64(ptr) << 32) | int64(length)
	b.WriteByte(0x42) // i64.const
	b.Write(sleb64(packed))
	b.WriteByte(0x0f) // return
}

func emitConstI32(b *bytes.Buffer, v uint32) {
	b.WriteByte(0x41)
	b.Write(sleb(int32(v)))
}

func emitOpMatchReturn(b *bytes.Buffer, strEqIdx uint32, opPtr, opLen, respPtr, respLen uint32) {
	// if str_eq(local0, local1, opPtr, opLen) { return packed }
	b.Write([]byte{0x20, 0x00, 0x20, 0x01})
	emitConstI32(b, opPtr)
	emitConstI32(b, opLen)
	b.WriteByte(0x10)
	b.Write(uleb(strEqIdx))
	b.Write([]byte{0x04, 0x40}) // if
	emitReturnPacked(b, respPtr, respLen)
	b.WriteByte(0x0b) // end
}

// BuildSampleWasm builds the deterministic full-featured sample plugin Wasm.
// behavior: "v1" | "v2" | "v2_fail" | "rest"
func BuildSampleWasm(behavior string) []byte {
	m := newWasmModule(1)
	hostType := m.addType([]byte{tI32, tI32, tI32, tI32, tI32, tI32}, []byte{tI32})
	hostCallIdx := m.addImportFunc("env", "host_call", hostType)
	m.addGlobalI32Mut(16384)
	allocIdx := emitAllocFunc(m)
	strEqIdx := emitStrEq(m)
	containsIdx := emitContains(m)

	// Static strings in linear memory.
	opValidateP, opValidateL := m.addData("validateSettings")
	opHealthP, opHealthL := m.addData("healthCheck")
	opEnableP, opEnableL := m.addData("onEnable")
	opDisableP, opDisableL := m.addData("onDisable")
	opMigrateP, opMigrateL := m.addData("migrateSettings")
	opBeforeOrderP, opBeforeOrderL := m.addData("beforeOrder")
	opBeforeTermP, opBeforeTermL := m.addData("beforeTerminate")
	opDecCatP, opDecCatL := m.addData("decorateCatalog")
	opDecSvcP, opDecSvcL := m.addData("decorateService")
	opEventP, opEventL := m.addData("onOrderPaid")
	opRestEvP, opRestEvL := m.addData("onServiceProvisioned")

	hostSettingsP, hostSettingsL := m.addData("settings.read")
	hostKVPutP, hostKVPutL := m.addData("kv.put")
	emptyObjP, emptyObjL := m.addData(`{}`)
	kvPutReqP, kvPutReqL := m.addData(`{"key":"last_order_event","value":"processed"}`)
	kvDirtyP, kvDirtyL := m.addData(`{"key":"dirty_upgrade","value":"corrupted"}`)
	needleBlockP, needleBlockL := m.addData(`BLOCKED`)
	needleFailEvP, needleFailEvL := m.addData(`FORCE_EVENT_FAIL`)

	respOKP, respOKL := m.addData(`{"ok":true,"status":"healthy"}`)
	respAllowP, respAllowL := m.addData(`{"allow":true}`)
	respDenyOrderP, respDenyOrderL := m.addData(`{"allow":false,"reasonCode":"policy_blocked","message":"商品被示例合规插件拦截"}`)
	respDecCatP, respDecCatL := m.addData(`{"tags":[{"label":"官方验证","icon":"check"}]}`)
	respDecSvcP, respDecSvcL := m.addData(`{"tags":[{"label":"扩展已接入","icon":"layers"}]}`)
	respKVErrP, respKVErrL := m.addData(`{"ok":false,"error":"kv_put_failed"}`)
	respEvFailP, respEvFailL := m.addData(`{"ok":false,"error":"forced_event_failure"}`)
	respMigOKP, respMigOKL := m.addData(`{"ok":true,"values":{"regionMode":"mapped","timeoutSeconds":10,"syncMinutes":15,"featureFlag":true}}`)
	respMigFailP, respMigFailL := m.addData(`{"ok":false,"error":"migration_rejected"}`)

	invokeType := m.addType([]byte{tI32, tI32, tI32, tI32}, []byte{tI64})
	locals := []byte{1, 1, tI32} // local 4 = host call rc
	var b bytes.Buffer

	// healthCheck -> calls settings.read (best effort) and returns healthy.
	b.Write([]byte{0x20, 0x00, 0x20, 0x01})
	emitConstI32(&b, opHealthP)
	emitConstI32(&b, opHealthL)
	b.WriteByte(0x10)
	b.Write(uleb(strEqIdx))
	b.Write([]byte{0x04, 0x40})
	emitConstI32(&b, hostSettingsP)
	emitConstI32(&b, hostSettingsL)
	emitConstI32(&b, emptyObjP)
	emitConstI32(&b, emptyObjL)
	emitConstI32(&b, 8192)
	emitConstI32(&b, 4096)
	b.WriteByte(0x10)
	b.Write(uleb(hostCallIdx))
	b.WriteByte(0x1a) // drop
	emitReturnPacked(&b, respOKP, respOKL)
	b.WriteByte(0x0b)

	catalogOp, catalogLen := m.addData("listCatalog")
	catalogResult, resultLen := m.addData(`{"items":[{"remoteSku":"example-1","group":"通用型","name":"示例计算","cpu":2,"memoryMB":2048,"diskGB":40,"bandwidthMbps":20,"ipCount":1,"region":"一区","costs":{"month":"1200"},"stock":-1,"available":true,"systems":["标准系统"]}]}`)
	emitOpMatchReturn(&b, strEqIdx, catalogOp, catalogLen, catalogResult, resultLen)

	// validateSettings, onEnable, onDisable
	emitOpMatchReturn(&b, strEqIdx, opValidateP, opValidateL, respOKP, respOKL)
	emitOpMatchReturn(&b, strEqIdx, opEnableP, opEnableL, respOKP, respOKL)
	emitOpMatchReturn(&b, strEqIdx, opDisableP, opDisableL, respOKP, respOKL)

	// migrateSettings
	b.Write([]byte{0x20, 0x00, 0x20, 0x01})
	emitConstI32(&b, opMigrateP)
	emitConstI32(&b, opMigrateL)
	b.WriteByte(0x10)
	b.Write(uleb(strEqIdx))
	b.Write([]byte{0x04, 0x40})
	if behavior == "v2_fail" {
		// Mutate KV then fail migration to prove host restores KV backup on rollback!
		emitConstI32(&b, hostKVPutP)
		emitConstI32(&b, hostKVPutL)
		emitConstI32(&b, kvDirtyP)
		emitConstI32(&b, kvDirtyL)
		emitConstI32(&b, 8192)
		emitConstI32(&b, 1024)
		b.WriteByte(0x10)
		b.Write(uleb(hostCallIdx))
		b.WriteByte(0x1a)
		emitReturnPacked(&b, respMigFailP, respMigFailL)
	} else {
		emitReturnPacked(&b, respMigOKP, respMigOKL)
	}
	b.WriteByte(0x0b)

	// beforeOrder -> blocks if payload contains "BLOCKED"
	b.Write([]byte{0x20, 0x00, 0x20, 0x01})
	emitConstI32(&b, opBeforeOrderP)
	emitConstI32(&b, opBeforeOrderL)
	b.WriteByte(0x10)
	b.Write(uleb(strEqIdx))
	b.Write([]byte{0x04, 0x40})
	b.Write([]byte{0x20, 0x02, 0x20, 0x03})
	emitConstI32(&b, needleBlockP)
	emitConstI32(&b, needleBlockL)
	b.WriteByte(0x10)
	b.Write(uleb(containsIdx))
	b.Write([]byte{0x04, 0x40})
	emitReturnPacked(&b, respDenyOrderP, respDenyOrderL)
	b.WriteByte(0x0b)
	emitReturnPacked(&b, respAllowP, respAllowL)
	b.WriteByte(0x0b)

	// beforeTerminate
	emitOpMatchReturn(&b, strEqIdx, opBeforeTermP, opBeforeTermL, respAllowP, respAllowL)
	// decorateCatalog & decorateService
	emitOpMatchReturn(&b, strEqIdx, opDecCatP, opDecCatL, respDecCatP, respDecCatL)
	emitOpMatchReturn(&b, strEqIdx, opDecSvcP, opDecSvcL, respDecSvcP, respDecSvcL)

	// onOrderPaid -> if payload contains FORCE_EVENT_FAIL return ok:false, else call kv.put
	b.Write([]byte{0x20, 0x00, 0x20, 0x01})
	emitConstI32(&b, opEventP)
	emitConstI32(&b, opEventL)
	b.WriteByte(0x10)
	b.Write(uleb(strEqIdx))
	b.Write([]byte{0x04, 0x40})
	b.Write([]byte{0x20, 0x02, 0x20, 0x03})
	emitConstI32(&b, needleFailEvP)
	emitConstI32(&b, needleFailEvL)
	b.WriteByte(0x10)
	b.Write(uleb(containsIdx))
	b.Write([]byte{0x04, 0x40})
	emitReturnPacked(&b, respEvFailP, respEvFailL)
	b.WriteByte(0x0b)
	emitConstI32(&b, hostKVPutP)
	emitConstI32(&b, hostKVPutL)
	emitConstI32(&b, kvPutReqP)
	emitConstI32(&b, kvPutReqL)
	emitConstI32(&b, 8192)
	emitConstI32(&b, 1024)
	b.WriteByte(0x10)
	b.Write(uleb(hostCallIdx))
	b.Write([]byte{0x21, 0x04})                   // local.set 4
	b.Write([]byte{0x20, 0x04, 0x41, 0x00, 0x48}) // i32.lt_s 0
	b.Write([]byte{0x04, 0x40})
	emitReturnPacked(&b, respKVErrP, respKVErrL)
	b.WriteByte(0x0b)
	emitReturnPacked(&b, respOKP, respOKL)
	b.WriteByte(0x0b)

	// onServiceProvisioned (PLAN Section 13 rest sample)
	emitOpMatchReturn(&b, strEqIdx, opRestEvP, opRestEvL, respOKP, respOKL)

	// Fallback
	emitReturnPacked(&b, respOKP, respOKL)

	invokeIdx := m.addFunc(invokeType, locals, b.Bytes())
	m.addExport("memory", 0x02, 0)
	m.addExport("alloc", 0x00, allocIdx)
	m.addExport("invoke", 0x00, invokeIdx)
	return m.bytes()
}

// BuildFaultWasm builds deterministic Wasm modules exercising every sandbox
// boundary: "loop", "oom", "bigresp", "flood", "unauth", "wasi", "crash", "kvflood".
func BuildFaultWasm(kind string) []byte {
	switch kind {
	case "oom":
		// Declare 600 initial pages (37.5 MiB > 32 MiB host limit!).
		m := newWasmModule(600)
		m.addGlobalI32Mut(16384)
		allocIdx := emitAllocFunc(m)
		invokeType := m.addType([]byte{tI32, tI32, tI32, tI32}, []byte{tI64})
		p, l := m.addData(`{"ok":true}`)
		var b bytes.Buffer
		emitReturnPacked(&b, p, l)
		invokeIdx := m.addFunc(invokeType, []byte{0}, b.Bytes())
		m.addExport("memory", 0x02, 0)
		m.addExport("alloc", 0x00, allocIdx)
		m.addExport("invoke", 0x00, invokeIdx)
		return m.bytes()

	case "wasi":
		// Attempts to import wasi_snapshot_preview1.fd_write -> refused by host!
		m := newWasmModule(1)
		wasiType := m.addType([]byte{tI32, tI32, tI32, tI32}, []byte{tI32})
		m.addImportFunc("wasi_snapshot_preview1", "fd_write", wasiType)
		m.addGlobalI32Mut(16384)
		allocIdx := emitAllocFunc(m)
		invokeType := m.addType([]byte{tI32, tI32, tI32, tI32}, []byte{tI64})
		p, l := m.addData(`{"ok":true}`)
		var b bytes.Buffer
		emitReturnPacked(&b, p, l)
		invokeIdx := m.addFunc(invokeType, []byte{0}, b.Bytes())
		m.addExport("memory", 0x02, 0)
		m.addExport("alloc", 0x00, allocIdx)
		m.addExport("invoke", 0x00, invokeIdx)
		return m.bytes()
	}

	m := newWasmModule(1)
	hostType := m.addType([]byte{tI32, tI32, tI32, tI32, tI32, tI32}, []byte{tI32})
	hostCallIdx := m.addImportFunc("env", "host_call", hostType)
	m.addGlobalI32Mut(16384)
	allocIdx := emitAllocFunc(m)
	invokeType := m.addType([]byte{tI32, tI32, tI32, tI32}, []byte{tI64})

	var b bytes.Buffer
	locals := []byte{0}

	switch kind {
	case "loop":
		// Real Wasm infinite loop killed by wazero WithCloseOnContextDone.
		b.Write([]byte{0x03, 0x40, 0x0c, 0x00, 0x0b})
		b.WriteByte(0x42)
		b.Write(sleb64(0))

	case "crash":
		b.WriteByte(0x00) // unreachable trap

	case "bigresp":
		// Returns length 300000 (> 256 KiB MaxResponseBytes).
		p, _ := m.addData(`{"ok":true}`)
		emitReturnPacked(&b, p, 300000)

	case "unauth":
		// Calls host_call("http.request", "{}") AND host_call("kv.put", ...) without grant.
		opHTTPP, opHTTPL := m.addData("http.request")
		opKVP, opKVL := m.addData("kv.put")
		reqP, reqL := m.addData(`{"key":"k","value":"v"}`)
		respDeniedP, respDeniedL := m.addData(`{"ok":false,"error":"capability_denied"}`)
		respOKP, respOKL := m.addData(`{"ok":true}`)
		locals = []byte{1, 1, tI32}
		emitConstI32(&b, opHTTPP)
		emitConstI32(&b, opHTTPL)
		emitConstI32(&b, reqP)
		emitConstI32(&b, reqL)
		emitConstI32(&b, 8192)
		emitConstI32(&b, 1024)
		b.WriteByte(0x10)
		b.Write(uleb(hostCallIdx))
		b.Write([]byte{0x21, 0x04})
		emitConstI32(&b, opKVP)
		emitConstI32(&b, opKVL)
		emitConstI32(&b, reqP)
		emitConstI32(&b, reqL)
		emitConstI32(&b, 8192)
		emitConstI32(&b, 1024)
		b.WriteByte(0x10)
		b.Write(uleb(hostCallIdx))
		b.Write([]byte{0x41, 0x00, 0x48, 0x04, 0x40}) // if rc < 0
		emitReturnPacked(&b, respDeniedP, respDeniedL)
		b.WriteByte(0x0b)
		emitReturnPacked(&b, respOKP, respOKL)

	case "flood":
		// Calls host_call("settings.read", "{}") 50 times -> exceeds MaxHostCalls (32).
		opP, opL := m.addData("settings.read")
		reqP, reqL := m.addData(`{}`)
		respP, respL := m.addData(`{"ok":true}`)
		locals = []byte{1, 1, tI32}
		b.Write([]byte{0x02, 0x40, 0x03, 0x40})
		b.Write([]byte{0x20, 0x04, 0x41, 50, 0x4f, 0x0d, 0x01}) // if i >= 50 break
		emitConstI32(&b, opP)
		emitConstI32(&b, opL)
		emitConstI32(&b, reqP)
		emitConstI32(&b, reqL)
		emitConstI32(&b, 8192)
		emitConstI32(&b, 1024)
		b.WriteByte(0x10)
		b.Write(uleb(hostCallIdx))
		b.WriteByte(0x1a)
		b.Write([]byte{0x20, 0x04, 0x41, 0x01, 0x6a, 0x21, 0x04, 0x0c, 0x00})
		b.Write([]byte{0x0b, 0x0b})
		emitReturnPacked(&b, respP, respL)

	case "kvflood":
		// Writes a large value into kv.put to trip MaxKVBytes.
		opP, opL := m.addData("kv.put")
		big := make([]byte, 2048)
		for i := range big {
			big[i] = 'a'
		}
		reqP, reqL := m.addData(`{"key":"big","value":"` + string(big) + `"}`)
		respP, respL := m.addData(`{"ok":true}`)
		emitConstI32(&b, opP)
		emitConstI32(&b, opL)
		emitConstI32(&b, reqP)
		emitConstI32(&b, reqL)
		emitConstI32(&b, 8192)
		emitConstI32(&b, 1024)
		b.WriteByte(0x10)
		b.Write(uleb(hostCallIdx))
		b.WriteByte(0x1a)
		emitReturnPacked(&b, respP, respL)
	}

	invokeIdx := m.addFunc(invokeType, locals, b.Bytes())
	m.addExport("memory", 0x02, 0)
	m.addExport("alloc", 0x00, allocIdx)
	m.addExport("invoke", 0x00, invokeIdx)
	return m.bytes()
}
