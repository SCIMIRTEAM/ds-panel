<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Reauth from '../portal/Reauth.vue'
import { api, message, session } from '../portal/api'
import {
  localDate, opActions, opBadge, opStates, serviceBadge, serviceStatuses,
  suspendReasons, type Operation, type Service,
} from '../portal/commerce'

const has = (perm: string) => session.value?.account.permissions.includes(perm)
const canManage = computed(() => has('service.manage'))
const canTerminate = computed(() => has('service.terminate'))
const canRefund = computed(() => has('refund.review'))

const tab = ref<'instances' | 'queue' | 'manual'>(has('delivery.read') ? 'instances' : 'manual')
const servicesList = ref<Service[]>([])
const operations = ref<Operation[]>([])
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
    const oq = new URLSearchParams()
    if (stateFilter.value) oq.set('state', stateFilter.value)
    reqs.push(api<{ operations: Operation[] }>('admin/operations?' + oq).then(r => { operations.value = r.operations }))
    await Promise.all(reqs)
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

function openService(s: Service) {
  selectedSvc.value = s
  svcAction.value = ''
  error.value = ''
  confirmNo.value = ''
  suspendReason.value = 'risk_control'
  resumeReason.value = s.suspendReason === 'risk_control' ? 'risk_cleared' : s.suspendReason === 'overdue' ? 'payment_received' : 'admin_release'
  terminateReason.value = s.terminationReason || 'admin_terminate'
  svcSheet.value = true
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
      notice.value = '终止操作已授权并入队。'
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
    await api('admin/services/sync', { serviceId: s.id })
    notice.value = '已合并至状态同步队列。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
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
      notice.value = '已完成远端对查并记录审计证据。'
    } else if (opAction.value === 'link') {
      await api('admin/operations/link', { ...base, remoteId: remoteId.value.trim() })
      notice.value = '已核验远端资源并关联实例。'
    } else if (opAction.value === 'close_verified') {
      await api('admin/operations/close', { ...base, resolution: 'verified_succeeded' })
      notice.value = '已通过实时同步核验远端实况并完成结案。'
    } else if (opAction.value === 'close_unexecuted') {
      await api('admin/operations/close', { ...base, resolution: 'confirmed_unexecuted' })
      notice.value = '已核实未执行并结案，现可按需重试或由财务发起原路退款。'
    } else if (opAction.value === 'retry') {
      await api('admin/operations/retry', base)
      notice.value = '已确认未执行并按原操作键重新入队。'
    } else if (opAction.value === 'refund') {
      await api('admin/operations/refund', base, requestKey)
      notice.value = '已确认未执行并完成整单退款。'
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
  <header class="page-header">
    <div>
      <h1>实例与上游处置</h1>
      <p>跟踪实例生命周期、上游交付队列与异常人工核实</p>
    </div>
    <div class="action-row">
      <a v-if="has('catalog.manage')" class="pill-link" href="/admin/upstreams"><Icon name="cloud" :size="16" />上游账号</a>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新数据</PillButton>
    </div>
  </header>

  <Segments v-model="tab" label="实例管理视图" :options="tabs" />
  <p v-if="notice" role="status" class="notice-banner">{{ notice }}</p>
  <Card v-if="failure">
    <LoadState state="error" :title="failure" @retry="load" />
  </Card>

  <template v-else-if="tab === 'instances'">
    <form class="toolbar filter-bar" @submit.prevent="load">
      <label class="stack filter-control">实例状态
        <select v-model="statusFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in serviceStatuses" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选</PillButton>
    </form>
    <Card v-if="!servicesList.length">
      <LoadState state="empty" title="暂无实例" description="已付款且配置有效上游适配器的订单会自动生成实例。" />
    </Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table">
        <thead>
          <tr><th>实例</th><th>状态</th><th>上游与远端</th><th>到期 / 修订</th><th>操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="s in servicesList" :key="s.id">
            <td data-label="实例">
              <div class="cell-stack">
                <strong>{{ s.name }}</strong>
                <span class="mono small secondary">{{ s.serviceNo }}</span>
                <span class="mono small secondary">用户 {{ s.userId }}</span>
              </div>
            </td>
            <td data-label="状态">
              <div class="cell-stack">
                <StatusBadge :status="serviceBadge(s.status)" :label="serviceStatuses[s.status]" />
                <span v-if="s.status === 'unknown'" class="small warn-text">
                  待核对 · 上次可信状态 {{ serviceStatuses[s.lastTrustedStatus] }} · 远端原始态 {{ s.rawRemoteStatus || '—' }}
                </span>
                <span v-if="s.suspendReason" class="small secondary">暂停原因 · {{ suspendReasons[s.suspendReason] ?? s.suspendReason }}</span>
                <p v-if="s.terminationRequestedAt && s.status !== 'terminated'" role="alert" class="small alert-note">
                  收到终止申请（{{ localDate(s.terminationRequestedAt) }}），终止期间已禁止续费。
                </p>
              </div>
            </td>
            <td data-label="上游与远端">
              <div class="cell-stack small">
                <span>上游 {{ s.accountName }}（{{ s.pluginId }}）</span>
                <span class="mono secondary">远端 {{ s.remoteId || '待分配' }}</span>
              </div>
            </td>
            <td data-label="到期 / 修订">
              <div class="cell-stack small secondary">
                <span>到期 {{ s.expiresAt ? localDate(s.expiresAt) : '—' }}</span>
                <span>修订 r{{ s.remoteRevision }}</span>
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
    <form class="toolbar filter-bar" @submit.prevent="load">
      <label class="stack filter-control">操作状态
        <select v-model="stateFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in opStates" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选</PillButton>
    </form>
    <Card v-if="!operations.length">
      <LoadState state="empty" title="暂无上游操作" description="开通、续费、暂停、恢复与终止操作会按顺序记录在此。" />
    </Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table">
        <thead>
          <tr><th>操作与实例</th><th>状态</th><th>上游与订单</th><th>重试与远端</th><th>时间线与处置</th></tr>
        </thead>
        <tbody>
          <tr v-for="op in operations" :key="op.id">
            <td data-label="操作与实例">
              <div class="cell-stack">
                <strong>{{ opActions[op.action] ?? op.action }} · {{ op.serviceName }}</strong>
                <span class="mono small secondary">操作键 {{ op.requestKey }}</span>
              </div>
            </td>
            <td data-label="状态">
              <StatusBadge :status="opBadge(op.state)" :label="opStates[op.state] ?? op.state" />
            </td>
            <td data-label="上游与订单">
              <div class="cell-stack small">
                <span>上游 {{ op.accountName }}</span>
                <span v-if="op.orderNo" class="mono secondary">订单 {{ op.orderNo }}（{{ op.orderPayState }}）</span>
              </div>
            </td>
            <td data-label="重试与远端">
              <div class="cell-stack small">
                <span>重试 {{ op.attempts }} · 对查 {{ op.lookupAttempts }}</span>
                <span class="mono secondary">远端 {{ op.remoteId || '未分配' }} {{ op.remoteTaskId ? '· 任务 ' + op.remoteTaskId : '' }}</span>
                <span v-if="op.errorCode || op.safeMessage" class="small error-text">{{ op.errorCode }} {{ op.safeMessage }}</span>
              </div>
            </td>
            <td data-label="时间线与处置">
              <div class="cell-stack detail-cell">
                <PillButton v-if="['manual', 'uncertain', 'checking', 'rejected'].includes(op.state)" variant="secondary" size="small" @click="openIntervention(op)">人工处置</PillButton>
                <details v-if="op.events?.length" class="timeline">
                  <summary>操作时间线（{{ op.events.length }}）</summary>
                  <div class="timeline-list">
                    <div v-for="ev in op.events" :key="ev.id" class="small secondary">
                      {{ localDate(ev.occurredAt) }} · [{{ ev.kind }}] {{ ev.message || ev.outcome }}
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
    <Card :entrance="0" class="guide-card">
      <template #title><Icon name="alert" module />人工处置守则</template>
      <p class="secondary small">
        仅提供重新查询、核实后关联已有远端资源、确认未执行后重试或整单退款。系统不提供直接修改支付结果或远端成功状态的入口；所有处置均记录证据、操作者与原因。
      </p>
    </Card>
    <Card v-if="!manualOps.length">
      <LoadState state="empty" title="暂无待人工处置项" description="所有上游操作均已收敛，或正在自动退避对查中。" />
    </Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table">
        <thead>
          <tr><th>操作与服务</th><th>状态</th><th>上游与操作键</th><th>结果与时间线</th><th>处置</th></tr>
        </thead>
        <tbody>
          <tr v-for="op in manualOps" :key="op.id">
            <td data-label="操作与服务">
              <div class="cell-stack">
                <strong>{{ opActions[op.action] ?? op.action }} · {{ op.serviceNo }}</strong>
                <span class="mono small secondary">操作号 {{ op.id }}</span>
                <span v-if="op.orderNo" class="mono small secondary">关联订单 {{ op.orderNo }}（支付 {{ op.orderPayState }}）</span>
              </div>
            </td>
            <td data-label="状态">
              <StatusBadge :status="opBadge(op.state)" :label="opStates[op.state] ?? op.state" />
            </td>
            <td data-label="上游与操作键">
              <div class="cell-stack small">
                <span>上游账号 {{ op.accountName }}（{{ op.accountId }}）</span>
                <span class="mono small">操作键 {{ op.requestKey }}</span>
                <span class="mono small secondary">远端引用 {{ op.remoteId || '无' }} / 任务 {{ op.remoteTaskId || '无' }}</span>
              </div>
            </td>
            <td data-label="结果与时间线">
              <div class="cell-stack detail-cell">
                <span class="small">最后结果 {{ op.resultOutcome || '未回传' }} · 错误码 {{ op.errorCode || '无' }} · 尝试 {{ op.attempts }} 次 / 对查 {{ op.lookupAttempts }} 次</span>
                <p v-if="op.safeMessage" class="small secondary safe-message">{{ op.safeMessage }}</p>
                <details class="timeline">
                  <summary>时间线与处置记录（{{ (op.events?.length ?? 0) + (op.interventions?.length ?? 0) }}）</summary>
                  <div class="timeline-list">
                    <div v-for="ev in op.events" :key="ev.id" class="small secondary">
                      {{ localDate(ev.occurredAt) }} · [{{ ev.kind }}] {{ ev.message || ev.outcome }}
                    </div>
                    <div v-for="iv in op.interventions" :key="iv.id" class="small intervention-row">
                      <strong>{{ iv.action }}</strong> · {{ localDate(iv.createdAt) }} · 原因：{{ iv.reason }} · 证据：{{ iv.evidence }}
                    </div>
                  </div>
                </details>
              </div>
            </td>
            <td data-label="处置">
              <PillButton size="small" icon="sliders" @click="openIntervention(op)">进入人工处置</PillButton>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <Sheet v-model="svcSheet" :title="svcAction ? '实例生命周期操作' : '实例管理详情'">
    <div v-if="selectedSvc" class="trade stack">
      <div class="row spread">
        <StatusBadge :status="serviceBadge(selectedSvc.status)" :label="serviceStatuses[selectedSvc.status]" />
        <span class="mono small">{{ selectedSvc.serviceNo }}</span>
      </div>
      <p class="small secondary">上游 {{ selectedSvc.accountName }} · 远端 {{ selectedSvc.remoteId || '待分配' }}</p>
      <p v-if="selectedSvc.suspendReason" class="small">暂停原因：{{ suspendReasons[selectedSvc.suspendReason] ?? selectedSvc.suspendReason }}</p>
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>

      <template v-if="svcAction === 'suspend'">
        <label class="stack field-label">暂停业务原因
          <select v-model="suspendReason">
            <option value="risk_control">风控暂停（续费不可自动解封）</option>
            <option value="overdue">欠费暂停</option>
            <option value="admin_hold">管理策略暂停</option>
          </select>
        </label>
        <div class="action-row">
          <PillButton :loading="busy" icon="pause" @click="runSvcAction">确认暂停</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="svcAction = ''">返回</PillButton>
        </div>
      </template>

      <template v-else-if="svcAction === 'resume'">
        <p class="secondary small">恢复前将校验业务原因匹配及上游恢复能力；风控暂停必须选择「风控解除」。</p>
        <label class="stack field-label">恢复业务原因
          <select v-model="resumeReason">
            <option value="risk_cleared">风控解除</option>
            <option value="payment_received">确认已收款/续费</option>
            <option value="admin_release">管理放行</option>
            <option value="user_request">用户申请</option>
          </select>
        </label>
        <div class="action-row">
          <PillButton :loading="busy" icon="check" @click="runSvcAction">确认恢复</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="svcAction = ''">返回</PillButton>
        </div>
      </template>

      <template v-else-if="svcAction === 'terminate'">
        <p>即将执行终止「<strong>{{ selectedSvc.serviceNo }}</strong>」。<strong class="consequence">终止后数据将无法恢复。</strong></p>
        <label class="stack field-label">终止原因
          <select v-model="terminateReason">
            <option value="admin_terminate">管理员执行终止</option>
            <option value="customer_request">核准用户终止申请</option>
            <option value="overdue">长期欠费清理</option>
            <option value="risk_control">风控违规清退</option>
          </select>
        </label>
        <Field v-model="confirmNo" :label="'输入「' + selectedSvc.serviceNo + '」确认目标'" autocomplete="off"
          :error="confirmNo && confirmNo.trim() !== selectedSvc.serviceNo ? '实例编号不匹配' : ''" />
        <Reauth />
        <div class="action-row">
          <PillButton variant="danger" size="large" icon="power" :loading="busy"
            :disabled="confirmNo.trim() !== selectedSvc.serviceNo || !session?.account.recent"
            @click="runSvcAction">确认执行终止</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="svcAction = ''">取消</PillButton>
        </div>
      </template>

      <div v-else class="action-row">
        <PillButton v-if="canManage && selectedSvc.status === 'active' && selectedSvc.remoteId" variant="secondary" icon="pause" @click="startSvcAction('suspend')">暂停实例</PillButton>
        <PillButton v-if="canManage && selectedSvc.status === 'suspended' && selectedSvc.remoteId" variant="secondary" icon="check" @click="startSvcAction('resume')">恢复实例</PillButton>
        <PillButton v-if="canManage && selectedSvc.remoteId && selectedSvc.status !== 'terminated'" variant="secondary" icon="refresh" :disabled="busy" @click="syncService(selectedSvc)">手动同步</PillButton>
        <PillButton v-if="canTerminate && selectedSvc.remoteId && selectedSvc.status !== 'terminated'" variant="outline" icon="power" @click="startSvcAction('terminate')">执行终止</PillButton>
      </div>
    </div>
  </Sheet>

  <Sheet v-model="opSheet" title="人工处置">
    <form v-if="selectedOp" class="trade stack" @submit.prevent="runIntervention">
      <p class="mono small op-key">操作键 {{ selectedOp.requestKey }}</p>
      <p class="small secondary">操作 {{ opActions[selectedOp.action] ?? selectedOp.action }} · 当前状态 {{ opStates[selectedOp.state] ?? selectedOp.state }}</p>
      <label class="stack field-label">处置动作
        <select v-model="opAction">
          <option v-if="canManage" value="lookup">重新查询上游（LookupOperation）</option>
          <option v-if="canManage && selectedOp.action === 'provision' && !selectedOp.remoteId" value="link">核实后关联已有远端资源</option>
          <option v-if="canManage && selectedOp.remoteId && ['manual', 'uncertain', 'checking'].includes(selectedOp.state)" value="close_verified">实时同步核验远端实况后结案（成功）</option>
          <option v-if="canManage && ['manual', 'uncertain', 'checking'].includes(selectedOp.state) && !(selectedOp.action === 'provision' && selectedOp.remoteId)" value="close_unexecuted">核实未执行后结案（解锁重试或退款）</option>
          <option v-if="canManage && (selectedOp.state === 'rejected' || selectedOp.resultOutcome === 'rejected')" value="retry">确认未执行后按原键重试</option>
          <option v-if="canRefund && selectedOp.orderId && (selectedOp.state === 'rejected' || selectedOp.resultOutcome === 'rejected')" value="refund">确认未执行后触发整单退款</option>
        </select>
      </label>
      <Field v-if="opAction === 'link'" v-model="remoteId" label="已核实的远端实例号（将校验证实存在与唯一性）" required maxlength="128" />
      <Field v-model="reason" label="处置原因" required maxlength="256" placeholder="例如：已通过上游控制台核实操作未执行" />
      <Field v-model="evidence" label="核实证据" required maxlength="1000" placeholder="记录工单号、上游日志摘要或对查结论" />
      <Reauth v-if="opAction !== 'lookup'" />
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div><PillButton type="submit" :loading="busy"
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
.pill-link {
  display: inline-flex; align-items: center; justify-content: center; gap: 6px;
  min-height: var(--control-height); max-width: 100%; padding: 0 14px;
  border: var(--line) solid var(--border); border-radius: var(--radius-pill);
  background: var(--surface); color: var(--link); font: var(--button);
  text-decoration: none; transition: background-color var(--selection) ease, border-color var(--selection) ease;
}
.pill-link:hover { background: var(--brand-soft); border-color: var(--border-hover); text-decoration: none }

.notice-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--success-soft); color: var(--success);
  border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border)); font: var(--body);
}
.alert-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--danger-soft); color: var(--danger); font: var(--body);
}

.filter-bar {
  padding: var(--space-lg); background: var(--surface);
  border: var(--line) solid var(--border); border-radius: var(--radius-card);
}
.filter-control { flex: 1 1 200px; min-width: 0 }
.filter-bar .pill { flex: none }

.cell-stack { display: flex; flex-direction: column; align-items: flex-start; gap: 4px; min-width: 0; text-align: left }
.cell-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 6px; min-width: 0 }
.detail-cell { gap: var(--space-sm) }
.alert-note, .warn-text, .error-text { color: var(--danger); font: var(--body-small) }
.warn-text { color: var(--warning) }
.alert-note { padding: var(--space-sm); background: var(--danger-soft); border-radius: var(--radius-control) }
.safe-message { margin: 0 }

.timeline { min-width: 0 }
summary { min-height: var(--touch); cursor: pointer; font: var(--label); color: var(--link); display: flex; align-items: center }
.timeline-list { display: grid; gap: 6px; padding: var(--space-sm); background: var(--surface-subtle); border-radius: var(--radius-control) }
.intervention-row { padding-top: 6px; border-top: var(--line) solid var(--divider) }

.guide-card p { line-height: 1.7 }
.field-label { min-width: 0; font: var(--label) }
.op-key { padding: var(--space-sm) var(--space-md); background: var(--surface-subtle); border-radius: var(--radius-control) }
.consequence { color: var(--danger) }

@media (max-width: 640px) {
  .cell-stack { align-items: flex-end; text-align: right }
}
</style>
