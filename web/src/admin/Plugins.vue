<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import Market from './Market.vue'
import ThemePreview from './ThemePreview.vue'
import PluginSlots from '../ui/PluginSlots.vue'
import { announceAppearance } from '../themes/appearance'
import { validateTheme, type Theme } from '../themes/validate'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Reauth from '../portal/Reauth.vue'
import { ApiError, api, message, session } from '../portal/api'
import { localDate } from '../portal/commerce'

type TrustKey = {
  id: string; keyId: string; publisher: string; publicKey: string
  status: 'active' | 'revoked'; isTestKey: boolean; note?: string; createdAt: string; revokedAt?: string
}
type Endpoint = { id: string; name: string; baseUrl: string; status: 'enabled' | 'disabled'; createdAt: string }
type SchemaProp = {
  $ref?: string; title?: string; description?: string
  type?: string; enum?: string[]; const?: unknown; default?: unknown
  minimum?: number; maximum?: number; minLength?: number; maxLength?: number
  'x-secret'?: boolean; 'x-ui'?: { widget?: string; label?: string; order?: number; group?: string }
}
type SettingsSchema = {
  $defs?: Record<string, SchemaProp>; definitions?: Record<string, SchemaProp>
  dependentRequired?: Record<string, string[]>; else?: { required?: string[] }
  properties?: Record<string, SchemaProp>; required?: string[]
  if?: { properties?: Record<string, { const?: unknown }> }; then?: { required?: string[] }
}
type PluginVersion = {
  revoked?: boolean
  version: string; digest: string; settingsSchema?: SettingsSchema; settingsVersion: number
  keyId?: string; signatureVerified: boolean; packageSize: number; installedAt: string; grants: string[]
  manifest: {
    id: string; name: string; version: string; api: string; core: string; kind: string
    entry: string; publisher: string; license: string; capabilities: string[]
    hooks: { name: string; handler: string; priority: number }[]
    events: { type: string; handler: string }[]
    slots: { slot: string; view: string }[]
    dependencies: Record<string, string>
  }
}
type SettingsRev = {
  revision: number; schemaVersion: number; values: Record<string, unknown>
  secrets: Record<string, { configured: boolean; rotatedAt?: string }>; createdAt: string
}
type Invocation = {
  id: string; callId: string; version: string; operation: string; outcome: string
  errorCode?: string; safeMessage?: string; durationMs: number; occurredAt: string
}
type PluginItem = {
  themeAreas?: string[]
  pluginId: string; name: string; kind: string; publisher: string; license: string
  activeVersion?: string; state: string; inFlight: number; consecutiveFailures: number
  circuitOpenUntil?: string; lastError?: string; lastErrorAt?: string; lastDurationMs: number
  version: number; updatedAt: string; versions: PluginVersion[]
  settings?: SettingsRev; settingsHistory?: SettingsRev[]; invocations?: Invocation[]
}
type EventDelivery = {
  eventId: string; pluginId: string; type: string; handler: string; aggregateId: string
  sequence: number; traceId: string; state: string; attempts: number; nextRunAt: string
  lastError?: string; lastDurationMs: number; occurredAt: string; confirmedAt?: string
}
type DiffItem = { field: string; secret?: boolean; changed: boolean; current?: unknown; next?: unknown }

const stateLabels: Record<string, string> = {
  installed: '已安装未启用', enabled: '已启用', draining: '排空中', disabled: '已停用', isolated: '已隔离',
}
const kindLabels: Record<string, string> = {
  upstream: '上游适配器', payment: '支付渠道', theme: '外观主题', extension: '通用扩展',
}
const deliveryLabels: Record<string, string> = {
  queued: '排队中', running: '投递中', done: '已完成', isolated: '已隔离',
}
const capLabels: Record<string, string> = {
  'upstream.lifecycle': '实例生命周期', 'http.request': '受限网络代理', 'credential.attach': '宿主凭据注入',
  'settings.read': '读取非敏感设置', 'kv.own': '私有 KV 存储', 'events.subscribe': '订阅异步事件',
  'ui.slot': '声明式界面插槽', 'payment.checkout': '发起收银', 'payment.verify': '回调核验', 'payment.refund': '发起退款',
}

function pluginBadge(state: string) {
  if (state === 'enabled') return 'normal' as const
  if (state === 'isolated') return 'terminated' as const
  if (state === 'draining') return 'checking' as const
  return 'suspended' as const
}
function deliveryBadge(state: string) {
  if (state === 'done') return 'normal' as const
  if (state === 'isolated') return 'terminated' as const
  if (state === 'running') return 'checking' as const
  return 'unpaid' as const
}

const tab = ref<'installed' | 'market' | 'updates' | 'trust' | 'events'>('installed')
const marketRevision = ref(0)
const preview = ref<Theme>()
const area = ref('both')
const plugins = ref<PluginItem[]>([])
const trustKeys = ref<TrustKey[]>([])
const endpoints = ref<Endpoint[]>([])
const deliveries = ref<EventDelivery[]>([])
const demoMode = ref(false)
const kindFilter = ref('')
const eventStateFilter = ref('')

const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

// Import sheet
const importOpen = ref(false)
const pkgBase64 = ref('')
const pkgFileName = ref('')
const envelopeText = ref('')

// Trust key & Endpoint sheet
const trustSheet = ref(false)
const trustForm = ref<'key' | 'endpoint'>('key')
const keyId = ref('')
const keyPublisher = ref('')
const keyPubBase64 = ref('')
const keyIsTest = ref(false)
const keyNote = ref('')
const epId = ref('')
const epName = ref('')
const epUrl = ref('')

// Plugin detail & management sheet
const detailOpen = ref(false)
const detailView = ref<'overview' | 'preview' | 'grants' | 'settings' | 'upgrade' | 'uninstall'>('overview')
const selected = ref<PluginItem>()
const targetVersion = ref('')
const selectedGrants = ref<string[]>([])
const formValues = ref<Record<string, unknown>>({})
const formSecrets = ref<Record<string, string>>({})
const expectedRev = ref(0)
const conflictDiff = ref<DiffItem[]>([])
const upgradeTarget = ref('')
const approveCaps = ref<string[]>([])
const requiredNewCaps = ref<string[]>([])
const purgeData = ref(false)
const testResult = ref('')

// Event replay sheet
const replayOpen = ref(false)
const replayTarget = ref<EventDelivery>()

const filteredPlugins = computed(() =>
  plugins.value.filter(p => !kindFilter.value || p.kind === kindFilter.value)
)

const activeOrLatestVersion = computed(() => {
  const p = selected.value
  if (!p) return undefined
  return p.versions.find(v => v.version === (targetVersion.value || p.activeVersion)) ?? p.versions[0]
})

const schemaEntries = computed(() => {
  const schema = activeOrLatestVersion.value?.settingsSchema
  if (!schema?.properties) return []
  return Object.entries(schema.properties).map(([key, prop]): [string, SchemaProp] => {
    if (!prop.$ref) return [key, prop]
    const [, kind, name] = prop.$ref.split('/')
    const base = (kind === '$defs' ? schema.$defs : schema.definitions)?.[name]
    return [key, { ...base, ...prop }]
  }).sort(([, a], [, b]) => (a['x-ui']?.order ?? 0) - (b['x-ui']?.order ?? 0))
})

function isConditionallyRequired(field: string) {
  const schema = activeOrLatestVersion.value?.settingsSchema
  if (!schema) return false
  if (schema.required?.includes(field)) return true
  for (const [trigger, required] of Object.entries(schema.dependentRequired ?? {})) {
    const value = formValues.value[trigger]
    if (required.includes(field) && (value !== '' && value != null || formSecrets.value[trigger] || selected.value?.settings?.secrets[trigger]?.configured)) return true
  }
  if (schema.if?.properties) {
    const matches = Object.entries(schema.if.properties).every(([k, rule]) => formValues.value[k] === rule.const)
    return !!(matches ? schema.then : schema.else)?.required?.includes(field)
  }
  return false
}

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    const q = new URLSearchParams()
    if (eventStateFilter.value) q.set('state', eventStateFilter.value)
    const [pRes, eRes] = await Promise.all([
      api<{ plugins: PluginItem[]; trustKeys: TrustKey[]; endpoints: Endpoint[]; demoMode: boolean }>('admin/plugins'),
      api<{ deliveries: EventDelivery[] }>('admin/plugins/events?' + q),
    ])
    plugins.value = pRes.plugins
    trustKeys.value = pRes.trustKeys
    endpoints.value = pRes.endpoints
    demoMode.value = pRes.demoMode
    deliveries.value = eRes.deliveries
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

async function openPlugin(p: PluginItem) {
  if (busy.value) return
  busy.value = true
  error.value = testResult.value = ''
  conflictDiff.value = []
  requiredNewCaps.value = []
  try {
    const res = await api<{ plugins: PluginItem[] }>('admin/plugins?id=' + encodeURIComponent(p.pluginId))
    selected.value = res.plugins[0] ?? p
    const bound = selected.value.themeAreas
    area.value = bound?.length === 1 ? bound[0] : 'both'
    targetVersion.value = selected.value.activeVersion || selected.value.versions[0]?.version || ''
    detailView.value = 'overview'
    detailOpen.value = true
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

async function previewTheme() {
  const p = selected.value
  if (!p || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await api<{ theme: unknown }>('admin/plugins/preview', { pluginId: p.pluginId, version: targetVersion.value })
    preview.value = validateTheme(result.theme)
    detailView.value = 'preview'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function reviewUpgrade(id: string, version: string) {
  const p = plugins.value.find(x => x.pluginId === id)
  if (!p || busy.value) return
  await openPlugin(p)
  if (!detailOpen.value || selected.value?.pluginId !== id) return
  openUpgrade()
  upgradeTarget.value = version
}

watch(upgradeTarget, () => { approveCaps.value = []; requiredNewCaps.value = [] })
const upgradeDiff = computed(() => {
  const p = selected.value
  const grants = p?.versions.find(v => v.version === p.activeVersion)?.grants ?? []
  const capabilities = p?.versions.find(v => v.version === upgradeTarget.value)?.manifest.capabilities ?? []
  return { added: capabilities.filter(c => !grants.includes(c)), removed: grants.filter(c => !capabilities.includes(c)) }
})

function openGrants() {
  const v = activeOrLatestVersion.value
  if (!v) return
  selectedGrants.value = [...v.grants]
  error.value = ''
  detailView.value = 'grants'
}

function openSettings() {
  const p = selected.value
  const v = activeOrLatestVersion.value
  if (!p || !v?.settingsSchema?.properties) return
  const vals: Record<string, unknown> = Object.create(null)
  const secs: Record<string, string> = Object.create(null)
  for (const [k, prop] of schemaEntries.value) {
    if (prop['x-secret']) {
      secs[k] = ''
    } else if (p.settings?.values && k in p.settings.values) {
      vals[k] = p.settings.values[k]
    } else if ('default' in prop) {
      vals[k] = prop.default
    } else {
      vals[k] = prop.type === 'boolean' ? false : ''
    }
  }
  formValues.value = vals
  formSecrets.value = secs
  expectedRev.value = p.settings?.revision ?? 0
  conflictDiff.value = []
  testResult.value = ''
  error.value = ''
  detailView.value = 'settings'
}

function openUpgrade() {
  const p = selected.value
  if (!p) return
  const other = p.versions.find(v => v.version !== p.activeVersion && !v.revoked)
  upgradeTarget.value = other?.version ?? ''
  approveCaps.value = []
  requiredNewCaps.value = []
  error.value = ''
  detailView.value = 'upgrade'
}

function onZipPicked(ev: Event) {
  const file = (ev.target as HTMLInputElement).files?.[0]
  if (!file) return
  pkgFileName.value = file.name
  const reader = new FileReader()
  reader.onload = () => {
    const result = String(reader.result ?? '')
    pkgBase64.value = result.includes(',') ? result.split(',')[1] : result
  }
  reader.readAsDataURL(file)
}

async function submitImport() {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const env = envelopeText.value.trim() ? JSON.parse(envelopeText.value) : null
    const res = await api<{ version: PluginVersion; installOrder: string[] }>('admin/plugins/import', {
      packageBase64: pkgBase64.value.trim(), envelope: env,
    })
    importOpen.value = false
    pkgBase64.value = pkgFileName.value = envelopeText.value = ''
    notice.value = '已离线核验并导入 ' + res.version.manifest.id + '@' + res.version.version + '（尚未执行插件代码）。'
  } catch (err) {
    error.value = err instanceof SyntaxError ? '签名信封不是合法的 JSON 格式。' : message(err)
  } finally { busy.value = false }
  if (!error.value) { marketRevision.value++; await load() }
}

async function submitTrust() {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    if (trustForm.value === 'key') {
      await api('admin/plugins/keys', {
        keyId: keyId.value.trim(), publisher: keyPublisher.value.trim(),
        publicKey: keyPubBase64.value.trim(), isTestKey: demoMode.value && keyIsTest.value, note: keyNote.value.trim(),
      })
      notice.value = '信任根公钥已登记。'
    } else {
      await api('admin/plugins/endpoints', {
        id: epId.value.trim(), name: epName.value.trim(), baseUrl: epUrl.value.trim(), status: 'enabled',
      })
      notice.value = '授权 HTTPS 端点已保存。'
    }
    trustSheet.value = false
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

async function revokeKey(k: TrustKey) {
  if (busy.value) return
  busy.value = true
  failure.value = notice.value = ''
  try {
    await api('admin/plugins/keys/revoke', { keyId: k.keyId })
    void announceAppearance()
    notice.value = '已撤销签名密钥 ' + k.keyId + '。'
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
  await load()
}

async function saveGrants() {
  const p = selected.value
  const v = activeOrLatestVersion.value
  if (!p || !v || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('admin/plugins/grants', {
      pluginId: p.pluginId, version: v.version, scope: 'site', capabilities: selectedGrants.value,
    })
    void announceAppearance()
    notice.value = '已更新版本 ' + v.version + ' 的能力授权。'
    detailView.value = 'overview'
    await refreshSelected(p.pluginId)
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function saveSettings() {
  const p = selected.value
  const v = activeOrLatestVersion.value
  if (!p || !v?.settingsSchema?.properties || busy.value) return
  busy.value = true
  error.value = ''
  conflictDiff.value = []
  try {
    const payload: Record<string, unknown> = Object.create(null)
    for (const [k, prop] of schemaEntries.value) {
      if (prop['x-secret']) {
        if (formSecrets.value[k]) payload[k] = formSecrets.value[k]
      } else if (prop.type === 'integer') {
        const raw = formValues.value[k]
        if (raw !== '' && raw !== undefined && raw !== null) {
          const n = Number(raw)
          if (!/^-?\d+$/.test(String(raw)) || !Number.isSafeInteger(n) || n < (prop.minimum ?? -Infinity) || n > (prop.maximum ?? Infinity)) throw new Error('invalid_settings')
          payload[k] = n
        }
      } else if (prop.type === 'boolean') {
        payload[k] = Boolean(formValues.value[k])
      } else if (formValues.value[k] !== '' && formValues.value[k] !== undefined) {
        payload[k] = formValues.value[k]
      }
    }
    const res = await api<{ settings: SettingsRev }>('admin/plugins/settings', {
      pluginId: p.pluginId, version: v.version, scope: 'site',
      expectedRevision: expectedRev.value, values: payload,
    })
    expectedRev.value = res.settings.revision
    for (const k of Object.keys(formSecrets.value)) formSecrets.value[k] = ''
    notice.value = '设置已保存至修订 #' + res.settings.revision + '（敏感凭据已加密封装）。'
    await refreshSelected(p.pluginId)
  } catch (err) {
    if (err instanceof ApiError && err.message === 'settings_conflict') {
      conflictDiff.value = (err.data.diff as DiffItem[]) ?? []
    }
    error.value = message(err)
  } finally { busy.value = false }
}

async function restoreRevision(rev: number) {
  const p = selected.value
  if (!p || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const res = await api<{ settings: SettingsRev }>('admin/plugins/settings/restore', {
      pluginId: p.pluginId, scope: 'site', targetRevision: rev,
    })
    notice.value = '已恢复历史修订 #' + rev + '，生成新修订 #' + res.settings.revision + '。'
    await refreshSelected(p.pluginId)
    openSettings()
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function runReadOnlyTest() {
  const p = selected.value
  const v = activeOrLatestVersion.value
  if (!p || !v || busy.value) return
  busy.value = true
  error.value = testResult.value = ''
  try {
    const res = await api<{ result: { ok: boolean; status?: string }; durationMs: number }>('admin/plugins/test', {
      pluginId: p.pluginId, version: v.version,
    })
    testResult.value = '只读健康检查通过（' + (res.result.status || 'ok') + ' · ' + res.durationMs + ' ms）。'
    await refreshSelected(p.pluginId)
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function runLifecycle(action: 'enable' | 'disable' | 'isolate' | 'upgrade' | 'uninstall') {
  const p = selected.value
  if (!p || busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    if (action === 'enable') {
      await api('admin/plugins/enable', { pluginId: p.pluginId, version: targetVersion.value, area: area.value })
      notice.value = '插件已通过校验与健康检查并启用。'
    } else if (action === 'disable') {
      await api('admin/plugins/disable', { pluginId: p.pluginId })
      notice.value = '插件已排空在途调用并停用，授权已撤销。'
    } else if (action === 'isolate') {
      await api('admin/plugins/isolate', { pluginId: p.pluginId })
      notice.value = '插件已紧急隔离，所有调用与授权立即阻断。'
    } else if (action === 'upgrade') {
      await api('admin/plugins/upgrade', {
        pluginId: p.pluginId, version: upgradeTarget.value, approveCapabilities: approveCaps.value,
      })
      targetVersion.value = upgradeTarget.value
      notice.value = '已原子切换至版本 ' + upgradeTarget.value + '。'
      detailView.value = 'overview'
    } else if (action === 'uninstall') {
      await api('admin/plugins/uninstall', { pluginId: p.pluginId, purgeData: purgeData.value })
      notice.value = purgeData.value ? '插件已卸载并清除私有 KV 与无引用凭据。' : '插件已卸载，配置历史与审计已保留。'
      detailOpen.value = false
    }
    await announceAppearance()
    marketRevision.value++
    if (detailOpen.value) await refreshSelected(p.pluginId)
  } catch (err) {
    if (err instanceof ApiError && err.message === 'capability_approval_required') {
      requiredNewCaps.value = (err.data.added as string[]) ?? []
    }
    error.value = message(err)
  } finally { busy.value = false }
  if (!error.value) await load()
}

async function submitReplay() {
  const d = replayTarget.value
  if (!d || busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    await api('admin/plugins/events/replay', { eventId: d.eventId, pluginId: d.pluginId })
    replayOpen.value = false
    notice.value = '已按原事件编号 ' + d.eventId + ' 重新入队投递。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

async function refreshSelected(pluginId: string) {
  const res = await api<{ plugins: PluginItem[] }>('admin/plugins?id=' + encodeURIComponent(pluginId))
  if (res.plugins[0]) {
    selected.value = res.plugins[0]
    if (!selected.value.versions.some(v => v.version === targetVersion.value)) {
      targetVersion.value = selected.value.activeVersion || selected.value.versions[0]?.version || ''
    }
  }
}

onMounted(load)
</script>

<template>
  <div class="row spread">
    <h1>插件宿主管理</h1>
    <div class="row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="marketRevision++; load()">刷新</PillButton>
      <PillButton icon="layers" @click="error = ''; importOpen = true">离线导入包</PillButton>
    </div>
  </div>
  <Segments v-model="tab" class="tabs" label="插件管理视图" :options="[
    { value: 'installed', label: '已安装 (' + plugins.length + ')' },
    { value: 'market', label: '市场' },
    { value: 'updates', label: '待处理更新' },
    { value: 'trust', label: '信任根与端点' },
    { value: 'events', label: '事件队列 (' + deliveries.filter(d => d.state === 'isolated').length + ' 隔离)' },
  ]" />
  <p v-if="notice" role="status">{{ notice }}</p>
  <Card v-if="failure">
    <LoadState state="error" :title="failure" @retry="load" />
  </Card>

  <Market v-else-if="tab === 'market' || tab === 'updates'" :updates="tab === 'updates'" :revision="marketRevision"
    :keys="trustKeys" :endpoints="endpoints" :kinds="kindLabels" @changed="load" @upgrade="reviewUpgrade" />
  <template v-else-if="tab === 'installed'">
    <PluginSlots v-if="!detailOpen" name="admin.plugin.settings" />
    <form class="plugin-filters" @submit.prevent="load">
      <label class="stack">插件类型
        <select v-model="kindFilter">
          <option value="">全部类型</option>
          <option v-for="(label, key) in kindLabels" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
    </form>
    <Card v-if="!filteredPlugins.length">
      <LoadState state="empty" title="暂无已安装插件" description="先在「信任根与端点」登记签名公钥，再离线导入已签名插件包。未签名包与测试密钥在正式环境将被拒绝。" />
    </Card>
    <div v-else class="pair">
      <Card v-for="(p, i) in filteredPlugins" :key="p.pluginId" :entrance="i">
        <template #title><Icon name="layers" module />{{ p.name }}</template>
        <template #action><StatusBadge :status="pluginBadge(p.state)" :label="stateLabels[p.state] ?? p.state" /></template>
        <span class="mono small">{{ p.pluginId }}</span>
        <div class="row spread small secondary">
          <span>{{ kindLabels[p.kind] ?? p.kind }} · {{ p.publisher }}</span>
          <span>许可 {{ p.license }}</span>
        </div>
        <div class="row spread small">
          <span class="secondary">活动版本</span>
          <strong class="mono">{{ p.activeVersion || '未启用' }}（共 {{ p.versions.length }} 版）</strong>
        </div>
        <div class="row spread small secondary">
          <span>最近耗时 {{ p.lastDurationMs }} ms</span>
          <span>连续失败 {{ p.consecutiveFailures }} 次</span>
        </div>
        <div v-if="p.kind === 'theme'" class="row spread small">
          <span class="secondary">当前应用范围</span>
          <strong>{{ p.themeAreas?.map(a => a === 'admin' ? '管理后台' : '用户端').join('、') || '未应用' }}</strong>
        </div>
        <p v-for="v in p.versions.filter(x => x.revoked)" :key="v.version" role="alert" class="small">
          版本 {{ v.version }} 或签名密钥已撤销，请核查并停用或升级。
        </p>
        <p v-if="p.circuitOpenUntil" role="alert" class="small">熔断中，截止 {{ localDate(p.circuitOpenUntil) }}</p>
        <p v-if="p.lastError" class="small secondary">最近异常：{{ p.lastError }}</p>
        <template #footer>
          <PillButton variant="secondary" icon="sliders" @click="openPlugin(p)">详情与生命周期</PillButton>
        </template>
      </Card>
    </div>
  </template>

  <template v-else-if="tab === 'trust'">
    <Card :entrance="0">
      <template #title><Icon name="check" module />签名信任根（Ed25519）</template>
      <template #action>
        <PillButton variant="secondary" @click="trustForm = 'key'; keyId = keyPublisher = keyPubBase64 = keyNote = ''; keyIsTest = false; error = ''; trustSheet = true">登记信任根</PillButton>
      </template>
      <p class="secondary small">
        {{ demoMode ? '当前为演示环境，可显式登记标注为「测试密钥」的示例公钥。正式环境严禁运行未签名包或自动信任测试密钥。' : '当前为正式环境：仅接受正式签发公钥，服务端与数据库均拒绝任何测试密钥与未签名插件包。' }}
      </p>
      <LoadState v-if="!trustKeys.length" state="empty" title="尚未登记信任根" description="离线导入前请先登记可信发布者的 Ed25519 公钥。" />
      <div v-for="k in trustKeys" :key="k.id" class="detail stack small">
        <div class="row spread">
          <strong class="mono">{{ k.keyId }}</strong>
          <div class="row">
            <StatusBadge v-if="k.isTestKey" status="unpaid" label="测试密钥" />
            <StatusBadge :status="k.status === 'active' ? 'normal' : 'terminated'" :label="k.status === 'active' ? '有效' : '已撤销'" />
          </div>
        </div>
        <span class="secondary">发布者 {{ k.publisher }} · 登记于 {{ localDate(k.createdAt) }}</span>
        <span class="mono secondary">{{ k.publicKey }}</span>
        <div v-if="k.status === 'active'" class="row">
          <PillButton variant="outline" size="small" :disabled="busy || !session?.account.recent" @click="revokeKey(k)">撤销公钥</PillButton>
        </div>
      </div>
      <Reauth v-if="trustKeys.some(k => k.status === 'active') && !session?.account.recent" />
    </Card>

    <Card :entrance="1">
      <template #title><Icon name="monitor" module />授权出站端点（HTTPS）</template>
      <template #action>
        <PillButton variant="secondary" @click="trustForm = 'endpoint'; epId = epName = epUrl = ''; error = ''; trustSheet = true">新增端点</PillButton>
      </template>
      <p class="secondary small">插件设置中的 authorized-endpoint 控件仅能从以下管理员批准的 HTTPS 目标中选择。</p>
      <LoadState v-if="!endpoints.length" state="empty" title="暂无授权端点" description="如需配置带授权端点字段的插件设置，请先登记 HTTPS 目标。" />
      <div v-for="e in endpoints" :key="e.id" class="detail row spread small">
        <div class="stack">
          <strong>{{ e.name }}（<span class="mono">{{ e.id }}</span>）</strong>
          <span class="mono secondary">{{ e.baseUrl }}</span>
        </div>
        <StatusBadge :status="e.status === 'enabled' ? 'normal' : 'suspended'" :label="e.status === 'enabled' ? '已启用' : '已停用'" />
      </div>
    </Card>
  </template>

  <template v-else>
    <form class="plugin-filters" @submit.prevent="load">
      <label class="stack">投递状态
        <select v-model="eventStateFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in deliveryLabels" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" :disabled="busy">筛选</PillButton>
    </form>
    <Card v-if="!deliveries.length">
      <LoadState state="empty" title="暂无插件事件投递" description="启用并授权 events.subscribe 的插件将在业务提交后按聚合保序接收事件。" />
    </Card>
    <div v-else class="pair">
      <Card v-for="d in deliveries" :key="d.eventId + d.pluginId">
        <template #title><Icon name="layers" module />{{ d.type }}</template>
        <template #action><StatusBadge :status="deliveryBadge(d.state)" :label="deliveryLabels[d.state] ?? d.state" /></template>
        <span class="mono small">事件 {{ d.eventId }}</span>
        <div class="row spread small secondary">
          <span class="mono">{{ d.pluginId }} · {{ d.handler }}</span>
          <span>序号 #{{ d.sequence }} · {{ d.attempts }} 次尝试</span>
        </div>
        <p class="mono small secondary">聚合 {{ d.aggregateId }}</p>
        <p v-if="d.lastError" role="alert" class="small">最近失败：{{ d.lastError }}</p>
        <template v-if="d.state === 'isolated' || d.state === 'queued'" #footer>
          <PillButton variant="secondary" icon="refresh" @click="replayTarget = d; error = ''; replayOpen = true">人工重放</PillButton>
        </template>
      </Card>
    </div>
  </template>

  <!-- Offline Import Sheet -->
  <Sheet v-model="importOpen" title="离线导入已签名插件包">
    <form class="trade stack" @submit.prevent="submitImport">
      <p class="secondary small">导入过程仅做完整性、清单、依赖与 Ed25519 签名核验，隔离暂存且绝不执行插件代码。</p>
      <label class="stack">选择 .zip 插件包
        <input type="file" accept=".zip,application/zip" @change="onZipPicked" />
      </label>
      <p v-if="pkgFileName" class="small secondary">已选择：{{ pkgFileName }}</p>
      <Field v-model="pkgBase64" label="或直接粘贴插件包 Base64" />
      <label class="stack">外部签名信封 JSON（含 id、version、packageDigest、size、keyId、publisher、signature）
        <textarea v-model="envelopeText" rows="5" required placeholder='{"id":"org.dspanel.sample",...}' />
      </label>
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" :loading="busy" :disabled="!pkgBase64.trim() || !envelopeText.trim() || !session?.account.recent">核验并导入</PillButton>
    </form>
  </Sheet>

  <!-- Trust Key / Endpoint Sheet -->
  <Sheet v-model="trustSheet" :title="trustForm === 'key' ? '登记 Ed25519 信任根' : '新增授权 HTTPS 端点'">
    <form class="trade stack" @submit.prevent="submitTrust">
      <template v-if="trustForm === 'key'">
        <Field v-model="keyId" label="密钥编号 KeyID" required maxlength="64" />
        <Field v-model="keyPublisher" label="发布者 Publisher" required maxlength="96" />
        <Field v-model="keyPubBase64" label="Ed25519 公钥（32 字节 Base64）" required />
        <Field v-model="keyNote" label="备注（可选）" maxlength="256" />
        <label v-if="demoMode" class="row"><input v-model="keyIsTest" type="checkbox" />标记为测试/演示专用密钥（TEST-ONLY，正式站不可用）</label>
      </template>
      <template v-else>
        <Field v-model="epId" label="端点标识 ID" required maxlength="64" placeholder="例如 ep-primary" />
        <Field v-model="epName" label="显示名称" required maxlength="96" placeholder="例如 受控测试端点" />
        <Field v-model="epUrl" label="HTTPS 地址" required placeholder="https://api.example.invalid" />
      </template>
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" :loading="busy" :disabled="!session?.account.recent">保存</PillButton>
    </form>
  </Sheet>

  <!-- Plugin Detail / Grants / Settings / Upgrade / Uninstall Sheet -->
  <Sheet v-model="detailOpen" :title="selected ? selected.name : '插件详情'">
    <div v-if="selected" class="trade stack">
      <div class="row spread">
        <StatusBadge :status="pluginBadge(selected.state)" :label="stateLabels[selected.state] ?? selected.state" />
        <span class="mono small">{{ selected.pluginId }}</span>
      </div>
      <p v-if="testResult" role="status">{{ testResult }}</p>
      <p v-if="error" role="alert">{{ error }}</p>

      <ThemePreview v-if="detailView === 'preview' && preview" :theme="preview" @exit="detailView = 'overview'" />
      <template v-else-if="detailView === 'overview'">
        <label v-if="selected.versions.length > 1" class="stack">查看版本
          <select v-model="targetVersion">
            <option v-for="v in selected.versions" :key="v.version" :value="v.version">
              {{ v.version }}{{ v.version === selected.activeVersion ? '（当前活动）' : '' }}
            </option>
          </select>
        </label>
        <div v-if="activeOrLatestVersion" class="stack small detail">
          <div class="row spread"><span class="secondary">版本 / API / Core</span><span class="mono">{{ activeOrLatestVersion.version }} · {{ activeOrLatestVersion.manifest.api }} · {{ activeOrLatestVersion.manifest.core }}</span></div>
          <div class="row spread"><span class="secondary">签名密钥</span><span class="mono">{{ activeOrLatestVersion.keyId || '无' }}（{{ activeOrLatestVersion.signatureVerified ? '已验签' : '未验签' }}）</span></div>
          <span class="mono secondary">SHA-256 {{ activeOrLatestVersion.digest }}</span>
          <div><strong>声明能力：</strong>{{ activeOrLatestVersion.manifest.capabilities.map(c => capLabels[c] || c).join('、') || '无' }}</div>
          <div><strong>已授权限：</strong>{{ activeOrLatestVersion.grants.map(c => capLabels[c] || c).join('、') || '尚未批准' }}</div>
          <div v-if="activeOrLatestVersion.manifest.hooks.length">
            <strong>同步钩子：</strong>{{ activeOrLatestVersion.manifest.hooks.map(h => h.name + '(p=' + h.priority + ')').join('、') }}
          </div>
          <div v-if="activeOrLatestVersion.manifest.events.length">
            <strong>事件订阅：</strong>{{ activeOrLatestVersion.manifest.events.map(e => e.type).join('、') }}
          </div>
        </div>

        <p v-if="activeOrLatestVersion?.revoked" role="alert">此版本已撤销，请选择其他可信版本。</p>
        <template v-if="selected.kind === 'theme'">
          <PillButton variant="secondary" @click="previewTheme">安全预览</PillButton>
          <label class="stack">应用范围
            <select v-model="area"><option value="both">用户端和管理后台</option><option value="portal">仅用户端</option><option value="admin">仅管理后台</option></select>
          </label>
          <PillButton v-if="selected.state === 'enabled' && targetVersion === selected.activeVersion" :disabled="!session?.account.recent || activeOrLatestVersion?.revoked"
            :loading="busy" @click="runLifecycle('enable')">应用主题范围</PillButton>
        </template>
        <Reauth v-if="!session?.account.recent" />
        <div class="row">
          <PillButton variant="secondary" icon="check" @click="openGrants">能力授权</PillButton>
          <PillButton v-if="activeOrLatestVersion?.settingsSchema" variant="secondary" icon="sliders" @click="openSettings">插件设置</PillButton>
          <PillButton variant="secondary" icon="monitor" :loading="busy" @click="runReadOnlyTest">只读测试</PillButton>
        </div>
        <div class="row">
          <PillButton v-if="selected.state !== 'enabled' && selected.state !== 'draining'" icon="power" :loading="busy" :disabled="!session?.account.recent || activeOrLatestVersion?.revoked" @click="runLifecycle('enable')">启用插件</PillButton>
          <PillButton v-if="selected.state === 'enabled'" variant="secondary" icon="pause" :loading="busy" :disabled="!session?.account.recent" @click="runLifecycle('disable')">排空并停用</PillButton>
          <PillButton v-if="selected.state === 'enabled' && selected.versions.length > 1" icon="refresh" @click="openUpgrade">升级版本</PillButton>
          <PillButton v-if="selected.state === 'enabled' || selected.state === 'installed'" variant="outline" icon="alert" :loading="busy" :disabled="!session?.account.recent" @click="runLifecycle('isolate')">紧急隔离</PillButton>
          <PillButton v-if="selected.state !== 'enabled' && selected.state !== 'draining'" variant="outline" icon="close" @click="purgeData = false; error = ''; detailView = 'uninstall'">卸载</PillButton>
        </div>

        <details v-if="selected.invocations?.length" class="detail">
          <summary>最近调用与失败观测（{{ selected.invocations.length }}）</summary>
          <div v-for="inv in selected.invocations" :key="inv.id" class="small detail">
            <div class="row spread">
              <strong>{{ inv.operation }}（v{{ inv.version }}）</strong>
              <span>{{ inv.outcome }} · {{ inv.durationMs }} ms</span>
            </div>
            <span class="secondary">{{ localDate(inv.occurredAt) }}{{ inv.safeMessage ? ' · ' + inv.safeMessage : '' }}</span>
          </div>
        </details>
      </template>

      <template v-else-if="detailView === 'grants' && activeOrLatestVersion">
        <p class="secondary small">权限按「清单声明 ∩ 本次批准 ∩ 调用场景允许」交集生效，拒绝优先。</p>
        <label v-for="c in activeOrLatestVersion.manifest.capabilities" :key="c" class="row">
          <input v-model="selectedGrants" type="checkbox" :value="c" />
          <span>{{ capLabels[c] || c }}（<span class="mono">{{ c }}</span>）</span>
        </label>
        <Reauth />
        <div class="row">
          <PillButton :loading="busy" :disabled="!session?.account.recent" @click="saveGrants">保存授权</PillButton>
          <PillButton variant="secondary" @click="detailView = 'overview'">返回</PillButton>
        </div>
      </template>

      <template v-else-if="detailView === 'settings' && activeOrLatestVersion?.settingsSchema">
        <div class="row spread small secondary">
          <span>当前修订 #{{ expectedRev }}</span>
          <span>Schema v{{ activeOrLatestVersion.settingsVersion }}</span>
        </div>
        <PluginSlots name="admin.plugin.settings" />
        <form class="stack" @submit.prevent="saveSettings">
          <template v-for="([field, prop], i) in schemaEntries" :key="field">
            <h3 v-if="prop['x-ui']?.group && prop['x-ui'].group !== schemaEntries[i-1]?.[1]['x-ui']?.group" class="group">{{ prop['x-ui'].group }}</h3>
            <label v-if="!prop['x-secret'] && prop['x-ui']?.widget === 'authorized-endpoint'" class="stack">
              {{ prop['x-ui']?.label || prop.title || field }}{{ isConditionallyRequired(field) ? ' *' : '' }}
              <select v-model="formValues[field]" :required="isConditionallyRequired(field)">
                <option value="">请选择已授权 HTTPS 端点</option>
                <option v-for="ep in endpoints.filter(e => e.status === 'enabled')" :key="ep.id" :value="ep.id">{{ ep.name }}（{{ ep.id }}）</option>
              </select>
            </label>
            <div v-else-if="prop['x-secret']" class="stack">
              <Field v-model="formSecrets[field]" type="password"
                :label="(prop['x-ui']?.label || prop.title || field) + (selected.settings?.secrets[field]?.configured ? '（已配置，留空保留）' : isConditionallyRequired(field) ? ' *' : '')"
                :required="isConditionallyRequired(field) && !selected.settings?.secrets[field]?.configured"
                autocomplete="off" />
              <span v-if="selected.settings?.secrets[field]?.configured" class="small secondary">
                凭据已加密保存 · 轮换于 {{ localDate(selected.settings.secrets[field].rotatedAt!) }}
              </span>
            </div>
            <label v-else-if="prop.enum" class="stack">
              {{ prop['x-ui']?.label || prop.title || field }}{{ isConditionallyRequired(field) ? ' *' : '' }}
              <select v-model="formValues[field]" :required="isConditionallyRequired(field)">
                <option v-for="opt in prop.enum" :key="opt" :value="opt">{{ opt }}</option>
              </select>
            </label>
            <label v-else-if="prop.type === 'boolean'" class="row">
              <input v-model="formValues[field]" type="checkbox" />
              <span>{{ prop['x-ui']?.label || prop.title || field }}</span>
            </label>
            <Field v-else-if="prop.type === 'integer'"
              :model-value="String(formValues[field] ?? '')"
              @update:model-value="formValues[field] = $event"
              :label="(prop['x-ui']?.label || prop.title || field) + (prop.minimum != null && prop.maximum != null ? '（' + prop.minimum + '-' + prop.maximum + '）' : '')"
              inputmode="numeric" pattern="-?[0-9]+" :required="isConditionallyRequired(field)" />
            <Field v-else :minlength="prop.minLength" :maxlength="prop.maxLength"
              :model-value="String(formValues[field] ?? '')"
              @update:model-value="formValues[field] = $event"
              :label="(prop['x-ui']?.label || prop.title || field) + (isConditionallyRequired(field) ? ' *' : '')"
              :required="isConditionallyRequired(field)" />
            <span v-if="prop.description" class="small secondary">{{ prop.description }}</span>
          </template>

          <div v-if="conflictDiff.length" class="stack detail small" role="alert">
            <strong>并发修订冲突差异：</strong>
            <div v-for="d in conflictDiff" :key="d.field">
              <span class="mono">{{ d.field }}</span>：{{ d.secret ? '已变更（敏感凭据不显示原文）' : JSON.stringify(d.current) + ' → ' + JSON.stringify(d.next) }}
            </div>
          </div>

          <Reauth />
          <div class="row">
            <PillButton type="submit" :loading="busy" :disabled="!session?.account.recent">保存设置</PillButton>
            <PillButton variant="secondary" :loading="busy" @click="runReadOnlyTest">只读测试</PillButton>
            <PillButton variant="ghost" @click="detailView = 'overview'">返回</PillButton>
          </div>
        </form>
        <details v-if="(selected.settingsHistory?.length ?? 0) > 1" class="detail">
          <summary>历史修订与恢复（{{ selected.settingsHistory?.length }}）</summary>
          <div v-for="h in selected.settingsHistory" :key="h.revision" class="row spread small detail">
            <span>修订 #{{ h.revision }} · {{ localDate(h.createdAt) }}</span>
            <PillButton v-if="h.revision !== selected.settings?.revision" variant="ghost" size="small" :disabled="busy || !session?.account.recent" @click="restoreRevision(h.revision)">恢复此版本</PillButton>
          </div>
        </details>
      </template>

      <template v-else-if="detailView === 'upgrade'">
        <p v-if="selected.kind === 'theme'" class="secondary small">校验新主题和版本权限后切换当前应用范围。任何检查失败都会保留旧版。</p>
        <p v-else class="secondary small">升级将先备份私有 KV 与设置，在新版本执行 migrateSettings、validateSettings 与 healthCheck；任一步失败均自动回退保留旧版。</p>
        <label class="stack">选择目标版本
          <select v-model="upgradeTarget">
            <option v-for="v in selected.versions.filter(x => x.version !== selected?.activeVersion)" :key="v.version" :value="v.version" :disabled="v.revoked">{{ v.version }}</option>
          </select>
        </label>
        <p class="small">新增权限　{{ upgradeDiff.added.join('、') || '无' }}</p>
        <p class="small">移除权限　{{ upgradeDiff.removed.join('、') || '无' }}</p>
        <div v-if="requiredNewCaps.length" class="stack detail">
          <strong class="small">新版本申请的新增能力（须逐项勾选批准）：</strong>
          <label v-for="c in requiredNewCaps" :key="c" class="row">
            <input v-model="approveCaps" type="checkbox" :value="c" />
            <span>{{ capLabels[c] || c }}（<span class="mono">{{ c }}</span>）</span>
          </label>
        </div>
        <Reauth />
        <div class="row">
          <PillButton :loading="busy" :disabled="!upgradeTarget || !session?.account.recent || selected.versions.find(v => v.version === upgradeTarget)?.revoked" @click="runLifecycle('upgrade')">验证并切换版本</PillButton>
          <PillButton variant="secondary" @click="detailView = 'overview'">返回</PillButton>
        </div>
      </template>

      <template v-else-if="detailView === 'uninstall'">
        <p>即将卸载插件「<strong>{{ selected.name }}</strong>」。存在关联活跃实例、未决操作或依赖方时将拒绝卸载。</p>
        <label class="row"><input v-model="purgeData" type="checkbox" />同时清除私有 KV 数据与无引用凭据（默认保留配置历史）</label>
        <Reauth />
        <div class="row">
          <PillButton variant="danger" :loading="busy" :disabled="!session?.account.recent" @click="runLifecycle('uninstall')">确认卸载</PillButton>
          <PillButton variant="secondary" @click="detailView = 'overview'">取消</PillButton>
        </div>
      </template>
    </div>
  </Sheet>

  <!-- Event Replay Sheet -->
  <Sheet v-model="replayOpen" title="人工重放异步事件">
    <div v-if="replayTarget" class="trade stack">
      <p class="mono small">原事件编号 {{ replayTarget.eventId }}</p>
      <p class="secondary small">重放不会生成新事件 ID，订阅插件将按 eventId 去重并重新处理。</p>
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton :loading="busy" :disabled="!session?.account.recent" @click="submitReplay">确认重放</PillButton>
    </div>
  </Sheet>
</template>

<style scoped>
.group { padding-top: var(--space-md); border-top: 1px solid var(--divider) }
.trade { overflow-wrap: anywhere }
@media (max-width: 900px) {
  .tabs { grid-auto-flow: row; grid-template-columns: repeat(auto-fit, minmax(min(100%, 108px), 1fr)); border-radius: var(--radius-card) }
  .tabs :deep(label) { border-radius: var(--radius-pill) }
}
.tabs :deep(label) { min-width: 0 }

.plugin-filters { display: flex; flex-wrap: wrap; align-items: end; gap: var(--space-sm) }
.plugin-filters > :not(button) { flex: 1 1 200px; min-width: 0 }
summary { min-height: var(--touch); cursor: pointer; font: var(--button); color: var(--link) }
textarea {
  width: 100%; min-height: 96px; padding: var(--space-md); background: var(--well);
  border-radius: var(--radius-control); border: var(--line) solid var(--field-edge);
  font: var(--code); resize: vertical;
}
input[type=checkbox] { width: 20px; height: 20px; accent-color: var(--brand-primary) }
input[type=file] { width: 100%; min-height: var(--touch); padding-block: var(--space-sm) }
</style>
