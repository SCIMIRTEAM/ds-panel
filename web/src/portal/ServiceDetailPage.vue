<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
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
import type { IconName } from '../ui/icons'
import { api, message } from './api'
import {
  cycles, localDate, money, serviceBadge, servicePowerLabel, serviceStatuses, suspendReasons,
  type InstanceLogItem, type MetricPoint, type MonitorResponse, type Order, type OsImage, type Service, type Wallet,
} from './commerce'

const props = defineProps<{ id: string }>()

type SheetKind = '' | 'power-confirm' | 'password' | 'reinstall' | 'vnc' | 'renew'
type MetricKey = 'cpu' | 'memory' | 'disk' | 'net'
type SeriesDef = { key: string; label: string; alt?: boolean }

const metricDefs: { key: MetricKey; title: string; series: SeriesDef[]; yMax?: number }[] = [
  { key: 'cpu', title: 'CPU', series: [{ key: 'cpu', label: 'CPU 使用率' }], yMax: 100 },
  { key: 'memory', title: '内存', series: [{ key: 'memory', label: '内存使用率' }], yMax: 100 },
  { key: 'disk', title: '磁盘读写', series: [{ key: 'read', label: '读取' }, { key: 'write', label: '写入', alt: true }] },
  { key: 'net', title: '流量', series: [{ key: 'in', label: '流入' }, { key: 'out', label: '流出', alt: true }] },
]
const rangeOptions = [
  { value: '1h' as const, label: '1小时' },
  { value: '24h' as const, label: '24小时' },
  { value: '7d' as const, label: '7天' },
]
const powerActionMeta: Record<string, { label: string; icon: IconName }> = {
  on: { label: '开机', icon: 'power' },
  off: { label: '关机', icon: 'power' },
  reboot: { label: '重启', icon: 'refresh' },
  hard_off: { label: '强制关机', icon: 'power' },
  hard_reboot: { label: '强制重启', icon: 'refresh' },
}

const service = ref<Service>()
const loading = ref(true)
const failure = ref('')
const busy = ref(false)
const notice = ref('')
const error = ref('')
const showPw = ref(false)
const moreOpen = ref(false)
const moreWrap = ref<HTMLElement>()
const sheet = ref<SheetKind>('')
const range = ref<'1h' | '24h' | '7d'>('1h')
const monitorLoading = ref(false)
const monitorUnavailable = ref(false)
const charts = ref<Partial<Record<MetricKey, MonitorResponse>>>({})
const units = ref<Partial<Record<MetricKey, string>>>({})
const logs = ref<InstanceLogItem[]>([])

const pendingPower = ref('')
const password1 = ref('')
const password2 = ref('')
const forceConfirm = ref(false)
const osList = ref<OsImage[]>([])
const osID = ref('')
const osLoading = ref(false)
const reinstallPw = ref('')
const reinstallConfirm = ref(false)
const vncLoading = ref(false)
const vncInfo = ref<{ mode: string; url?: string; path?: string; password?: string }>()
const renewCycle = ref<Service['cycle']>('month')
const renewOrder = ref<Order>()
const wallet = ref<Wallet>()
let requestKey = ''
let noticeTimer: ReturnType<typeof setTimeout> | undefined
let powerTimer: ReturnType<typeof setTimeout> | undefined
const timers = new Set<ReturnType<typeof setTimeout>>()

const primaryIP = computed(() => service.value?.ip || service.value?.ips?.[0] || '')
const extraIPs = computed(() => (service.value?.ips ?? []).filter(ip => ip && ip !== primaryIP.value))
const primaryActions = computed(() => (['on', 'off', 'reboot'] as const).filter(a => hasAction(a)).map(a => ({ id: a, ...powerActionMeta[a] })))
const menuActions = computed(() => {
  const items: { id: string; label: string; desc: string; icon: IconName }[] = []
  if (hasAction('hard_off')) items.push({ id: 'hard_off', label: '强制关机', desc: '立即断电，可能丢失未保存数据', icon: 'power' })
  if (hasAction('hard_reboot')) items.push({ id: 'hard_reboot', label: '强制重启', desc: '强制重新启动系统', icon: 'refresh' })
  if (hasAction('reinstall')) items.push({ id: 'reinstall', label: '重装系统', desc: '更换或重装操作系统，清空系统盘', icon: 'download' })
  if (hasAction('crack_pass')) items.push({ id: 'crack_pass', label: '重置密码', desc: '设置新的登录密码', icon: 'key' })
  if (hasAction('vnc')) items.push({ id: 'vnc', label: 'VNC 控制台', desc: '打开远程控制台', icon: 'monitor' })
  return items
})
const powerBusy = computed(() => !!service.value?.power?.busy || !!service.value?.activeOperation)
const isDead = computed(() => ['terminated', 'terminating'].includes(service.value?.status || ''))
const canRenew = computed(() => {
  const s = service.value
  return !!s?.remoteId && !['terminated', 'terminating', 'provisioning'].includes(s.status)
})
const shortage = computed(() => {
  if (!wallet.value || !renewOrder.value) return ''
  const delta = BigInt(renewOrder.value.amountMinor) - BigInt(wallet.value.availableMinor)
  return delta > 0n ? money(delta.toString(), renewOrder.value.currency) : ''
})

function hasAction(id: string) {
  return !!service.value?.actions?.includes(id)
}

function setNotice(text: string) {
  notice.value = text
  clearTimeout(noticeTimer)
  noticeTimer = setTimeout(() => { notice.value = '' }, 4000)
}

async function copyText(value: string) {
  if (!value) return
  try {
    await navigator.clipboard.writeText(value)
  } catch {
    const area = document.createElement('textarea')
    area.value = value
    area.style.position = 'fixed'
    area.style.opacity = '0'
    document.body.appendChild(area)
    area.select()
    document.execCommand('copy')
    area.remove()
  }
  setNotice('已复制到剪贴板')
}

function memParts(mb?: number) {
  if (!mb) return { value: '—', unit: '' }
  if (mb >= 1024) return { value: String(Math.round(mb / 102.4) / 10), unit: '吉字节' }
  return { value: String(mb), unit: '兆字节' }
}

function specItems(s: Service) {
  const mem = memParts(s.memoryMB)
  return [
    { label: 'CPU', value: s.cpu ? String(s.cpu) : '—', unit: s.cpu ? '核' : '', icon: 'layers' as IconName },
    { label: '内存', value: mem.value, unit: mem.unit, icon: 'layers' as IconName },
    { label: '系统盘', value: s.diskGB ? String(s.diskGB) : '—', unit: s.diskGB ? '吉字节' : '', icon: 'server' as IconName },
    { label: '数据盘', value: s.dataDiskGB ? String(s.dataDiskGB) : '—', unit: s.dataDiskGB ? '吉字节' : '', icon: 'package' as IconName },
    { label: '带宽', value: s.bandwidthMbps ? String(s.bandwidthMbps) : '—', unit: s.bandwidthMbps ? '兆' : '', icon: 'activity' as IconName },
    { label: 'IP 数量', value: s.ipCount ? String(s.ipCount) : '—', unit: s.ipCount ? '个' : '', icon: 'globe' as IconName },
  ]
}

function cleanUnit(unit: string) {
  if (unit === 'KB/s') return '千字节/秒'
  if (unit === 'Mbps') return '兆比特/秒'
  return unit || ''
}

async function loadDetail(initial = false) {
  if (initial) loading.value = true
  failure.value = ''
  try {
    const res = await api<Service & { service?: Service }>('services/' + props.id)
    const s = res.service ?? res
    service.value = s
    renewCycle.value = s.cycle
  } catch (err) {
    failure.value = message(err)
  } finally {
    if (initial) loading.value = false
  }
}

async function loadLogs() {
  try {
    const res = await api<{ items: InstanceLogItem[] }>('services/' + props.id + '/logs')
    logs.value = res.items ?? []
  } catch { logs.value = [] }
}

async function loadMonitors() {
  if (service.value?.capabilities && service.value.capabilities.monitor === false) {
    monitorUnavailable.value = true
    charts.value = {}
    return
  }
  monitorLoading.value = true
  const results = await Promise.all(metricDefs.map(async m => {
    try {
      const res = await api<MonitorResponse>(`services/${props.id}/monitor?metric=${m.key}&range=${range.value}`)
      return { key: m.key, res }
    } catch (err) {
      return { key: m.key, err: err instanceof Error ? err.message : '' }
    }
  }))
  monitorLoading.value = false
  const next: Partial<Record<MetricKey, MonitorResponse>> = {}
  const nextUnits: Partial<Record<MetricKey, string>> = {}
  let unsupported = 0
  let ok = 0
  for (const item of results) {
    if ('res' in item && item.res) {
      ok++
      next[item.key] = item.res
      nextUnits[item.key] = item.res.unit
    } else if ('err' in item && item.err === 'operation_unsupported') {
      unsupported++
    }
  }
  monitorUnavailable.value = ok === 0 && unsupported === metricDefs.length
  charts.value = next
  units.value = nextUnits
}

async function loadStatusOnly() {
  try {
    const res = await api<{ power: NonNullable<Service['power']> }>('services/' + props.id + '/status')
    if (service.value && res.power) service.value = { ...service.value, power: res.power }
  } catch { /* detail reload covers unsupported power readers */ }
}

function schedulePowerRefresh() {
  if (powerTimer) clearTimeout(powerTimer)
  powerTimer = setTimeout(() => { void loadStatusOnly() }, 3000)
  const t = setTimeout(() => { timers.delete(t); void loadDetail() }, 12000)
  timers.add(t)
}

async function runPower(action: string) {
  moreOpen.value = false
  if (busy.value || !service.value) return
  if (action === 'hard_off' || action === 'hard_reboot') {
    pendingPower.value = action
    error.value = ''
    sheet.value = 'power-confirm'
    return
  }
  busy.value = true
  error.value = ''
  try {
    const res = await api<{ result?: { outcome: string } }>('services/' + props.id + '/power', { action }, requestKey || (requestKey = crypto.randomUUID()))
    sheet.value = ''
    setNotice(res.result?.outcome === 'pending' || res.result?.outcome === 'unknown' ? '指令已提交，等待上游确认' : '电源指令已执行')
    requestKey = ''
    await loadDetail()
    schedulePowerRefresh()
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function confirmHardPower() {
  if (!pendingPower.value) return
  const action = pendingPower.value
  requestKey = crypto.randomUUID()
  await runPower(action)
  if (!error.value) sheet.value = ''
}

async function openReinstall() {
  moreOpen.value = false
  osList.value = []
  osID.value = ''
  reinstallPw.value = ''
  reinstallConfirm.value = false
  error.value = ''
  sheet.value = 'reinstall'
  osLoading.value = true
  try {
    const res = await api<{ items: OsImage[] }>('services/' + props.id + '/os')
    osList.value = res.items ?? []
    osID.value = osList.value[0]?.id ?? ''
  } catch (err) { error.value = message(err) }
  finally { osLoading.value = false }
}

async function submitReinstall() {
  if (!service.value || busy.value || !osID.value || !reinstallConfirm.value) return
  busy.value = true
  error.value = ''
  const selected = osList.value.find(o => o.id === osID.value)
  try {
    await api('services/' + props.id + '/reinstall', {
      osId: osID.value, osName: selected?.name ?? osID.value, password: reinstallPw.value || undefined, confirm: true,
    }, requestKey)
    sheet.value = ''
    setNotice('重装请求已提交')
    await loadDetail()
    schedulePowerRefresh()
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

function openPassword() {
  moreOpen.value = false
  password1.value = ''
  password2.value = ''
  forceConfirm.value = false
  error.value = ''
  requestKey = crypto.randomUUID()
  sheet.value = 'password'
}

async function submitPassword() {
  if (busy.value || !password1.value || password1.value !== password2.value || !forceConfirm.value) return
  busy.value = true
  error.value = ''
  try {
    await api('services/' + props.id + '/password', { password: password1.value, forceShutdown: true }, requestKey)
    sheet.value = ''
    password1.value = ''
    password2.value = ''
    setNotice('登录密码已重置')
    await loadDetail()
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function openVnc() {
  moreOpen.value = false
  if (vncLoading.value) return
  vncLoading.value = true
  error.value = ''
  vncInfo.value = undefined
  sheet.value = 'vnc'
  try {
    vncInfo.value = await api<{ mode: string; url?: string; path?: string; password?: string }>('services/' + props.id + '/vnc', {})
  } catch (err) { error.value = message(err) }
  finally { vncLoading.value = false }
}

function openVncWindow() {
  if (!vncInfo.value?.url) return
  window.open(vncInfo.value.url, '_blank', 'noopener,noreferrer')
}

function openRenew() {
  if (!service.value) return
  renewCycle.value = service.value.cycle
  renewOrder.value = undefined
  wallet.value = undefined
  error.value = ''
  requestKey = crypto.randomUUID()
  sheet.value = 'renew'
}

async function createRenew() {
  if (!service.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const { order } = await api<{ order: Order }>('services/renew', {
      serviceId: service.value.id, version: service.value.version, cycle: renewCycle.value,
    }, requestKey)
    renewOrder.value = order
    wallet.value = (await api<{ wallet: Wallet }>('me/wallet')).wallet
    requestKey = crypto.randomUUID()
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function payRenew() {
  if (!renewOrder.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('orders/balance', { id: renewOrder.value.id, version: renewOrder.value.version }, requestKey)
    sheet.value = ''
    setNotice('续费订单已支付，等待上游确认')
    await loadDetail()
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function manualSync() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const res = await api<{ synced?: boolean }>('services/sync', { serviceId: props.id })
    setNotice(res.synced === false ? '已同步，部分状态待核对' : '已同步最新状态')
    await Promise.all([loadDetail(), loadLogs(), loadMonitors()])
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

function seriesFor(m: MetricKey) {
  return metricDefs.find(d => d.key === m)!.series
}

function polyline(points: MetricPoint[] | undefined, key: string) {
  const pts = points ?? []
  if (pts.length < 2) return ''
  const values = pts.map(p => Number(p.v?.[key] ?? 0)).filter(Number.isFinite)
  const max = Math.max(1, ...values) * 1.15
  const w = 360, h = 112, pad = 8
  return pts.map((p, i) => {
    const x = pad + (i / (pts.length - 1)) * (w - pad * 2)
    const val = Math.max(0, Number(p.v?.[key] ?? 0))
    const y = h - pad - (val / max) * (h - pad * 2)
    return `${x.toFixed(1)},${y.toFixed(1)}`
  }).join(' ')
}

function latestValue(m: MetricKey, key: string) {
  const pts = charts.value[m]?.points
  if (!pts?.length) return ''
  const n = Number(pts[pts.length - 1]?.v?.[key])
  return Number.isFinite(n) ? n.toFixed(1) : ''
}

function monitorUnit(m: MetricKey) {
  return cleanUnit(units.value[m] || (m === 'cpu' || m === 'memory' ? '%' : ''))
}

function clickOutside(event: PointerEvent) {
  if (moreOpen.value && moreWrap.value && !moreWrap.value.contains(event.target as Node)) moreOpen.value = false
}

watch(range, () => { void loadMonitors() })

onMounted(() => {
  document.addEventListener('pointerdown', clickOutside)
  void loadDetail(true).then(() => {
    if (service.value) {
      void loadMonitors()
      void loadLogs()
    }
  })
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', clickOutside)
  clearTimeout(noticeTimer)
  if (powerTimer) clearTimeout(powerTimer)
  for (const t of timers) clearTimeout(t)
  timers.clear()
})
</script>

<template>
  <div class="page stack service-detail-page">
    <PageHeader :title="service?.name || '实例详情'">
      <template v-if="service" #meta>
        <StatusBadge :status="serviceBadge(service.status)" :label="serviceStatuses[service.status]" />
      </template>
      <template #actions>
        <a class="pill-link" href="/services"><Icon name="arrow" :size="16" />返回列表</a>
        <PillButton variant="ghost" icon="refresh" :loading="busy" @click="manualSync">同步状态</PillButton>
        <PillButton v-if="canRenew" icon="clock" :disabled="busy" @click="openRenew">续费</PillButton>
      </template>
    </PageHeader>

    <Card v-if="failure || !service">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="loadDetail(true)" />
    </Card>

    <template v-else>
      <p v-if="notice" role="status" class="notice-banner">{{ notice }}</p>
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>

      <Card class="summary-card">
        <div class="summary-top">
          <div class="status-summary">
            <h2>实例详情</h2>
            <div class="row status-chips">
              <span class="power-state"><Icon name="power" :size="16" />电源：{{ servicePowerLabel(service) }}</span>
              <StatusBadge :status="serviceBadge(service.status)" :label="serviceStatuses[service.status]" />
              <span v-if="service.expiresAt" class="secondary small">剩余 {{ service.daysLeft ?? '—' }} 天</span>
            </div>
            <span class="mono small secondary service-no">{{ service.serviceNo }}</span>
          </div>

          <div class="ops-bar">
            <PillButton v-for="a in primaryActions" :key="a.id" :variant="a.id === 'on' ? 'primary' : 'secondary'" size="small"
              :icon="a.icon" :disabled="busy || powerBusy || isDead" :data-power-action="a.id"
              @click="runPower(a.id)">{{ a.label }}</PillButton>
            <div v-if="menuActions.length" ref="moreWrap" class="more-wrap" @keydown.esc="moreOpen = false">
              <PillButton variant="secondary" size="small" icon="menu" :disabled="busy || isDead"
                aria-haspopup="menu" :aria-expanded="moreOpen" aria-controls="instance-more-menu"
                @click="moreOpen = !moreOpen">更多</PillButton>
              <div v-if="moreOpen" id="instance-more-menu" class="more-menu" role="menu">
                <button v-for="item in menuActions" :key="item.id" type="button" role="menuitem" class="menu-item"
                  :data-more-action="item.id" @click="item.id === 'hard_off' || item.id === 'hard_reboot' ? runPower(item.id) : item.id === 'reinstall' ? openReinstall() : item.id === 'crack_pass' ? openPassword() : openVnc()">
                  <Icon :name="item.icon" :size="20" />
                  <span class="menu-copy"><strong>{{ item.label }}</strong><small>{{ item.desc }}</small></span>
                </button>
              </div>
            </div>
          </div>
        </div>

        <p v-if="service.status === 'unknown'" class="callout">上游状态待核对，本地不会自动终止或退款。</p>
        <p v-if="service.suspendReason" class="callout">{{ suspendReasons[service.suspendReason] ?? '实例已暂停' }}<template v-if="service.suspendReason === 'risk_control'">，请联系管理员。</template></p>
        <p v-if="service.activeOperation" class="small secondary active-op">
          <Icon name="refresh" :size="16" />正在处理：{{ service.activeOperation.action === 'power' ? '电源变更' : service.activeOperation.action === 'password' ? '密码重置' : service.activeOperation.action === 'reinstall' ? '系统重装' : '实例变更' }}
        </p>

        <div class="modules">
          <section v-if="primaryIP || extraIPs.length || service.remoteId" class="summary-module" aria-label="网络信息">
            <h3><Icon name="globe" :size="16" />网络信息</h3>
            <dl class="kv-list">
              <div class="kv-row">
                <dt>主 IP</dt>
                <dd><span class="mono">{{ primaryIP || '待同步' }}</span>
                  <button v-if="primaryIP" type="button" class="icon-btn" aria-label="复制主 IP" @click="copyText(primaryIP)"><Icon name="copy" :size="16" /></button>
                </dd>
              </div>
              <div v-for="ip in extraIPs" :key="ip" class="kv-row">
                <dt>附加 IP</dt>
                <dd><span class="mono">{{ ip }}</span>
                  <button type="button" class="icon-btn" aria-label="复制附加 IP" @click="copyText(ip)"><Icon name="copy" :size="16" /></button>
                </dd>
              </div>
            </dl>
          </section>

          <section class="summary-module" aria-label="登录信息">
            <h3><Icon name="user" :size="16" />登录信息</h3>
            <dl class="kv-list">
              <div class="kv-row">
                <dt>用户名</dt>
                <dd><span class="mono">{{ service.username || '—' }}</span>
                  <button v-if="service.username" type="button" class="icon-btn" aria-label="复制用户名" @click="copyText(service.username)"><Icon name="copy" :size="16" /></button>
                </dd>
              </div>
              <div class="kv-row">
                <dt>密码</dt>
                <dd>
                  <span class="mono pw-value">{{ service.password ? (showPw ? service.password : '••••••••') : '重置后获取' }}</span>
                  <template v-if="service.password">
                    <button type="button" class="icon-btn" :aria-label="showPw ? '隐藏密码' : '显示密码'" @click="showPw = !showPw">
                      <Icon :name="showPw ? 'eyeOff' : 'eye'" :size="16" />
                    </button>
                    <button type="button" class="icon-btn" aria-label="复制密码" @click="copyText(service.password)"><Icon name="copy" :size="16" /></button>
                  </template>
                </dd>
              </div>
              <div class="kv-row">
                <dt>端口</dt>
                <dd><span class="mono">{{ service.port || '—' }}</span>
                  <button v-if="service.port" type="button" class="icon-btn" aria-label="复制端口" @click="copyText(String(service.port))"><Icon name="copy" :size="16" /></button>
                </dd>
              </div>
            </dl>
          </section>

          <section class="summary-module" aria-label="实例配置">
            <div class="module-heading"><h3><Icon name="sliders" :size="16" />实例配置</h3><HintIcon label="配置说明" text="配置来自上游实例信息，未同步时先显示本地快照。" /></div>
            <dl class="spec-grid">
              <div v-for="item in specItems(service)" :key="item.label" class="spec-tile">
                <dt>{{ item.label }}</dt>
                <dd>{{ item.value }}<small v-if="item.unit">{{ item.unit }}</small></dd>
              </div>
              <div class="spec-tile os-tile">
                <dt>系统</dt>
                <dd class="os-value">{{ service.os || '待同步' }}</dd>
              </div>
            </dl>
          </section>

          <section class="summary-module" aria-label="到期信息">
            <dl class="kv-list">
              <div class="kv-row">
                <dt>到期时间</dt>
                <dd class="mono">{{ service.expiresAt ? localDate(service.expiresAt) : '—' }}</dd>
              </div>
              <div class="kv-row">
                <dt>最近同步</dt>
                <dd class="mono">{{ service.lastSyncAt ? localDate(service.lastSyncAt) : '尚未同步' }}</dd>
              </div>
            </dl>
          </section>
        </div>
      </Card>

      <Card class="monitor-card">
        <template #title>监控</template>
        <template #action>
          <div class="monitor-actions">
            <HintIcon label="监控说明" text="展示实例处理器、内存、磁盘和流量曲线。" />
            <Segments v-model="range" label="时间范围" :options="rangeOptions" />
          </div>
        </template>
        <div v-if="monitorUnavailable" class="monitor-empty">
          <p>监控暂时不可用</p>
          <span class="secondary small">当前上游未提供监控数据。</span>
        </div>
        <div v-else class="monitor-grid" :aria-busy="monitorLoading">
          <section v-for="m in metricDefs" :key="m.key" class="metric-box">
            <div class="metric-head">
              <h3>{{ m.title }}</h3>
              <span v-if="m.key === 'cpu' || m.key === 'memory'" class="metric-now">{{ latestValue(m.key, seriesFor(m.key)[0].key) }}<template v-if="latestValue(m.key, seriesFor(m.key)[0].key)">{{ monitorUnit(m.key) }}</template></span>
            </div>
            <template v-if="(charts[m.key]?.points?.length ?? 0) >= 2">
              <svg class="chart-svg" viewBox="0 0 360 112" preserveAspectRatio="none" role="img" :aria-label="m.title + '监控曲线'">
                <line v-for="y in [28, 56, 84]" :key="y" x1="8" x2="352" :y1="y" :y2="y" class="grid-line" />
                <polyline v-for="s in seriesFor(m.key)" :key="s.key" :points="polyline(charts[m.key]?.points, s.key)" class="chart-line" :class="{ alt: s.alt }" />
              </svg>
              <div class="chart-legend">
                <span v-for="s in seriesFor(m.key)" :key="s.key" class="legend-item"><i :class="{ alt: s.alt }" />{{ s.label }}<strong v-if="m.key !== 'cpu' && m.key !== 'memory'"> {{ latestValue(m.key, s.key) }}</strong></span>
              </div>
            </template>
            <p v-else class="small secondary empty-series">{{ monitorLoading ? '加载中…' : '暂无监控数据' }}</p>
          </section>
        </div>
      </Card>

      <Card class="logs-card">
        <template #title>操作记录</template>
        <template #action><HintIcon label="操作记录说明" text="记录本面板的实例操作结果与上游回传的实例日志。" /></template>
        <p v-if="!logs.length" class="small secondary">暂无操作记录</p>
        <ol v-else class="log-list">
          <li v-for="item in logs.slice(0, 30)" :key="item.source + '-' + item.id" class="log-row">
            <span class="log-dot" aria-hidden="true" />
            <div class="log-body">
              <strong>{{ item.detail }}</strong>
              <span class="small secondary">{{ localDate(item.createdAt) }} · {{ item.source === 'upstream' ? '上游日志' : '本机操作' }}</span>
            </div>
          </li>
        </ol>
      </Card>
    </template>

    <Sheet :model-value="sheet === 'power-confirm'" :title="pendingPower === 'hard_reboot' ? '确认强制重启' : '确认强制关机'" @update:model-value="v => { if (!v) sheet = '' }">
      <div class="stack trade">
        <p>{{ pendingPower === 'hard_reboot' ? '强制重启会立即断电重启，可能导致数据损坏。' : '强制关机会立即切断电源，可能导致数据损坏。' }}</p>
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="sheet = ''">取消</PillButton>
          <PillButton variant="danger" icon="power" :loading="busy" @click="confirmHardPower">{{ pendingPower === 'hard_reboot' ? '确认强制重启' : '确认强制关机' }}</PillButton>
        </div>
      </div>
    </Sheet>

    <Sheet :model-value="sheet === 'password'" title="重置密码" @update:model-value="v => { if (!v) sheet = '' }">
      <form class="stack trade" @submit.prevent="submitPassword">
        <Field v-model="password1" label="新密码" type="password" password-rules autocomplete="new-password" required />
        <Field v-model="password2" label="确认新密码" type="password" autocomplete="new-password" required
          :error="password2 && password1 !== password2 ? '两次输入的密码不一致' : ''" />
        <label class="check-row">
          <input v-model="forceConfirm" type="checkbox" />
          <span>确认强制关机并修改密码</span>
          <HintIcon label="改密说明" text="部分上游修改密码需要强制关机，完成后可重新开机。" />
        </label>
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="sheet = ''">取消</PillButton>
          <PillButton type="submit" :loading="busy" :disabled="!password1 || password1 !== password2 || !forceConfirm">确认重置</PillButton>
        </div>
      </form>
    </Sheet>

    <Sheet :model-value="sheet === 'reinstall'" title="重装系统" @update:model-value="v => { if (!v) sheet = '' }">
      <form class="stack trade" @submit.prevent="submitReinstall">
        <p role="alert" class="alert-banner">重装会清空系统盘数据，请先完成备份。</p>
        <label class="stack select-label">系统镜像
          <select v-model="osID" :disabled="osLoading || busy">
            <option value="" disabled>{{ osLoading ? '加载中…' : '请选择系统' }}</option>
            <option v-for="os in osList" :key="os.id" :value="os.id">{{ os.name }}</option>
          </select>
        </label>
        <Field v-model="reinstallPw" label="登录密码（留空则由上游生成）" type="password" autocomplete="new-password" />
        <label class="check-row">
          <input v-model="reinstallConfirm" type="checkbox" />
          <span>已完成备份，确认清空磁盘重装</span>
        </label>
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="sheet = ''">取消</PillButton>
          <PillButton type="submit" :loading="busy" :disabled="!osID || !reinstallConfirm || osLoading">确认重装</PillButton>
        </div>
      </form>
    </Sheet>

    <Sheet :model-value="sheet === 'vnc'" title="VNC 控制台" @update:model-value="v => { if (!v) sheet = '' }">
      <div class="stack trade">
        <p v-if="vncLoading || (!vncInfo && !error)" class="secondary">正在获取控制台地址…</p>
        <template v-if="vncInfo?.mode === 'page'">
          <div class="vnc-actions">
            <PillButton icon="external" @click="openVncWindow">打开控制台</PillButton>
            <HintIcon label="控制台说明" text="将在新窗口打开上游控制台页面。" />
          </div>
        </template>
        <template v-else-if="vncInfo?.mode === 'proxy'">
          <div class="kv-row">
            <span>代理地址</span>
            <button type="button" class="icon-btn" aria-label="复制代理地址" @click="copyText(vncInfo.path || '')"><Icon name="copy" :size="16" /></button>
          </div>
          <p class="small secondary mono proxy-path">{{ vncInfo.path }}</p>
        </template>
        <div v-if="vncInfo?.password" class="row spread">
          <span>控制台密码：<strong class="mono">{{ vncInfo.password }}</strong></span>
          <button type="button" class="icon-btn" aria-label="复制控制台密码" @click="copyText(vncInfo.password || '')"><Icon name="copy" :size="16" /></button>
        </div>
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      </div>
    </Sheet>

    <Sheet :model-value="sheet === 'renew'" title="续费实例" @update:model-value="v => { if (!v) sheet = '' }">
      <div v-if="service" class="stack trade">
        <template v-if="!renewOrder">
          <label class="stack select-label">续费周期
            <select v-model="renewCycle">
              <option v-for="(label, key) in cycles" :key="key" :value="key">{{ label }}</option>
            </select>
          </label>
          <div class="form-actions">
            <PillButton variant="secondary" @click="sheet = ''">取消</PillButton>
            <PillButton :loading="busy" @click="createRenew">创建续费订单</PillButton>
          </div>
        </template>
        <template v-else-if="wallet">
          <div class="row spread"><span>应付金额</span><strong>{{ money(renewOrder.amountMinor, renewOrder.currency) }}</strong></div>
          <div class="row spread"><span>可用余额</span><span>{{ money(wallet.availableMinor, wallet.currency) }}</span></div>
          <p v-if="shortage" class="alert-banner">余额不足，还差 {{ shortage }}</p>
          <div class="form-actions">
            <PillButton variant="secondary" @click="renewOrder = undefined">返回</PillButton>
            <PillButton :loading="busy" :disabled="!!shortage || wallet.frozen" @click="payRenew">确认余额支付</PillButton>
          </div>
        </template>
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      </div>
    </Sheet>
  </div>
</template>

<style scoped>
.service-detail-page { max-width: 1180px; width: 100%; margin-inline: auto; min-width: 0 }
.pill-link {
  display: inline-flex; align-items: center; gap: 6px; min-height: var(--control-height); padding-inline: 16px;
  border: var(--line) solid var(--border); border-radius: var(--radius-pill); background: var(--surface);
  color: var(--link); font: var(--button); text-decoration: none;
}
.notice-banner, .alert-banner, .callout { margin: 0; padding: var(--space-sm) var(--space-md); border-radius: var(--radius-control); line-height: 1.5 }
.notice-banner { background: var(--brand-soft); color: var(--brand-primary) }
.alert-banner { background: var(--danger-soft); color: var(--danger) }
.callout { background: var(--warning-soft); color: var(--warning); font: var(--body-small) }

.summary-top { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--space-md) }
.status-summary { display: flex; flex-direction: column; align-items: flex-start; gap: var(--space-xs); min-width: 0 }
.status-summary h2 { font: var(--section-title, var(--app-bar-title)) }
.status-chips { flex-wrap: wrap; gap: var(--space-sm) }
.power-state { display: inline-flex; align-items: center; gap: 6px; font: var(--body-strong); color: var(--heading) }
.service-no { color: var(--text-secondary) }
.ops-bar { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-sm); position: relative; max-width: 100% }
.more-wrap { position: relative }
.more-menu {
  position: absolute; right: 0; top: calc(100% + 8px); z-index: 30; width: min(290px, 86vw);
  padding: var(--space-xs); border: var(--line) solid var(--border); border-radius: var(--radius-card);
  background: var(--surface); box-shadow: var(--raised); display: grid; gap: 2px;
}
.menu-item {
  display: flex; align-items: flex-start; gap: var(--space-sm); width: 100%; text-align: left;
  padding: 10px var(--space-sm); border-radius: var(--radius-control); color: var(--text-primary);
}
.menu-item:hover { background: var(--surface-subtle) }
.menu-item > svg { flex: none; margin-top: 2px; color: var(--brand-primary) }
.menu-copy { display: flex; flex-direction: column; gap: 2px; min-width: 0 }
.menu-copy strong { font: var(--body-strong) }
.menu-copy small { color: var(--text-secondary); font: var(--caption); white-space: normal }
.active-op { display: flex; align-items: center; gap: 6px; margin: 0 }

.modules { display: flex; flex-direction: column; margin-top: var(--space-xs) }
.summary-module { padding-block: var(--space-md); border-top: var(--line) solid var(--divider); display: grid; gap: var(--space-sm) }
.summary-module:first-child { border-top: 0 }
.summary-module h3, .module-heading { display: flex; align-items: center; gap: 6px; font: var(--body-strong); color: var(--heading); margin: 0 }
.kv-list { margin: 0; display: grid; gap: 4px }
.kv-row { display: flex; align-items: center; gap: var(--space-md); min-height: 28px; font: var(--body); flex-wrap: wrap }
.kv-row dt { flex: 0 0 5.5rem; color: var(--text-secondary); font: var(--body-small) }
.kv-row dd { margin: 0; display: flex; align-items: center; flex-wrap: wrap; gap: 4px; min-width: 0; overflow-wrap: anywhere }
.mono { font-family: var(--mono); overflow-wrap: anywhere }
.pw-value { min-width: 7rem; letter-spacing: 0.04em }
.icon-btn {
  display: inline-grid; place-items: center; width: 32px; height: 32px; flex: none;
  border-radius: var(--radius-pill); color: var(--text-secondary); background: transparent;
}
.icon-btn:hover { background: var(--brand-soft); color: var(--brand-primary) }

.spec-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: var(--space-sm); margin: 0 }
.spec-tile { display: flex; flex-direction: column; gap: 4px; min-width: 0; padding: 10px var(--space-md); border: var(--line) solid var(--border); border-radius: var(--radius-control) }
.spec-tile dt { font: var(--caption); color: var(--text-secondary) }
.spec-tile dd { margin: 0; font: 600 1.2rem/1.3 var(--font-sans, system-ui); color: var(--heading); overflow-wrap: anywhere }
.spec-tile dd small { font: var(--caption); color: var(--text-secondary); margin-left: 4px }
.os-tile { grid-column: 1 / -1 }
.spec-tile .os-value { font: var(--body-strong) }

.monitor-actions { display: flex; align-items: center; gap: var(--space-xs); max-width: 100% }
.monitor-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--space-lg) }
.metric-box { min-width: 0; display: grid; gap: var(--space-xs); align-content: start }
.metric-head { display: flex; justify-content: space-between; align-items: baseline; gap: var(--space-sm) }
.metric-head h3 { margin: 0; font: var(--body-strong); color: var(--text-secondary) }
.metric-now { font: 600 1rem var(--mono); color: var(--heading) }
.chart-svg { width: 100%; height: 112px; display: block; border-radius: var(--radius-control); background: var(--surface-subtle) }
.grid-line { stroke: var(--border); stroke-width: 1 }
.chart-line { fill: none; stroke: var(--brand-primary); stroke-width: 2.4; stroke-linecap: round; stroke-linejoin: round; vector-effect: non-scaling-stroke }
.chart-line.alt { stroke: var(--text-secondary); stroke-dasharray: 4 3 }
.chart-legend { display: flex; flex-wrap: wrap; gap: var(--space-md); font: var(--caption); color: var(--text-secondary) }
.legend-item { display: inline-flex; align-items: center; gap: 6px }
.legend-item i { width: 8px; height: 8px; border-radius: 50%; background: var(--brand-primary) }
.legend-item i.alt { background: var(--text-secondary) }
.legend-item strong { color: var(--text-primary) }
.monitor-empty { padding: var(--space-xl); text-align: center; background: var(--surface-subtle); border-radius: var(--radius-control) }
.monitor-empty p { margin: 0 0 4px; font: var(--body-strong) }
.empty-series { margin: 0; padding: 24px 0; text-align: center; background: var(--surface-subtle); border-radius: var(--radius-control) }

.log-list { list-style: none; margin: 0; padding: 0; display: grid }
.log-row { display: flex; align-items: flex-start; gap: var(--space-sm); padding-block: 10px; border-top: var(--line) solid var(--divider) }
.log-row:first-child { border-top: 0 }
.log-dot { width: 8px; height: 8px; border-radius: 50%; background: var(--brand-primary); margin-top: 7px; flex: none }
.log-body { display: flex; flex-direction: column; gap: 2px; min-width: 0; overflow-wrap: anywhere }
.log-body strong { font: var(--body); font-weight: 500; color: var(--text-primary) }

.check-row { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-xs); font: var(--label) }
.check-row input { width: 18px; height: 18px; accent-color: var(--brand-primary) }
.select-label { gap: var(--field-gap); font: var(--label) }
.select-label select { width: 100%; min-height: var(--control-height); padding-inline: var(--space-md); border: var(--line) solid var(--field-border); border-radius: var(--radius-control); background: var(--well); color: var(--text-primary) }
.proxy-path { margin: 0; overflow-wrap: anywhere }
.vnc-actions { display: flex; align-items: center; gap: var(--space-sm) }

@media (max-width: 767px) {
  .ops-bar { width: 100% }
  .ops-bar :deep(.pill) { flex: 1 1 auto }
  .more-wrap { flex: 1 1 auto; display: flex }
  .more-wrap :deep(.pill) { width: 100% }
  .more-menu { right: 0; left: auto }
  .monitor-grid { grid-template-columns: minmax(0, 1fr); gap: var(--space-md) }
  .spec-grid { grid-template-columns: repeat(2, minmax(0, 1fr)) }
  .spec-tile { padding: 8px 10px }
  .spec-tile dd { font-size: 1.05rem }
  .kv-row dt { flex-basis: 4.5rem }
  .monitor-actions { width: 100%; justify-content: space-between }
}
</style>
