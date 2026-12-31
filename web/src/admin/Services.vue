<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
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
import { api, message, session } from '../portal/api'
import { adminHref } from '../shared/adminPath'
import {
  localDate, opActions, opBadge, opEventKinds, opMessage, opStates, serviceBadge, servicePowerLabel, serviceStatuses, states,
  suspendReasons, syncErrorLabels, type Operation, type Service, type UpstreamSummary,
} from '../portal/commerce'

const adapters: Record<string, string> = { mock: '模拟', 'generic-rest': '通用接口', 'mofang-finance': '魔方财务', 'mofang-v10': '魔方 V10', placeholder: '占位' }
const results: Record<string, string> = { ...opStates, unknown: '结果不明' }
const eventKinds = opEventKinds
const interventions: Record<string, string> = {
  lookup: '重新查询', link_resource: '关联资源', retry: '重试', refund: '退款',
  close_verified: '核实成功结案', close_unexecuted: '未执行结案',
}
const errors: Record<string, string> = {
  invalid_request: '请求无效', unauthorized: '未授权', quota_exceeded: '额度不足', rate_limited: '请求过于频繁',
  unavailable: '上游不可用', not_supported: '操作不受支持', conflict: '操作冲突', not_found: '资源不存在',
  invalid_evidence: '核验证据无效', manual_unexecuted: '已核实未执行',
}
function payState(value?: string) {
  return value ? states[value as keyof typeof states] ?? value : '未知'
}
function opActionLabel(op: Pick<Operation, 'action' | 'pluginId'>) {
  if (op.pluginId === 'mofang-v10' && op.action === 'terminate') return '申请停用'
  return opActions[op.action] ?? op.action
}

const has = (perm: string) => session.value?.account.permissions.includes(perm)
const canManage = computed(() => has('service.manage'))
const memberAPI = computed(() => ['mofang-finance', 'mofang-v10'].includes(selectedSvc.value?.pluginId ?? ''))
const requestOnly = computed(() => selectedSvc.value?.pluginId === 'mofang-v10')
const canTerminate = computed(() => has('service.terminate'))
const canRefund = computed(() => has('refund.review'))

const tab = ref<'instances' | 'queue' | 'manual'>(has('delivery.read') ? 'instances' : 'manual')
const servicesList = ref<Service[]>([])
const upstreams = ref<UpstreamSummary[]>([])
const operations = ref<Operation[]>([])
const accountSyncID = ref('')
const statusFilter = ref('')
const stateFilter = ref('')
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

const svcSheet = ref(false)
const selectedSvc = ref<Service>()
const svcAction = ref<'' | 'suspend' | 'resume' | 'terminate'>('')
const suspendReason = ref('risk_control')
const resumeReason = ref('risk_cleared')
const terminateReason = ref('admin_terminate')
const confirmNo = ref('')

const opSheet = ref(false)
const selectedOp = ref<Operation>()
const opAction = ref<'lookup' | 'link' | 'close_verified' | 'close_unexecuted' | 'retry' | 'refund'>('lookup')
const remoteId = ref('')
const reason = ref('')
const evidence = ref('')
let requestKey = ''

const manualOps = computed(() =>
  operations.value.filter(o => ['manual', 'uncertain', 'checking', 'rejected'].includes(o.state))
)

const tabs = computed(() => [
  ...(has('delivery.read') ? [{ value: 'instances', label: '实例列表' }] : []),
  { value: 'queue', label: '操作队列' },
  { value: 'manual', label: manualOps.value.length ? '人工处置 (' + manualOps.value.length + ')' : '人工处置' },
])

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    const reqs: Promise<void>[] = []
    if (has('delivery.read')) {
      const q = new URLSearchParams()
      if (statusFilter.value) q.set('status', statusFilter.value)
      reqs.push(api<{ services: Service[] }>('admin/services?' + q).then(r => { servicesList.value = r.services }))
    }
    if (has('catalog.manage')) {
      reqs.push(api<{ upstreams: UpstreamSummary[] }>('admin/upstreams').then(r => { upstreams.value = r.upstreams }).catch(() => { upstreams.value = [] }))
    }
    const oq = new URLSearchParams()
    if (stateFilter.value) oq.set('state', stateFilter.value)
    reqs.push(api<{ operations: Operation[] }>('admin/operations?' + oq).then(r => { operations.value = r.operations }))
    await Promise.all(reqs)
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

async function openService(s: Service) {
  selectedSvc.value = s
  svcAction.value = ''
  error.value = ''
  confirmNo.value = ''
  suspendReason.value = 'risk_control'
  resumeReason.value = s.suspendReason === 'risk_control' ? 'risk_cleared' : s.suspendReason === 'overdue' ? 'payment_received' : 'admin_release'
  terminateReason.value = s.terminationReason || 'admin_terminate'
  svcSheet.value = true
  try {
    const res = await api<Service & { service?: Service }>('admin/services/' + s.id)
    selectedSvc.value = res.service ?? res
  } catch { /* keep list snapshot when live detail is unavailable */ }
}

async function runAdminPower(action: string) {
  const s = selectedSvc.value
  if (!s || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('admin/services/' + s.id + '/power', { action }, crypto.randomUUID())
    notice.value = '电源指令已提交。'
    svcSheet.value = false
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

function startSvcAction(next: 'suspend' | 'resume' | 'terminate') {
  requestKey = crypto.randomUUID()
  error.value = ''
  confirmNo.value = ''
  svcAction.value = next
}

async function runSvcAction() {
  const s = selectedSvc.value
  if (!s || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    if (svcAction.value === 'suspend') {
      await api('admin/services/suspend', { serviceId: s.id, version: s.version, reason: suspendReason.value }, requestKey)
      notice.value = '暂停操作已入队。'
    } else if (svcAction.value === 'resume') {
      await api('admin/services/resume', { serviceId: s.id, version: s.version, reason: resumeReason.value }, requestKey)
      notice.value = '恢复操作已入队。'
    } else if (svcAction.value === 'terminate') {
      await api('admin/services/terminate', {
        serviceId: s.id, version: s.version, confirmNo: confirmNo.value.trim(), reason: terminateReason.value,
      }, requestKey)
      notice.value = requestOnly.value ? '停用申请已入队，等待上游确认。' : '终止操作已入队。'
    }
    svcSheet.value = false
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

async function syncService(s: Service) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await api<{ synced?: boolean }>('admin/services/sync', { serviceId: s.id })
    notice.value = res.synced === false ? '同步未完成，请查看同步结果。' : '已完成同步。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

async function syncAccount(u: UpstreamSummary) {
  if (accountSyncID.value) return
  accountSyncID.value = u.id
  error.value = ''
  notice.value = ''
  try {
    await api('admin/upstreams/sync', { accountId: u.id })
    notice.value = '目录与库存已同步。'
  } catch (err) { error.value = message(err) }
  finally { accountSyncID.value = '' }
  await load()
}

function accountErrorText(u: UpstreamSummary) {
  if (!u.lastSyncError) return ''
  return syncErrorLabels[u.lastSyncError] ?? '同步失败，请检查上游连接'
}

function openIntervention(op: Operation) {
  selectedOp.value = op
  opAction.value = canManage.value ? 'lookup' : 'refund'
  remoteId.value = ''
  reason.value = ''
  evidence.value = ''
  error.value = ''
  requestKey = crypto.randomUUID()
  opSheet.value = true
}

async function runIntervention() {
  const op = selectedOp.value
  if (!op || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const base = { operationId: op.id, reason: reason.value.trim(), evidence: evidence.value.trim() }
    if (opAction.value === 'lookup') {
      await api('admin/operations/lookup', base)
      notice.value = '已对查并记录证据。'
    } else if (opAction.value === 'link') {
      await api('admin/operations/link', { ...base, remoteId: remoteId.value.trim() })
      notice.value = '已核验远端资源并关联实例。'
    } else if (opAction.value === 'close_verified') {
      await api('admin/operations/close', { ...base, resolution: 'verified_succeeded' })
      notice.value = '已核实成功并结案。'
    } else if (opAction.value === 'close_unexecuted') {
      await api('admin/operations/close', { ...base, resolution: 'confirmed_unexecuted' })
      notice.value = '已核实未执行并结案。'
    } else if (opAction.value === 'retry') {
      await api('admin/operations/retry', base)
      notice.value = '已按原操作键重新入队。'
    } else if (opAction.value === 'refund') {
      await api('admin/operations/refund', base, requestKey)
      notice.value = '整单已退款。'
    }
    opSheet.value = false
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

onMounted(() => {
  if (location.hash) {
    const params = new URLSearchParams(location.hash.slice(1))
    const t = params.get('tab')
    if (t === 'manual' || t === 'queue' || (t === 'instances' && has('delivery.read'))) {
      tab.value = t
    }
    history.replaceState(null, '', location.pathname)
  }
  void load()
})
</script>

<template>
  <PageHeader title="实例与上游处置" subtitle="查看实例、交付队列与异常操作">
    <template v-if="tab === 'manual'" #meta>
      <span>处置说明</span>
      <HintIcon label="人工处置说明" text="先核实上游结果，确认未执行后再重试或退款。处置原因、证据和操作人都会留档。" />
    </template>
    <template #actions>
      <a v-if="has('catalog.manage')" class="pill-link" :href="adminHref('/upstreams')"><Icon name="cloud" :size="16" />上游账号</a>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
    </template>
  </PageHeader>

  <Segments v-model="tab" label="实例管理视图" :options="tabs" />
  <p v-if="error && !svcSheet && !opSheet" role="alert" class="alert-banner">{{ error }}</p>
  <p v-if="notice" role="status" class="notice small">{{ notice }}</p>
  <Card v-if="failure">
    <LoadState state="error" :title="failure" @retry="load" />
  </Card>

  <template v-else-if="tab === 'instances'">
    <form class="filter-bar" @submit.prevent="load">
      <label>实例状态
        <select v-model="statusFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in serviceStatuses" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选</PillButton>
    </form>
    <Card v-if="has('catalog.manage') && upstreams.length" class="upstream-sync-card">
      <template #title>上游同步状态</template>
      <template #action><HintIcon label="上游同步说明" text="库存目录按各上游设定的周期同步；实例详情每 5 分钟核对一次。" /></template>
      <div class="sync-account-list">
        <div v-for="u in upstreams" :key="u.id" class="sync-account-row">
          <div class="sync-account-main">
            <strong>{{ u.name }}</strong>
            <span class="small secondary">上次同步 {{ u.lastSyncAt ? localDate(u.lastSyncAt) : '尚未同步' }} · 下次同步 {{ u.nextSyncAt ? localDate(u.nextSyncAt) : '—' }}</span>
            <span v-if="u.lastSyncError" class="small error-text">{{ accountErrorText(u) }}</span>
            <span v-else class="small secondary">{{ u.lastSyncStatus === 'ok' ? '最近同步成功' : '等待首次同步' }}</span>
          </div>
          <PillButton variant="secondary" size="small" icon="refresh" :loading="accountSyncID === u.id" :disabled="u.status !== 'enabled'" @click="syncAccount(u)">同步目录</PillButton>
        </div>
      </div>
    </Card>
    <Card v-if="!servicesList.length">
      <LoadState v-if="busy" state="loading" />
      <LoadState v-else state="empty" title="暂无实例" />
    </Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table instances-table">
        <thead>
          <tr><th>实例</th><th>状态</th><th>上游与远端</th><th>到期 / 修订</th><th>操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="s in servicesList" :key="s.id">
            <td data-label="实例">
              <div class="cell-stack">
                <strong>{{ s.name }}</strong>
                <span class="mono small secondary id-line">{{ s.serviceNo }}</span>
                <span class="mono small secondary id-line">用户 {{ s.userId }}</span>
              </div>
            </td>
            <td data-label="状态">
              <div class="cell-stack">
                <StatusBadge :status="serviceBadge(s.status)" :label="serviceStatuses[s.status]" />
                <span class="small secondary">电源 · {{ servicePowerLabel(s) }}</span>
                <span v-if="s.status === 'unknown'" class="small warn-text">
                  上次可信状态 {{ serviceStatuses[s.lastTrustedStatus] }} · 远端状态 {{ s.rawRemoteStatus || '—' }}
                </span>
                <span v-if="s.suspendReason" class="small secondary">暂停原因 · {{ suspendReasons[s.suspendReason] ?? s.suspendReason }}</span>
                <p v-if="s.terminationRequestedAt && s.status !== 'terminated'" role="alert" class="small alert-note">
                  {{ localDate(s.terminationRequestedAt) }} {{ s.pluginId === 'mofang-v10' ? '停用待确认' : '已申请终止' }}，暂停续费。
                </p>
              </div>
            </td>
            <td data-label="上游与远端">
              <div class="cell-stack small">
                <span>上游 {{ s.accountName }}<template v-if="s.pluginId">（{{ adapters[s.pluginId] ?? s.pluginId }}）</template></span>
                <span class="mono small">IP {{ s.ip || '—' }}</span>
                <span class="mono secondary id-line">远端 {{ s.remoteId || '待分配' }}</span>
              </div>
            </td>
            <td data-label="到期 / 修订">
              <div class="cell-stack small secondary">
                <span class="date-line">到期 {{ s.expiresAt ? localDate(s.expiresAt) : '—' }}</span>
                <span>修订 {{ s.remoteRevision }}</span>
                <span class="small">最近同步 {{ s.lastSyncAt ? localDate(s.lastSyncAt) : '尚未同步' }}</span>
                <span v-if="s.lastSyncResult" class="small" :class="s.lastSyncResult === 'ok' ? 'sync-ok' : 'error-text'">
                  {{ s.lastSyncResult === 'ok' ? '同步成功' : '同步异常' }}<template v-if="s.lastSyncError"> · {{ syncErrorLabels[s.lastSyncError] ?? '需核对' }}</template>
                </span>
              </div>
            </td>
            <td data-label="操作">
              <div class="cell-actions">
                <PillButton variant="secondary" size="small" icon="right" @click="openService(s)">管理实例</PillButton>
                <PillButton v-if="canManage && s.remoteId && s.status !== 'terminated'" variant="ghost" size="small" icon="refresh" :disabled="busy" @click="syncService(s)">同步</PillButton>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <template v-else-if="tab === 'queue'">
    <form class="filter-bar" @submit.prevent="load">
      <label>操作状态
        <select v-model="stateFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in opStates" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选</PillButton>
    </form>
    <Card v-if="!operations.length">
      <LoadState v-if="busy" state="loading" />
      <LoadState v-else state="empty" title="暂无上游操作" />
    </Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table queue-table">
        <thead>
          <tr><th>操作与实例</th><th>状态</th><th>上游与订单</th><th>重试与远端</th><th>时间线与处置</th></tr>
        </thead>
        <tbody>
          <tr v-for="op in operations" :key="op.id">
            <td data-label="操作与实例">
              <div class="cell-stack">
                <strong>{{ opActionLabel(op) }} · {{ op.serviceName }}</strong>
                <span class="mono small secondary id-line">操作键 {{ op.requestKey }}</span>
              </div>
            </td>
            <td data-label="状态">
              <StatusBadge :status="opBadge(op.state)" :label="opStates[op.state] ?? op.state" />
            </td>
            <td data-label="上游与订单">
              <div class="cell-stack small">
                <span>上游 {{ op.accountName }}</span>
                <template v-if="op.orderNo">
                  <span class="secondary">订单（{{ payState(op.orderPayState) }}）</span>
                  <span class="mono secondary id-line">{{ op.orderNo }}</span>
                </template>
              </div>
            </td>
            <td data-label="重试与远端">
              <div class="cell-stack small">
                <span>重试 {{ op.attempts }} · 对查 {{ op.lookupAttempts }}</span>
                <span class="mono secondary id-line">远端 {{ op.remoteId || '未分配' }}</span>
                <span v-if="op.remoteTaskId" class="mono secondary id-line">任务 {{ op.remoteTaskId }}</span>
                <span v-if="op.errorCode || op.safeMessage" class="small" :class="op.errorCode || op.state === 'rejected' ? 'error-text' : 'secondary'">
                  <template v-if="op.errorCode">{{ errors[op.errorCode] ?? op.errorCode }}<template v-if="op.safeMessage"> · </template></template>{{ opMessage(op.safeMessage) }}
                </span>
              </div>
            </td>
            <td data-label="时间线与处置">
              <div class="cell-stack detail-cell">
                <PillButton v-if="['manual', 'uncertain', 'checking', 'rejected'].includes(op.state)" variant="secondary" size="small" @click="openIntervention(op)">人工处置</PillButton>
                <details v-if="op.events?.length" class="timeline">
                  <summary>操作时间线（{{ op.events.length }}）</summary>
                  <div class="timeline-list">
                    <div v-for="ev in op.events" :key="ev.id" class="small secondary">
                      {{ localDate(ev.occurredAt) }} · {{ eventKinds[ev.kind] ?? ev.kind }} · {{ opMessage(ev.message) || (ev.outcome && results[ev.outcome]) || ev.outcome }}
                    </div>
                  </div>
                </details>
                <span v-if="!(op.events?.length) && !['manual', 'uncertain', 'checking', 'rejected'].includes(op.state)" class="small secondary">—</span>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <template v-else>
    <Card v-if="!manualOps.length">
      <LoadState v-if="busy" state="loading" />
      <LoadState v-else state="empty" title="暂无待人工处置项" />
    </Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table manual-table">
        <thead>
          <tr><th>操作与服务</th><th>状态</th><th>上游与操作键</th><th>结果与时间线</th><th>处置</th></tr>
        </thead>
        <tbody>
          <tr v-for="op in manualOps" :key="op.id">
            <td data-label="操作与服务">
              <div class="cell-stack">
                <strong>{{ opActionLabel(op) }} · {{ op.serviceName || op.serviceNo }}</strong>
                <span v-if="op.serviceName" class="mono secondary id-line">{{ op.serviceNo }}</span>
                <span class="mono secondary id-line">操作号 {{ op.id }}</span>
                <template v-if="op.orderNo">
                  <span class="small secondary">关联订单（{{ payState(op.orderPayState) }}）</span>
                  <span class="mono secondary id-line">{{ op.orderNo }}</span>
                </template>
              </div>
            </td>
            <td data-label="状态">
              <StatusBadge :status="opBadge(op.state)" :label="opStates[op.state] ?? op.state" />
            </td>
            <td data-label="上游与操作键">
              <div class="cell-stack small">
                <span>上游账号 {{ op.accountName }}</span>
                <span class="mono secondary id-line">{{ op.accountId }}</span>
                <span class="mono id-line">操作键 {{ op.requestKey }}</span>
                <span class="mono secondary id-line">远端 {{ op.remoteId || '无' }}</span>
                <span class="mono secondary id-line">任务 {{ op.remoteTaskId || '无' }}</span>
              </div>
            </td>
            <td data-label="结果与时间线">
              <div class="cell-stack detail-cell">
                <span class="small">{{ op.resultOutcome ? results[op.resultOutcome] ?? op.resultOutcome : '未回传' }} · 尝试 {{ op.attempts }} 次 · 对查 {{ op.lookupAttempts }} 次</span>
                <span v-if="op.errorCode" class="error-text" :data-error-code="op.errorCode">{{ errors[op.errorCode] ?? op.errorCode }}</span>
                <p v-if="op.safeMessage" class="small secondary safe-message">{{ opMessage(op.safeMessage) }}</p>
                <details class="timeline">
                  <summary>处置记录（{{ (op.events?.length ?? 0) + (op.interventions?.length ?? 0) }}）</summary>
                  <div class="timeline-list">
                    <div v-for="ev in op.events" :key="ev.id" class="small secondary">
                      {{ localDate(ev.occurredAt) }} · {{ eventKinds[ev.kind] ?? ev.kind }} · {{ opMessage(ev.message) || (ev.outcome && results[ev.outcome]) || ev.outcome }}
                    </div>
                    <div v-for="iv in op.interventions" :key="iv.id" class="small intervention-row">
                      <strong>{{ interventions[iv.action] ?? iv.action }}</strong> · {{ localDate(iv.createdAt) }} · 原因：{{ iv.reason }} · 证据：{{ iv.evidence }}
                    </div>
                  </div>
                </details>
              </div>
            </td>
            <td data-label="处置">
              <PillButton size="small" icon="sliders" @click="openIntervention(op)">人工处置</PillButton>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <Sheet v-model="svcSheet" :title="svcAction ? '实例操作' : '实例管理详情'">
    <div v-if="selectedSvc" class="trade stack">
      <div class="row spread">
        <StatusBadge :status="serviceBadge(selectedSvc.status)" :label="serviceStatuses[selectedSvc.status]" />
        <span class="mono small">{{ selectedSvc.serviceNo }}</span>
      </div>
      <p class="small secondary">上游 {{ selectedSvc.accountName }} · 远端 {{ selectedSvc.remoteId || '待分配' }}</p>
      <div class="admin-live-facts small">
        <span>IP：{{ selectedSvc.ip || '—' }}</span>
        <span>电源：{{ servicePowerLabel(selectedSvc) }}</span>
        <span>最近同步：{{ selectedSvc.lastSyncAt ? localDate(selectedSvc.lastSyncAt) : '尚未同步' }}</span>
        <span v-if="selectedSvc.lastSyncError">同步错误：{{ syncErrorLabels[selectedSvc.lastSyncError] ?? '同步失败' }}</span>
      </div>
      <p v-if="selectedSvc.suspendReason" class="small">暂停原因：{{ suspendReasons[selectedSvc.suspendReason] ?? selectedSvc.suspendReason }}</p>
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>

      <template v-if="svcAction === 'suspend'">
        <label class="stack field-label">暂停原因
          <select v-model="suspendReason">
            <option value="risk_control">风控暂停（续费不解封）</option>
            <option value="overdue">欠费暂停</option>
            <option value="admin_hold">管理策略暂停</option>
          </select>
        </label>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="svcAction = ''">返回</PillButton>
          <PillButton :loading="busy" icon="pause" @click="runSvcAction">确认暂停</PillButton>
        </div>
      </template>

      <template v-else-if="svcAction === 'resume'">
        <div class="stack field-label">
          <div class="row">
            <label for="resume-reason">恢复原因</label>
            <HintIcon label="恢复说明" text="恢复前会核对暂停原因与上游能力，风控暂停须选择「风控解除」。" />
          </div>
          <select id="resume-reason" v-model="resumeReason">
            <option value="risk_cleared">风控解除</option>
            <option value="payment_received">已收款或续费</option>
            <option value="admin_release">管理放行</option>
            <option value="user_request">用户申请</option>
          </select>
        </div>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="svcAction = ''">返回</PillButton>
          <PillButton :loading="busy" icon="check" @click="runSvcAction">确认恢复</PillButton>
        </div>
      </template>

      <template v-else-if="svcAction === 'terminate'">
        <p v-if="requestOnly" class="small">仅向上游申请停用。确认终止后更新本站状态，不自动退款。</p>
        <p v-else role="alert" class="alert-banner">终止「{{ selectedSvc.serviceNo }}」后数据无法恢复。</p>
        <label class="stack field-label">{{ requestOnly ? '停用原因' : '终止原因' }}
          <select v-model="terminateReason">
            <option value="admin_terminate">{{ requestOnly ? '管理员申请停用' : '管理员执行终止' }}</option>
            <option value="customer_request">核准用户终止申请</option>
            <option value="overdue">长期欠费清理</option>
            <option value="risk_control">风控违规清退</option>
          </select>
        </label>
        <Field v-model="confirmNo" :label="'输入「' + selectedSvc.serviceNo + '」确认目标'" autocomplete="off"
          :error="confirmNo && confirmNo.trim() !== selectedSvc.serviceNo ? '实例编号不匹配' : ''" />
        <Reauth />
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="svcAction = ''">取消</PillButton>
          <PillButton :variant="requestOnly ? 'primary' : 'danger'" icon="power" :loading="busy"
            :disabled="confirmNo.trim() !== selectedSvc.serviceNo || !session?.account.recent"
            @click="runSvcAction">{{ requestOnly ? '确认申请停用' : '确认执行终止' }}</PillButton>
        </div>
      </template>

      <div v-else class="form-actions">
        <template v-if="canManage && selectedSvc.capabilities?.power && selectedSvc.status === 'active' && selectedSvc.remoteId">
          <PillButton variant="secondary" icon="power" :disabled="busy" @click="runAdminPower('on')">开机</PillButton>
          <PillButton variant="secondary" icon="power" :disabled="busy" @click="runAdminPower('off')">关机</PillButton>
          <PillButton variant="secondary" icon="refresh" :disabled="busy" @click="runAdminPower('reboot')">重启</PillButton>
        </template>
        <PillButton v-if="!memberAPI && canManage && selectedSvc.status === 'active' && selectedSvc.remoteId" variant="secondary" icon="pause" @click="startSvcAction('suspend')">暂停实例</PillButton>
        <PillButton v-if="!memberAPI && canManage && selectedSvc.status === 'suspended' && selectedSvc.remoteId" variant="secondary" icon="check" @click="startSvcAction('resume')">恢复实例</PillButton>
        <PillButton v-if="canManage && selectedSvc.remoteId && selectedSvc.status !== 'terminated'" variant="secondary" icon="refresh" :disabled="busy" @click="syncService(selectedSvc)">手动同步</PillButton>
        <PillButton v-if="(!memberAPI || (requestOnly && selectedSvc.status !== 'terminating')) && canTerminate && selectedSvc.remoteId && selectedSvc.status !== 'terminated'" variant="outline" icon="power" @click="startSvcAction('terminate')">{{ requestOnly ? '申请停用' : '执行终止' }}</PillButton>
      </div>
    </div>
  </Sheet>

  <Sheet v-model="opSheet" title="人工处置">
    <form v-if="selectedOp" class="trade stack" @submit.prevent="runIntervention">
      <p class="mono small op-key">操作键 {{ selectedOp.requestKey }}</p>
      <p class="small secondary">操作 {{ opActionLabel(selectedOp) }} · 当前状态 {{ opStates[selectedOp.state] ?? selectedOp.state }}</p>
      <label class="stack field-label">处置动作
        <select v-model="opAction">
          <option v-if="canManage" value="lookup">重新查询上游</option>
          <option v-if="canManage && selectedOp.action === 'provision' && !selectedOp.remoteId" value="link">核实并关联远端资源</option>
          <option v-if="canManage && selectedOp.remoteId && ['manual', 'uncertain', 'checking'].includes(selectedOp.state)" value="close_verified">同步核实成功并结案</option>
          <option v-if="canManage && ['manual', 'uncertain', 'checking'].includes(selectedOp.state) && !(selectedOp.action === 'provision' && selectedOp.remoteId)" value="close_unexecuted">确认未执行并结案</option>
          <option v-if="canManage && (selectedOp.state === 'rejected' || selectedOp.resultOutcome === 'rejected')" value="retry">确认未执行并重试</option>
          <option v-if="canRefund && selectedOp.orderId && (selectedOp.state === 'rejected' || selectedOp.resultOutcome === 'rejected')" value="refund">确认未执行并整单退款</option>
        </select>
      </label>
      <Field v-if="opAction === 'link'" v-model="remoteId" label="远端实例号" required maxlength="128" />
      <Field v-model="reason" label="处置原因" required maxlength="256" placeholder="已核实上游未执行" />
      <Field v-model="evidence" label="核实证据" required maxlength="1000" placeholder="工单号或对查结论" />
      <Reauth v-if="opAction !== 'lookup'" />
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div class="form-actions"><PillButton type="submit" :loading="busy"
        :variant="opAction === 'refund' ? 'danger' : 'primary'"
        :disabled="!reason.trim() || !evidence.trim() || (opAction === 'link' && !remoteId.trim()) || (opAction !== 'lookup' && !session?.account.recent)">
        提交处置
      </PillButton></div>
    </form>
  </Sheet>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.data-table th { white-space: nowrap }
.id-line { overflow-wrap: break-word }
.date-line { white-space: nowrap }
@container (width > 1060px) {
  .instances-table, .queue-table, .manual-table { table-layout: fixed }
  .instances-table th:nth-child(1) { width: 26% }
  .instances-table th:nth-child(2) { width: 7.75rem }
  .instances-table th:nth-child(4) { width: 13.25rem }
  .instances-table th:nth-child(5) { width: 13rem }

  .queue-table th:nth-child(1) { width: 23% }
  .queue-table th:nth-child(2) { width: 8.5rem }
  .queue-table th:nth-child(3) { width: 26% }
  .queue-table th:nth-child(5) { width: 10.25rem }

  .manual-table th:nth-child(1) { width: 26% }
  .manual-table th:nth-child(2) { width: 8.5rem }
  .manual-table th:nth-child(3) { width: 24% }
  .manual-table th:nth-child(5) { width: 8.5rem }
}
@container (max-width: 1060px) {
  .instances-table, .queue-table, .manual-table { table-layout: auto }
  .date-line { white-space: normal }
}
.pill-link {
  display: inline-flex; align-items: center; justify-content: center; gap: var(--space-sm);
  min-height: var(--control-height); max-width: 100%; padding-inline: 18px;
  border: var(--line) solid var(--border); border-radius: var(--radius-pill);
  background: var(--surface); color: var(--link); font: var(--button);
  text-decoration: none; transition: background-color var(--selection) ease, border-color var(--selection) ease;
}
.pill-link:hover { background: var(--brand-soft); border-color: var(--border-hover); text-decoration: none }

.notice { color: var(--success) }
.alert-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--danger-soft); color: var(--danger); font: var(--body);
}

.cell-stack { display: flex; flex-direction: column; align-items: flex-start; gap: var(--space-xs); min-width: 0; text-align: left }
.cell-actions { display: flex; flex-wrap: wrap; gap: var(--space-sm); min-width: 0 }
.detail-cell { gap: var(--space-sm) }
.alert-note, .warn-text, .error-text { color: var(--danger); font: var(--body-small) }
.warn-text { color: var(--warning) }
.alert-note { padding: var(--space-sm); background: var(--danger-soft); border-radius: var(--radius-control) }
.safe-message { margin: 0 }

.timeline { min-width: 0; max-width: 100% }
summary { min-height: var(--touch); cursor: pointer; font: var(--label); color: var(--link); display: flex; align-items: center; white-space: nowrap }
.timeline-list { display: grid; gap: 6px; padding: var(--space-sm); background: var(--surface-subtle); border-radius: var(--radius-control); text-align: left; overflow-wrap: break-word }
.intervention-row { padding-top: 6px; border-top: var(--line) solid var(--divider) }

.sync-account-list { display: grid; gap: var(--space-sm) }
.sync-account-row { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: var(--space-sm); padding: var(--space-sm) 0; border-top: var(--line) solid var(--divider) }
.sync-account-row:first-child { border-top: 0 }
.sync-account-main { display: flex; flex-direction: column; gap: 3px; min-width: 0; flex: 1 1 16rem; overflow-wrap: anywhere }
.sync-ok { color: var(--success); font: var(--body-small) }
.admin-live-facts { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 13rem), 1fr)); gap: var(--space-xs); color: var(--text-secondary) }
.field-label { gap: var(--field-gap) }
.op-key { padding: var(--space-sm) var(--space-md); background: var(--surface-subtle); border-radius: var(--radius-control) }
</style>
