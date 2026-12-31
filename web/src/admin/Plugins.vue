<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import Market from './Market.vue'
import ThemeManager from './ThemeManager.vue'
import ThemePreview from './ThemePreview.vue'
import PluginSlots from '../ui/PluginSlots.vue'
import type { ThemeArea } from '../portal/adminPath'
import { announceAppearance } from '../themes/appearance'
import { areaLabels, formatThemeAreas, themeAreas } from '../themes/defaults'
import { validateTheme, type Theme } from '../themes/validate'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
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
  supportedAreas?: string[]
  manifest: {
    id: string; name: string; version: string; api: string; core: string; kind: string
    entry: string; publisher: string; license: string; capabilities: string[]
    areas?: string[]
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
  supportedAreas?: string[]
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
  installed: '未启用', enabled: '已启用', draining: '排空中', disabled: '已停用', isolated: '已隔离',
}
const kindLabels: Record<string, string> = {
  upstream: '上游适配器', payment: '支付渠道', theme: '外观主题', extension: '通用扩展',
}
const deliveryLabels: Record<string, string> = {
  queued: '排队中', running: '投递中', done: '已完成', isolated: '已隔离',
}
const capLabels: Record<string, string> = {
  'upstream.catalog': '拉取商品目录', 'upstream.lifecycle': '实例生命周期', 'http.request': '受限网络代理', 'credential.attach': '宿主凭据注入',
  'settings.read': '读取非敏感设置', 'kv.own': '私有 KV 存储', 'events.subscribe': '订阅异步事件',
  'ui.slot': '声明式界面插槽', 'payment.checkout': '发起收银', 'payment.verify': '回调核验', 'payment.refund': '发起退款',
}

const eventLabels: Record<string, string> = {
  'user.created': '用户已创建', 'user.disabled': '用户已停用', 'ticket.opened': '新工单', 'ticket.replied': '工单已回复',
  'ticket.closed': '工单已关闭', 'announcement.published': '公告已发布', 'order.created': '订单已创建',
  'order.cancelled': '订单已取消', 'order.paid': '订单已付款', 'payment.failed': '支付失败', 'refund.succeeded': '退款成功',
  'balance.changed': '余额变动', 'service.provisioned': '实例已开通', 'service.renewed': '实例已续费',
  'service.suspended': '实例已暂停', 'service.resumed': '实例已恢复', 'service.terminated': '实例已终止',
  'service.statusChanged': '实例状态变动', 'operation.uncertain': '操作结果不明',
}
const hookLabels: Record<string, string> = {
  'order.beforeCreate': '创建订单前', 'payment.beforeStart': '支付前', 'service.beforeTerminate': '终止实例前',
  'catalog.decorate': '商品展示', 'service.decorate': '实例展示',
}
const callLabels: Record<string, string> = {
  listCatalog: '拉取商品目录', validateSettings: '校验设置', healthCheck: '健康检查', migrateSettings: '迁移设置', onEnable: '启用', onDisable: '停用',
}
const outcomeLabels: Record<string, string> = { success: '成功', error: '失败', denied: '已拒绝' }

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

const tab = ref<'installed' | 'themes' | 'market' | 'updates' | 'trust' | 'events'>(
  location.hash === '#tab=themes' ? 'themes' : 'installed',
)
const marketRevision = ref(0)
const preview = ref<Theme>()
const selectedAreas = ref<ThemeArea[]>(['home', 'portal', 'admin'])
const themeBindings = ref<Record<ThemeArea, string>>({ home: '', portal: '', admin: '' })
const plugins = ref<PluginItem[]>([])
const trustKeys = ref<TrustKey[]>([])
const endpoints = ref<Endpoint[]>([])
const deliveries = ref<EventDelivery[]>([])
const demoMode = ref(false)
const kindFilter = ref('')
const eventStateFilter = ref('')

const loaded = ref(false)
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

// Import sheet
const importOpen = ref(false)
const pkgBase64 = ref('')
const pkgFileName = ref('')
const pkgInput = ref<HTMLInputElement>()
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

const installedThemes = computed(() => plugins.value.filter(p => p.kind === 'theme'))

function deriveBindings(list: PluginItem[]): Record<ThemeArea, string> {
  const out: Record<ThemeArea, string> = { home: '', portal: '', admin: '' }
  for (const p of list) {
    if (p.kind !== 'theme' || p.state !== 'enabled') continue
    for (const a of p.themeAreas ?? []) {
      if (a === 'home' || a === 'portal' || a === 'admin') out[a] = p.pluginId
    }
  }
  return out
}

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

async function fetchAll() {
  failure.value = ''
  try {
    const q = new URLSearchParams()
    if (eventStateFilter.value) q.set('state', eventStateFilter.value)
    const [pRes, eRes] = await Promise.all([
      api<{
        plugins: PluginItem[]; trustKeys: TrustKey[]; endpoints: Endpoint[]
        themeBindings?: Record<ThemeArea, string>; demoMode: boolean
      }>('admin/plugins'),
      api<{ deliveries: EventDelivery[] }>('admin/plugins/events?' + q),
    ])
    plugins.value = pRes.plugins
    trustKeys.value = pRes.trustKeys
    endpoints.value = pRes.endpoints
    themeBindings.value = pRes.themeBindings ?? deriveBindings(pRes.plugins)
    demoMode.value = pRes.demoMode
    deliveries.value = eRes.deliveries
    loaded.value = true
  } catch (err) { failure.value = message(err) }
}

async function load() {
  if (busy.value) return
  busy.value = true
  try { await fetchAll() }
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
    const bound = (selected.value.themeAreas ?? []).filter((a): a is ThemeArea => a === 'home' || a === 'portal' || a === 'admin')
    const supported = (selected.value.supportedAreas ?? ['home', 'portal', 'admin']).filter((a): a is ThemeArea => a === 'home' || a === 'portal' || a === 'admin')
    selectedAreas.value = bound.length ? [...bound] : (supported.length ? [...supported] : ['home', 'portal', 'admin'])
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

async function previewThemeById(pluginId: string, version: string) {
  const p = plugins.value.find(x => x.pluginId === pluginId)
  if (!p || busy.value) return
  await openPlugin(p)
  if (!detailOpen.value || selected.value?.pluginId !== pluginId) return
  if (version) targetVersion.value = version
  await previewTheme()
}

async function managePluginById(pluginId: string) {
  const p = plugins.value.find(x => x.pluginId === pluginId)
  if (p) await openPlugin(p)
}

async function reviewUpgrade(id: string, version: string) {
  const p = plugins.value.find(x => x.pluginId === id)
  if (!p || busy.value) return
  await openPlugin(p)
  if (!detailOpen.value || selected.value?.pluginId !== id) return
  openUpgrade()
  upgradeTarget.value = version
}

watch(tab, () => { notice.value = '' })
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
    marketRevision.value++
    await fetchAll()
    importOpen.value = false
    pkgBase64.value = pkgFileName.value = envelopeText.value = ''
    notice.value = '已离线核验并导入 ' + res.version.manifest.id + '@' + res.version.version + '。'
  } catch (err) {
    error.value = err instanceof SyntaxError ? '签名信封的 JSON 格式无效。' : message(err)
  } finally { busy.value = false }
}

async function submitTrust() {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    let nextNotice = ''
    if (trustForm.value === 'key') {
      await api('admin/plugins/keys', {
        keyId: keyId.value.trim(), publisher: keyPublisher.value.trim(),
        publicKey: keyPubBase64.value.trim(), isTestKey: demoMode.value && keyIsTest.value, note: keyNote.value.trim(),
      })
      nextNotice = '信任根公钥已登记。'
    } else {
      await api('admin/plugins/endpoints', {
        id: epId.value.trim(), name: epName.value.trim(), baseUrl: epUrl.value.trim(), status: 'enabled',
      })
      nextNotice = '授权 HTTPS 端点已保存。'
    }
    await fetchAll()
    trustSheet.value = false
    notice.value = nextNotice
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function revokeKey(k: TrustKey) {
  if (busy.value) return
  busy.value = true
  failure.value = notice.value = ''
  try {
    await api('admin/plugins/keys/revoke', { keyId: k.keyId })
    void announceAppearance()
    await fetchAll()
    notice.value = '已撤销签名密钥 ' + k.keyId + '。'
  } catch (err) {
    const errMsg = message(err)
    await fetchAll()
    failure.value = errMsg
  }
  finally { busy.value = false }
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
    await refreshSelected(p.pluginId)
    detailView.value = 'overview'
    notice.value = '已更新版本 ' + v.version + ' 的能力授权。'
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
    await refreshSelected(p.pluginId)
    notice.value = '设置已保存至修订 #' + res.settings.revision + '。'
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
    await refreshSelected(p.pluginId)
    openSettings()
    notice.value = '已恢复历史修订 #' + rev + '，生成新修订 #' + res.settings.revision + '。'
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
    await refreshSelected(p.pluginId)
    testResult.value = '只读健康检查通过，耗时 ' + res.durationMs + ' 毫秒。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function runLifecycle(action: 'enable' | 'disable' | 'isolate' | 'upgrade' | 'uninstall') {
  const p = selected.value
  if (!p || busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    let nextNotice = ''
    if (action === 'enable') {
      const body: Record<string, unknown> = { pluginId: p.pluginId, version: targetVersion.value }
      if (p.kind === 'theme') body.areas = selectedAreas.value
      await api('admin/plugins/enable', body)
      nextNotice = p.kind === 'theme' ? '主题已通过检查并生效。' : '插件已通过检查并启用。'
    } else if (action === 'disable') {
      await api('admin/plugins/disable', { pluginId: p.pluginId })
      nextNotice = '插件已停用，授权已撤销。'
    } else if (action === 'isolate') {
      await api('admin/plugins/isolate', { pluginId: p.pluginId })
      nextNotice = '插件已隔离，调用与授权已阻断。'
    } else if (action === 'upgrade') {
      await api('admin/plugins/upgrade', {
        pluginId: p.pluginId, version: upgradeTarget.value, approveCapabilities: approveCaps.value,
      })
      targetVersion.value = upgradeTarget.value
      nextNotice = '已切换至版本 ' + upgradeTarget.value + '。'
    } else if (action === 'uninstall') {
      await api('admin/plugins/uninstall', { pluginId: p.pluginId, purgeData: purgeData.value })
      nextNotice = purgeData.value ? '插件已卸载并清除私有 KV 与无引用凭据。' : '插件已卸载，配置历史与审计已保留。'
    }
    await announceAppearance()
    marketRevision.value++
    if (action !== 'uninstall' && detailOpen.value) await refreshSelected(p.pluginId)
    await fetchAll()
    if (action === 'upgrade') detailView.value = 'overview'
    if (action === 'uninstall') detailOpen.value = false
    notice.value = nextNotice
  } catch (err) {
    if (err instanceof ApiError && err.message === 'capability_approval_required') {
      requiredNewCaps.value = (err.data.added as string[]) ?? []
    }
    error.value = message(err)
  } finally { busy.value = false }
}

async function submitReplay() {
  const d = replayTarget.value
  if (!d || busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    await api('admin/plugins/events/replay', { eventId: d.eventId, pluginId: d.pluginId })
    await fetchAll()
    replayOpen.value = false
    notice.value = '事件 ' + d.eventId + ' 已重新入队。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function refreshSelected(pluginId: string) {
  try {
    const res = await api<{ plugins: PluginItem[] }>('admin/plugins?id=' + encodeURIComponent(pluginId))
    if (res.plugins[0]) {
      selected.value = res.plugins[0]
      if (!selected.value.versions.some(v => v.version === targetVersion.value)) {
        targetVersion.value = selected.value.activeVersion || selected.value.versions[0]?.version || ''
      }
    }
  } catch (err) { failure.value = message(err) }
}

function targetOf(p: PluginItem) {
  return p.versions.find(v => v.version === (p.activeVersion || p.versions[0]?.version))
}
async function quickAction(p: PluginItem, action: 'enable' | 'disable' | 'upgrade' | 'uninstall') {
  if (busy.value) return
  await openPlugin(p)
  if (!detailOpen.value || selected.value?.pluginId !== p.pluginId) return
  if (action === 'upgrade') { openUpgrade(); return }
  if (action === 'uninstall') { purgeData.value = false; error.value = ''; detailView.value = 'uninstall'; return }
  await runLifecycle(action)
}

function syncHash() {
  if (location.hash === '#tab=themes') tab.value = 'themes'
}
onMounted(() => {
  window.addEventListener('hashchange', syncHash)
  void load()
})
onUnmounted(() => {
  window.removeEventListener('hashchange', syncHash)
})
</script>

<template>
  <div class="page stack">
    <PageHeader :title="tab === 'themes' ? '主题管理' : tab === 'market' ? '插件市场' : tab === 'updates' ? '插件更新' : '插件宿主管理'"
      :subtitle="tab === 'themes' ? '按首页、用户中心与管理后台独立选择和切换主题' : '管理插件版本、授权与运行状态'">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="marketRevision++; load()">刷新</PillButton>
        <PillButton icon="upload" :disabled="busy" @click="error = ''; importOpen = true">离线导入</PillButton>
      </template>
    </PageHeader>
    <Segments v-model="tab" class="tabs" label="插件管理视图" :options="[
      { value: 'installed', label: '已安装 (' + plugins.length + ')', icon: 'layers' },
      { value: 'themes', label: '主题管理', icon: 'sliders' },
      { value: 'market', label: '市场', icon: 'shop' },
      { value: 'updates', label: '待处理更新', icon: 'refresh' },
      { value: 'trust', label: '信任根与端点', icon: 'shield' },
      { value: 'events', label: '事件队列（隔离 ' + deliveries.filter(d => d.state === 'isolated').length + '）', icon: 'activity' },
    ]" />
    <p v-if="notice" role="status" class="notice small">{{ notice }}</p>
    <Card v-if="failure || !loaded">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>

    <ThemeManager v-else-if="tab === 'themes'" :themes="installedThemes" :bindings="themeBindings" :parent-busy="busy"
      @changed="load" @preview="previewThemeById" @manage="managePluginById"
      @import="error = ''; importOpen = true" @market="tab = 'market'" />
    <Market v-else-if="tab === 'market' || tab === 'updates'" :updates="tab === 'updates'" :revision="marketRevision"
      :parent-busy="busy" :keys="trustKeys" :endpoints="endpoints" :kinds="kindLabels" :cap-labels="capLabels" @changed="load" @upgrade="reviewUpgrade" />
    <template v-else-if="tab === 'installed'">
      <PluginSlots v-if="!detailOpen" name="admin.plugin.settings" />
      <form class="filter-bar" @submit.prevent="load">
        <label>插件类型
          <select v-model="kindFilter">
            <option value="">全部类型</option>
            <option v-for="(label, key) in kindLabels" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
      </form>
      <Card v-if="!filteredPlugins.length">
        <LoadState state="empty" :title="kindFilter ? '暂无匹配的插件' : '暂无已安装插件'" />
      </Card>
      <div v-else class="card-grid">
        <Card v-for="(p, i) in filteredPlugins" :key="p.pluginId" :entrance="i" class="plugin-card">
          <template #title>
            <Icon :name="p.kind === 'theme' ? 'sliders' : p.kind === 'payment' ? 'wallet' : p.kind === 'upstream' ? 'upstream' : 'puzzle'" module />
            <span>{{ p.name }}</span>
          </template>
          <template #action><StatusBadge :status="pluginBadge(p.state)" :label="stateLabels[p.state] ?? p.state" /></template>
          <div class="stack">
            <div class="row spread">
              <span class="mono secondary">{{ p.pluginId }}</span>
              <span class="mono">{{ p.activeVersion || p.versions[0]?.version || '未启用' }}</span>
            </div>
            <dl class="kv-list">
              <div><dt>类型 / 发布者</dt><dd>{{ kindLabels[p.kind] ?? p.kind }} · {{ p.publisher }}</dd></div>
              <div><dt>许可 / 版本</dt><dd>{{ p.license }} · {{ p.versions.length }} 版</dd></div>
              <div>
                <dt>签名核验</dt>
                <dd>
                  <StatusBadge v-if="targetOf(p)?.signatureVerified" status="normal" icon="shield" label="已验签" />
                  <StatusBadge v-else status="unpaid" label="未验签" />
                </dd>
              </div>
              <div><dt>运行指标</dt><dd class="mono">{{ p.lastDurationMs }} 毫秒 · 连续失败 {{ p.consecutiveFailures }} 次</dd></div>
              <div v-if="p.kind === 'theme'"><dt>适用区域</dt><dd>{{ formatThemeAreas(p.supportedAreas) }}</dd></div>
              <div v-if="p.kind === 'theme'"><dt>应用区域</dt><dd><strong>{{ p.themeAreas?.map(a => areaLabels[a as ThemeArea] ?? a).join('、') || '未应用' }}</strong></dd></div>
            </dl>
            <p v-for="v in p.versions.filter(x => x.revoked)" :key="v.version" role="alert" class="alert-note">
              版本 {{ v.version }} 或密钥已撤销，请停用或升级。
            </p>
            <p v-if="p.circuitOpenUntil" role="alert" class="alert-note">熔断中，截止 {{ localDate(p.circuitOpenUntil) }}</p>
            <p v-if="p.lastError" class="error-note mono">最近异常：{{ p.lastError }}</p>
          </div>
          <template #footer>
            <PillButton variant="secondary" size="small" icon="sliders" :disabled="busy" @click="openPlugin(p)">管理插件</PillButton>
            <div class="row">
              <PillButton v-if="p.state !== 'enabled' && p.state !== 'draining'" variant="ghost" size="small" icon="power"
                :disabled="busy || !session?.account.recent || targetOf(p)?.revoked" @click="quickAction(p, 'enable')">启用</PillButton>
              <PillButton v-if="p.state === 'enabled'" variant="ghost" size="small" icon="pause"
                :disabled="busy || !session?.account.recent" @click="quickAction(p, 'disable')">停用</PillButton>
              <PillButton v-if="p.state === 'enabled' && p.versions.length > 1" variant="ghost" size="small" icon="refresh"
                :disabled="busy" @click="quickAction(p, 'upgrade')">升级</PillButton>
              <PillButton v-if="p.state !== 'enabled' && p.state !== 'draining'" variant="ghost" size="small" icon="trash"
                :disabled="busy" @click="quickAction(p, 'uninstall')">卸载插件</PillButton>
            </div>
          </template>
        </Card>
      </div>
    </template>

    <template v-else-if="tab === 'trust'">
      <div class="bento-grid">
      <Card :entrance="0" class="span-6">
        <template #title>
          <Icon name="shield" module />签名信任根
          <HintIcon label="信任根说明" text="导入前请登记发布者的 Ed25519 公钥，测试密钥仅限演示站。" />
        </template>
        <template #action>
          <PillButton variant="secondary" :disabled="busy" @click="trustForm = 'key'; keyId = keyPublisher = keyPubBase64 = keyNote = ''; keyIsTest = false; error = ''; trustSheet = true">登记信任根</PillButton>
        </template>
        <p v-if="!demoMode" role="alert">正式站禁用测试密钥和未签名的插件包。</p>
        <LoadState v-if="!trustKeys.length" state="empty" title="尚未登记信任根" />
        <div v-for="k in trustKeys" :key="k.id" class="detail stack small">
          <div class="row spread">
            <strong class="mono">{{ k.keyId }}</strong>
            <div class="row">
              <StatusBadge v-if="k.isTestKey" status="unpaid" label="测试密钥" />
              <StatusBadge :status="k.status === 'active' ? 'normal' : 'terminated'" :label="k.status === 'active' ? '有效' : '已撤销'" />
            </div>
          </div>
          <span class="secondary">发布者 {{ k.publisher }} · 登记于 {{ localDate(k.createdAt) }}</span>
          <span class="mono secondary key-value">{{ k.publicKey }}</span>
          <div v-if="k.status === 'active'" class="form-actions">
            <PillButton variant="outline" :disabled="busy || !session?.account.recent" @click="revokeKey(k)">撤销公钥</PillButton>
          </div>
        </div>
        <Reauth v-if="trustKeys.some(k => k.status === 'active') && !session?.account.recent" />
      </Card>

      <Card :entrance="1" class="span-6">
        <template #title>
          <Icon name="monitor" module />授权出站端点
          <HintIcon label="出站端点说明" text="插件只能选择管理员批准的 HTTPS 端点。" />
        </template>
        <template #action>
          <PillButton variant="secondary" :disabled="busy" @click="trustForm = 'endpoint'; epId = epName = epUrl = ''; error = ''; trustSheet = true">新增端点</PillButton>
        </template>
        <LoadState v-if="!endpoints.length" state="empty" title="暂无授权端点" />
        <div v-for="e in endpoints" :key="e.id" class="detail row spread small">
          <div class="stack">
            <strong>{{ e.name }}（<span class="mono">{{ e.id }}</span>）</strong>
            <span class="mono secondary">{{ e.baseUrl }}</span>
          </div>
          <StatusBadge :status="e.status === 'enabled' ? 'normal' : 'suspended'" :label="e.status === 'enabled' ? '已启用' : '已停用'" />
        </div>
      </Card>
      </div>
    </template>

    <template v-else>
      <form class="filter-bar" @submit.prevent="load">
        <label>投递状态
          <select v-model="eventStateFilter">
            <option value="">全部状态</option>
            <option v-for="(label, key) in deliveryLabels" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
        <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选</PillButton>
      </form>
      <Card v-if="!deliveries.length">
        <LoadState state="empty" title="暂无插件事件投递" />
      </Card>
      <div v-else class="card-grid">
        <Card v-for="d in deliveries" :key="d.eventId + d.pluginId" class="event-card">
          <template #title><Icon name="activity" module />{{ eventLabels[d.type] ?? d.type }}</template>
          <template #action><StatusBadge :status="deliveryBadge(d.state)" :label="deliveryLabels[d.state] ?? d.state" /></template>
          <div class="stack">
            <span class="mono small">事件 {{ d.eventId }}</span>
            <div class="row spread small secondary">
              <span class="mono">{{ d.pluginId }} · {{ d.handler }}</span>
              <span>序号 #{{ d.sequence }} · {{ d.attempts }} 次尝试</span>
            </div>
            <p class="mono small secondary key-value">聚合 {{ d.aggregateId }}</p>
            <p v-if="d.lastError" role="alert" class="alert-note">最近失败：{{ d.lastError }}</p>
          </div>
          <template v-if="d.state === 'isolated' || d.state === 'queued'" #footer>
            <PillButton variant="secondary" icon="refresh" :disabled="busy" @click="replayTarget = d; error = ''; replayOpen = true">人工重放</PillButton>
          </template>
        </Card>
      </div>
    </template>
  </div>

  <!-- Offline Import Sheet -->
  <Sheet v-model="importOpen" title="离线导入">
    <form class="trade stack" @submit.prevent="submitImport">
      <div class="row">
        <h3>签名插件包</h3>
        <HintIcon label="离线导入说明" text="导入时核验包完整性、清单、依赖和 Ed25519 签名，不执行插件代码。" />
      </div>
      <div class="row">
        <input ref="pkgInput" hidden aria-label="选择插件包 ZIP" type="file" accept=".zip,application/zip" @change="onZipPicked" />
        <PillButton variant="secondary" icon="upload" @click="pkgInput?.click()">选择插件包 ZIP</PillButton>
        <span class="form-help" aria-live="polite">{{ pkgFileName || '未选择文件' }}</span>
      </div>
      <Field v-model="pkgBase64" label="或粘贴插件包 Base64" />
      <Field v-model="envelopeText" type="multiline" label="签名信封 JSON" rows="5" required />
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="form-actions">
        <PillButton type="submit" :loading="busy" :disabled="!pkgBase64.trim() || !envelopeText.trim() || !session?.account.recent">核验并导入</PillButton>
      </div>
    </form>
  </Sheet>

  <!-- Trust Key / Endpoint Sheet -->
  <Sheet v-model="trustSheet" :title="trustForm === 'key' ? '登记 Ed25519 信任根' : '新增授权 HTTPS 端点'">
    <form class="trade stack" @submit.prevent="submitTrust">
      <template v-if="trustForm === 'key'">
        <Field v-model="keyId" label="密钥编号" required maxlength="64" />
        <Field v-model="keyPublisher" label="发布者" required maxlength="96" />
        <Field v-model="keyPubBase64" label="Ed25519 公钥（32 字节 Base64）" required />
        <Field v-model="keyNote" label="备注（可选）" maxlength="256" />
        <label v-if="demoMode" class="row"><input v-model="keyIsTest" type="checkbox" />仅用于演示测试</label>
      </template>
      <template v-else>
        <Field v-model="epId" label="端点标识 ID" required maxlength="64" />
        <Field v-model="epName" label="显示名称" required maxlength="96" />
        <Field v-model="epUrl" label="HTTPS 地址" required />
      </template>
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="form-actions">
        <PillButton type="submit" :loading="busy" :disabled="!session?.account.recent">保存</PillButton>
      </div>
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
              {{ v.version }}{{ v.version === selected.activeVersion ? '（当前启用）' : '' }}
            </option>
          </select>
        </label>
        <dl v-if="activeOrLatestVersion" class="detail detail-kv">
          <div class="detail-row">
            <dt>版本</dt>
            <dd class="mono">{{ activeOrLatestVersion.version }}</dd>
          </div>
          <div class="detail-row">
            <dt>API 版本</dt>
            <dd class="mono">{{ activeOrLatestVersion.manifest.api }}</dd>
          </div>
          <div class="detail-row">
            <dt>核心版本</dt>
            <dd class="mono">{{ activeOrLatestVersion.manifest.core }}</dd>
          </div>
          <div class="detail-row">
            <dt>签名密钥</dt>
            <dd class="mono">{{ activeOrLatestVersion.keyId || '无' }}（{{ activeOrLatestVersion.signatureVerified ? '已验签' : '未验签' }}）</dd>
          </div>
          <div class="detail-row">
            <dt>SHA-256</dt>
            <dd class="mono digest-value">{{ activeOrLatestVersion.digest || '—' }}</dd>
          </div>
          <div v-if="selected.kind === 'theme'" class="detail-row">
            <dt>适用区域</dt>
            <dd>{{ formatThemeAreas(activeOrLatestVersion.supportedAreas ?? selected.supportedAreas) }}</dd>
          </div>
          <div class="detail-row">
            <dt>声明能力</dt>
            <dd>{{ activeOrLatestVersion.manifest.capabilities.map(c => capLabels[c] || c).join('、') || '无' }}</dd>
          </div>
          <div class="detail-row">
            <dt>已授权限</dt>
            <dd>{{ activeOrLatestVersion.grants.map(c => capLabels[c] || c).join('、') || '尚未批准' }}</dd>
          </div>
          <div v-if="activeOrLatestVersion.manifest.hooks.length" class="detail-row">
            <dt>同步钩子</dt>
            <dd>{{ activeOrLatestVersion.manifest.hooks.map(h => (hookLabels[h.name] ?? h.name) + '（优先级 ' + h.priority + '）').join('、') }}</dd>
          </div>
          <div v-if="activeOrLatestVersion.manifest.events.length" class="detail-row">
            <dt>事件订阅</dt>
            <dd>{{ activeOrLatestVersion.manifest.events.map(e => eventLabels[e.type] ?? e.type).join('、') }}</dd>
          </div>
        </dl>

        <p v-if="activeOrLatestVersion?.revoked" role="alert">此版本已撤销，请选择其他版本。</p>
        <template v-if="selected.kind === 'theme'">
          <div class="stack">
            <div class="row">
              <span class="small"><strong>应用区域</strong></span>
              <HintIcon label="应用区域说明" text="勾选此主题生效的区域；如需分别切换各区域主题或恢复默认，可前往「主题管理」标签页。" />
            </div>
            <div class="row">
              <label v-for="a in themeAreas" :key="a.key" class="row">
                <input v-model="selectedAreas" type="checkbox" :value="a.key" />
                <span>{{ a.shortLabel }}</span>
              </label>
            </div>
          </div>
          <div class="form-actions">
            <PillButton variant="secondary" :disabled="busy" @click="previewTheme">安全预览</PillButton>
            <PillButton v-if="selected.state === 'enabled' && targetVersion === selected.activeVersion" :disabled="!session?.account.recent || !selectedAreas.length || activeOrLatestVersion?.revoked"
              :loading="busy" @click="runLifecycle('enable')">应用主题区域</PillButton>
          </div>
        </template>
        <Reauth v-if="!session?.account.recent" />
        <div class="form-actions">
          <PillButton variant="secondary" icon="check" :disabled="busy" @click="openGrants">能力授权</PillButton>
          <PillButton v-if="activeOrLatestVersion?.settingsSchema" variant="secondary" icon="sliders" :disabled="busy" @click="openSettings">插件设置</PillButton>
          <PillButton variant="secondary" icon="monitor" :loading="busy" @click="runReadOnlyTest">只读测试</PillButton>
        </div>
        <div class="form-actions">
          <PillButton v-if="selected.state === 'enabled' || selected.state === 'installed'" variant="outline" icon="alert" :loading="busy" :disabled="!session?.account.recent" @click="runLifecycle('isolate')">紧急隔离</PillButton>
          <PillButton v-if="selected.state !== 'enabled' && selected.state !== 'draining'" variant="outline" icon="close" :disabled="busy" @click="purgeData = false; error = ''; detailView = 'uninstall'">卸载</PillButton>
          <PillButton v-if="selected.state === 'enabled'" variant="secondary" icon="pause" :loading="busy" :disabled="!session?.account.recent" @click="runLifecycle('disable')">排空并停用</PillButton>
          <PillButton v-if="selected.state === 'enabled' && selected.versions.length > 1" icon="refresh" :disabled="busy" @click="openUpgrade">升级版本</PillButton>
          <PillButton v-if="selected.state !== 'enabled' && selected.state !== 'draining'" icon="power" :loading="busy"
            :disabled="!session?.account.recent || activeOrLatestVersion?.revoked || (selected.kind === 'theme' && !selectedAreas.length)"
            @click="runLifecycle('enable')">启用插件</PillButton>
        </div>

        <details v-if="selected.invocations?.length" class="detail">
          <summary>最近调用（{{ selected.invocations.length }}）</summary>
          <div v-for="inv in selected.invocations" :key="inv.id" class="small detail">
            <div class="row spread">
              <strong>{{ callLabels[inv.operation] ?? inv.operation }}（{{ inv.version }}）</strong>
              <span>{{ outcomeLabels[inv.outcome] ?? inv.outcome }} · {{ inv.durationMs }} 毫秒</span>
            </div>
            <span class="secondary">{{ localDate(inv.occurredAt) }}{{ inv.safeMessage ? ' · ' + inv.safeMessage : '' }}</span>
          </div>
        </details>
      </template>

      <template v-else-if="detailView === 'grants' && activeOrLatestVersion">
        <div class="row">
          <h3>能力授权</h3>
          <HintIcon label="授权说明" text="仅插件声明、管理员批准且调用场景允许的权限生效。" />
        </div>
        <label v-for="c in activeOrLatestVersion.manifest.capabilities" :key="c" class="row">
          <input v-model="selectedGrants" type="checkbox" :value="c" />
          <span>{{ capLabels[c] || c }}</span>
        </label>
        <Reauth />
        <div class="form-actions">
          <PillButton variant="secondary" @click="detailView = 'overview'">返回</PillButton>
          <PillButton :loading="busy" :disabled="!session?.account.recent" @click="saveGrants">保存授权</PillButton>
        </div>
      </template>

      <template v-else-if="detailView === 'settings' && activeOrLatestVersion?.settingsSchema">
        <div class="row spread small secondary">
          <span>当前修订 #{{ expectedRev }}</span>
          <span>配置格式版本 {{ activeOrLatestVersion.settingsVersion }}</span>
        </div>
        <PluginSlots name="admin.plugin.settings" />
        <form class="stack" @submit.prevent="saveSettings">
          <template v-for="([field, prop], i) in schemaEntries" :key="field">
            <h3 v-if="prop['x-ui']?.group && prop['x-ui'].group !== schemaEntries[i-1]?.[1]['x-ui']?.group" class="group">{{ prop['x-ui'].group }}</h3>
            <div class="setting">
              <label v-if="!prop['x-secret'] && prop['x-ui']?.widget === 'authorized-endpoint'" class="stack">
                {{ prop['x-ui']?.label || prop.title || field }}{{ isConditionallyRequired(field) ? ' *' : '' }}
                <select v-model="formValues[field]" :required="isConditionallyRequired(field)">
                  <option value="">请选择已授权 HTTPS 端点</option>
                  <option v-for="ep in endpoints.filter(e => e.status === 'enabled')" :key="ep.id" :value="ep.id">{{ ep.name }}（{{ ep.id }}）</option>
                </select>
              </label>
              <div v-else-if="prop['x-secret']" class="stack">
                <Field v-model="formSecrets[field]" type="password"
                  :label="(prop['x-ui']?.label || prop.title || field) + (selected.settings?.secrets[field]?.configured ? '（留空保留）' : isConditionallyRequired(field) ? ' *' : '')"
                  :required="isConditionallyRequired(field) && !selected.settings?.secrets[field]?.configured"
                  autocomplete="off" />
                <span v-if="selected.settings?.secrets[field]?.configured" class="form-help">
                  凭据已加密保存 · 更新于 {{ localDate(selected.settings.secrets[field].rotatedAt!) }}
                </span>
              </div>
              <label v-else-if="prop.enum" class="stack">
                {{ prop['x-ui']?.label || prop.title || field }}{{ isConditionallyRequired(field) ? ' *' : '' }}
                <select v-model="formValues[field]" :required="isConditionallyRequired(field)">
                  <option v-for="opt in prop.enum" :key="opt" :value="opt">{{ opt === 'mapped' ? '按映射' : opt === 'fixed' ? '固定' : opt }}</option>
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
              <HintIcon v-if="prop.description" :label="(prop['x-ui']?.label || prop.title || field) + '说明'" :text="prop.description" />
            </div>
          </template>

          <div v-if="conflictDiff.length" class="stack detail small" role="alert">
            <strong>设置已被其他人修改</strong>
            <div v-for="d in conflictDiff" :key="d.field">
              <span class="mono">{{ d.field }}</span>：{{ d.secret ? '凭据已变更' : JSON.stringify(d.current) + ' → ' + JSON.stringify(d.next) }}
            </div>
          </div>

          <Reauth />
          <div class="form-actions">
            <PillButton variant="secondary" :loading="busy" @click="runReadOnlyTest">只读测试</PillButton>
            <PillButton variant="ghost" @click="detailView = 'overview'">返回</PillButton>
            <PillButton type="submit" :loading="busy" :disabled="!session?.account.recent">保存设置</PillButton>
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
        <div class="stack field-label">
          <div class="row">
            <label for="upgrade-target">目标版本</label>
            <HintIcon label="升级说明" :text="selected.kind === 'theme'
              ? '核验主题与权限后切换版本，失败时保留旧版。'
              : '升级前备份数据和设置，迁移或检查失败时自动回退。'" />
          </div>
          <select id="upgrade-target" v-model="upgradeTarget">
            <option v-for="v in selected.versions.filter(x => x.version !== selected?.activeVersion)" :key="v.version" :value="v.version" :disabled="v.revoked">{{ v.version }}</option>
          </select>
        </div>
        <p class="small">新增权限　{{ upgradeDiff.added.map(c => capLabels[c] ?? c).join('、') || '无' }}</p>
        <p class="small">移除权限　{{ upgradeDiff.removed.map(c => capLabels[c] ?? c).join('、') || '无' }}</p>
        <div v-if="requiredNewCaps.length" class="stack detail">
          <strong class="small">请逐项批准新增权限</strong>
          <label v-for="c in requiredNewCaps" :key="c" class="row">
            <input v-model="approveCaps" type="checkbox" :value="c" />
            <span>{{ capLabels[c] || c }}</span>
          </label>
        </div>
        <Reauth />
        <div class="form-actions">
          <PillButton variant="secondary" @click="detailView = 'overview'">返回</PillButton>
          <PillButton :loading="busy" :disabled="!upgradeTarget || !session?.account.recent || selected.versions.find(v => v.version === upgradeTarget)?.revoked" @click="runLifecycle('upgrade')">验证并切换版本</PillButton>
        </div>
      </template>

      <template v-else-if="detailView === 'uninstall'">
        <p role="alert">确认卸载「{{ selected.name }}」？仍有关联实例、未决操作或依赖时无法卸载。</p>
        <label class="row"><input v-model="purgeData" type="checkbox" />同时清除私有 KV 数据与无引用凭据</label>
        <Reauth />
        <div class="form-actions">
          <PillButton variant="secondary" @click="detailView = 'overview'">取消</PillButton>
          <PillButton variant="danger" :loading="busy" :disabled="!session?.account.recent" @click="runLifecycle('uninstall')">确认卸载</PillButton>
        </div>
      </template>
    </div>
  </Sheet>

  <!-- Event Replay Sheet -->
  <Sheet v-model="replayOpen" title="重放事件">
    <div v-if="replayTarget" class="trade stack">
      <div class="row">
        <span class="mono">事件 {{ replayTarget.eventId }}</span>
        <HintIcon label="重放说明" text="重放保留原事件 ID，订阅插件按 ID 去重。" />
      </div>
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="form-actions">
        <PillButton :loading="busy" :disabled="!session?.account.recent" @click="submitReplay">确认重放</PillButton>
      </div>
    </div>
  </Sheet>
</template>

<style scoped>
.notice { color: var(--success) }
.tabs { border-radius: var(--radius-card) }
.tabs :deep(label) { border-radius: var(--radius-pill) }
@container (width < 52rem) {
  .tabs { grid-auto-flow: row; grid-template-columns: repeat(3, minmax(0, 1fr)) }
}
@container (width < 26rem) {
  .tabs { grid-template-columns: repeat(2, minmax(0, 1fr)) }
}
.filter-bar > :only-child { grid-column: 1 / -1 }
.plugin-card, .event-card:has(> footer) { grid-template-rows: auto 1fr auto }
.kv-list { margin: 0; display: grid; gap: var(--space-sm); align-content: start; font: var(--body-small) }
.kv-list > div { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: var(--space-xs) var(--space-md); padding-bottom: var(--space-sm); border-bottom: var(--line) solid var(--divider) }
.kv-list > div:last-child { border-bottom: 0; padding-bottom: 0 }
.kv-list dt { color: var(--text-secondary); flex: none }
.kv-list dd { margin: 0; text-align: right; min-width: 0; overflow-wrap: anywhere }
.detail {
  padding: var(--space-md); border-radius: var(--radius-control);
  background: var(--well); border: 1px solid var(--border);
}
.detail-kv {
  margin: 0;
  padding: var(--space-md) var(--space-lg);
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  column-gap: var(--space-lg);
  font: var(--body-small);
}
.detail-row {
  grid-column: 1 / -1;
  display: grid;
  grid-template-columns: subgrid;
  align-items: baseline;
  padding-block: var(--space-sm);
  border-top: var(--line) solid var(--divider);
}
.detail-row:first-child { padding-top: 0; border-top: 0 }
.detail-row:last-child { padding-bottom: 0 }
.detail-row dt { color: var(--text-secondary); white-space: nowrap }
.detail-row dd { margin: 0; min-width: 0; text-align: left; overflow-wrap: anywhere; color: var(--text-primary) }
.digest-value { word-break: break-all }
.key-value { font: var(--code); word-break: break-all }
[role=alert] {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  font: var(--body-small);
}
.error-note { color: var(--text-secondary); font: var(--code); margin: 0 }
.group { padding-top: var(--space-md); border-top: 1px solid var(--divider); font: var(--section-title) }
label.stack, .field-label { gap: var(--field-gap) }
.setting { display: grid; grid-template-columns: minmax(0, 1fr); align-items: center; column-gap: var(--space-xs) }
.setting:has(.hint-icon) { grid-template-columns: minmax(0, 1fr) auto }
label:has(input[type=checkbox]) { min-height: var(--touch); cursor: pointer }
summary { min-height: var(--touch); cursor: pointer; font: var(--button); color: var(--link) }
details.detail summary { margin: calc(-1 * var(--space-md)) 0; padding-block: var(--space-sm) }
input[type=checkbox] { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
</style>
