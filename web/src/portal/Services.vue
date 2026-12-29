<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Reauth from './Reauth.vue'
import { api, message, session } from './api'
import {
  cycles, localDate, money, opActions, opBadge, opStates, serviceBadge, serviceStatuses,
  suspendReasons, type Order, type Service, type Wallet,
} from './commerce'

const list = ref<Service[]>()
const status = ref('')
const offset = ref(0)
const current = ref<Service>()
const open = ref(false)
const action = ref<'' | 'renew' | 'balance' | 'suspend' | 'resume' | 'terminate'>('')
const renewCycle = ref<keyof typeof cycles>('month')
const renewOrder = ref<Order>()
const wallet = ref<Wallet>()
const confirmNo = ref('')
const terminateReason = ref('customer_request')
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')
let requestKey = ''

const titles = {
  renew: '续费实例',
  balance: '确认余额支付续费',
  suspend: '暂停实例',
  resume: '恢复实例',
  terminate: '申请终止实例',
}

const shortage = computed(() => {
  if (!wallet.value || !renewOrder.value) return ''
  const delta = BigInt(renewOrder.value.amountMinor) - BigInt(wallet.value.availableMinor)
  return delta > 0n ? money(delta.toString(), renewOrder.value.currency) : ''
})

async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  const q = new URLSearchParams({ offset: String(start) })
  if (status.value) q.set('status', status.value)
  try {
    list.value = (await api<{ services: Service[] }>('services?' + q)).services
    offset.value = start
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

async function openDetail(item: Service) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  action.value = ''
  renewOrder.value = undefined
  wallet.value = undefined
  confirmNo.value = ''
  terminateReason.value = 'customer_request'
  try {
    const res = await api<{ services: Service[] }>('services?id=' + item.id)
    current.value = res.services[0] ?? item
    renewCycle.value = current.value.cycle
    open.value = true
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

function begin(next: 'renew' | 'suspend' | 'resume' | 'terminate') {
  requestKey = crypto.randomUUID()
  error.value = ''
  confirmNo.value = ''
  action.value = next
}

async function createRenew() {
  const s = current.value
  if (!s || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const { order } = await api<{ order: Order }>('services/renew', {
      serviceId: s.id, version: s.version, cycle: renewCycle.value,
    }, requestKey)
    renewOrder.value = order
    wallet.value = (await api<{ wallet: Wallet }>('me/wallet')).wallet
    requestKey = crypto.randomUUID()
    action.value = 'balance'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}

async function payRenew() {
  const o = renewOrder.value
  if (!o || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('orders/balance', { id: o.id, version: o.version }, requestKey)
    open.value = false
    notice.value = '续费订单已支付，正在核对远端续费结果。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load(offset.value)
}

async function submitLifecycle(kind: 'suspend' | 'resume') {
  const s = current.value
  if (!s || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('services/' + kind, { serviceId: s.id, version: s.version }, requestKey)
    open.value = false
    notice.value = kind === 'suspend' ? '暂停操作已入队，请稍后刷新查看状态。' : '恢复操作已入队，请稍后刷新查看状态。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load(offset.value)
}

async function submitTerminateRequest() {
  const s = current.value
  if (!s || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('services/terminate-request', {
      serviceId: s.id, version: s.version, confirmNo: confirmNo.value.trim(), reason: terminateReason.value,
    })
    open.value = false
    notice.value = '终止申请已提交，实例已进入终止中并阻止新续费，等待运营人员复核执行。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load(offset.value)
}

async function triggerSync(item: Service) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    await api('services/sync', { serviceId: item.id })
    notice.value = '已加入同步队列，稍后刷新查看最新状态。'
  } catch (err) {
    if (open.value) error.value = message(err)
    else failure.value = message(err)
  } finally { busy.value = false }
}

function canRenew(s: Service) {
  return !!s.remoteId && s.status !== 'terminated' && s.status !== 'terminating' && s.status !== 'provisioning'
}
function powerKind(s: Service): 'suspend' | 'resume' | '' {
  if (s.status === 'active' && s.remoteId && !s.activeOperation) return 'suspend'
  if (s.status === 'suspended' && s.suspendReason !== 'risk_control' && s.suspendReason !== 'admin_hold' && !s.activeOperation) return 'resume'
  return ''
}
async function openAction(item: Service, kind: 'renew' | 'suspend' | 'resume') {
  await openDetail(item)
  if (open.value && current.value) begin(kind)
}
function specRows(s: Service) {
  return Object.entries(s.options)
}

onMounted(() => load())
</script>

<template>
  <div class="stack services-page">
    <header class="page-header">
      <div class="head-copy">
        <span class="eyebrow">INSTANCE FLEET</span>
        <h1>我的服务器</h1>
        <p>实时掌握实例状态、规格配置与到期时间，快捷处理续费和电源操作。</p>
      </div>
      <div class="action-row">
        <span v-if="list" class="chip total-chip"><Icon name="server" :size="14" />{{ list.length }} 台实例</span>
        <a class="shop-link" href="/shop">前往商城</a>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新列表</PillButton>
      </div>
    </header>

    <form class="toolbar service-toolbar" @submit.prevent="load()">
      <label class="filter-field">实例状态
        <select v-model="status">
          <option value="">全部状态</option>
          <option v-for="(label, key) in serviceStatuses" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选实例</PillButton>
    </form>

    <p v-if="notice" role="status" class="notice">{{ notice }}</p>
    <Card v-if="failure || !list">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load()" />
    </Card>
    <Card v-else-if="!list.length">
      <LoadState state="empty" title="暂无服务器实例" description="在商城下单并完成余额支付后，实例将自动开通并显示在此处。" />
      <div class="empty-cta"><a class="shop-cta" href="/shop">前往商城选购</a></div>
    </Card>
    <div v-else class="card-grid service-grid">
      <Card v-for="(s, i) in list" :key="s.id" :entrance="i" class="service-card">
        <template #title><Icon name="server" module />{{ s.name }}</template>
        <template #action><StatusBadge :status="serviceBadge(s.status)" :label="serviceStatuses[s.status]" /></template>

        <div class="service-body stack">
          <div class="row meta-row">
            <span class="mono service-no">{{ s.serviceNo }}</span>
            <span class="chip cycle-chip">{{ cycles[s.cycle] }}</span>
          </div>

          <p v-if="s.status === 'unknown'" class="small callout">
            上次可信状态 · {{ serviceStatuses[s.lastTrustedStatus] }}（请等待核对，不会自动终止或退款）
          </p>
          <p v-if="s.suspendReason" class="small callout suspend-callout">
            暂停原因 · {{ suspendReasons[s.suspendReason] ?? s.suspendReason }}
          </p>

          <dl class="kv-list">
            <div v-for="([key, val]) in specRows(s)" :key="key" class="kv-row">
              <dt>{{ key }}</dt>
              <dd class="mono">{{ val }}</dd>
            </div>
            <div class="kv-row">
              <dt>远端标识</dt>
              <dd class="mono">{{ s.remoteId || '待分配' }}</dd>
            </div>
            <div class="kv-row">
              <dt>到期时间</dt>
              <dd class="mono">{{ s.expiresAt ? localDate(s.expiresAt) : '—' }}</dd>
            </div>
            <div class="kv-row">
              <dt>最近同步</dt>
              <dd class="mono">{{ s.lastSyncAt ? localDate(s.lastSyncAt) : '尚未同步' }}</dd>
            </div>
          </dl>

          <p v-if="s.activeOperation" class="op-banner small">
            <Icon name="refresh" :size="14" />
            <span>进行中 · {{ opActions[s.activeOperation.action] ?? s.activeOperation.action }}（{{ opStates[s.activeOperation.state] ?? s.activeOperation.state }}）</span>
          </p>
        </div>

        <template #footer>
          <div class="action-row card-actions">
            <PillButton variant="secondary" size="small" icon="right" @click="openDetail(s)">查看详情</PillButton>
            <PillButton v-if="canRenew(s)" variant="ghost" size="small" icon="clock" :disabled="busy" @click="openAction(s, 'renew')">快捷续费</PillButton>
            <PillButton v-if="powerKind(s)" variant="ghost" size="small" icon="power" :disabled="busy"
              @click="openAction(s, powerKind(s) as 'suspend' | 'resume')">电源操作</PillButton>
            <PillButton v-if="s.remoteId && s.status !== 'terminated'" variant="ghost" size="small" icon="refresh" :disabled="busy" @click="triggerSync(s)">同步</PillButton>
          </div>
        </template>
      </Card>
    </div>

    <div v-if="offset || list?.length === 30" class="row spread pager">
      <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 30)">上一页</PillButton>
      <PillButton variant="secondary" :disabled="list?.length !== 30 || busy" @click="load(offset + 30)">下一页</PillButton>
    </div>
  </div>

  <Sheet v-model="open" :title="action ? titles[action] : '实例详情'">
    <div v-if="current" class="trade stack detail-sheet">
      <div class="sheet-status row spread">
        <StatusBadge :status="serviceBadge(current.status)" :label="serviceStatuses[current.status]" />
        <span class="secondary small">{{ cycles[current.cycle] }}</span>
      </div>
      <p class="mono service-no">{{ current.serviceNo }}</p>
      <p v-if="current.status === 'unknown'" role="status" class="callout">
        远端返回未识别状态「{{ current.rawRemoteStatus || 'unknown' }}」，当前显示待核对。上次可信状态：{{ serviceStatuses[current.lastTrustedStatus] }}。
      </p>
      <dl class="kv-list sheet-kv">
        <div class="kv-row">
          <dt>远端实例号</dt>
          <dd class="mono">{{ current.remoteId || '待分配' }}</dd>
        </div>
        <div class="kv-row">
          <dt>到期时间</dt>
          <dd class="mono">{{ current.expiresAt ? localDate(current.expiresAt) + ' · ' + session?.timezone : '—' }}</dd>
        </div>
        <div class="kv-row">
          <dt>最近同步</dt>
          <dd class="mono">{{ current.lastSyncAt ? localDate(current.lastSyncAt) : '尚未同步' }}</dd>
        </div>
        <div v-for="(val, key) in current.options" :key="key" class="kv-row">
          <dt>{{ key }}</dt><dd>{{ val }}</dd>
        </div>
      </dl>
      <p v-if="current.suspendReason === 'risk_control'" role="alert" class="alert-box">
        该实例因风控暂停，续费不会自动解封，请联系管理员核验。
      </p>
      <p v-if="current.status === 'terminating'" role="alert" class="alert-box">
        已进入终止流程，终止期间已阻止新续费，等待运营人员复核执行。
      </p>
      <p v-if="error" role="alert" class="alert-box">{{ error }}</p>

      <template v-if="action === 'renew'">
        <label class="stack">续费周期
          <select v-model="renewCycle">
            <option v-for="(label, key) in cycles" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
        <p class="secondary small">续费以远端确认的新到期时间为准，断连恢复后同一续费只延长一次。</p>
        <div class="action-row">
          <PillButton :loading="busy" icon="clock" @click="createRenew">创建续费订单</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="action = ''">返回</PillButton>
        </div>
      </template>

      <template v-else-if="action === 'balance' && renewOrder && wallet">
        <p class="mono">续费单 {{ renewOrder.orderNo }}</p>
        <div class="row spread"><span>应付金额</span><span class="amount">{{ money(renewOrder.amountMinor, renewOrder.currency) }}</span></div>
        <div class="row spread"><span>可用余额</span><span class="amount">{{ money(wallet.availableMinor, wallet.currency) }}</span></div>
        <p v-if="wallet.frozen" role="alert" class="alert-box">对账发现差异，资金操作已暂停。</p>
        <p v-else-if="shortage" role="alert" class="alert-box">余额不足，还差 {{ shortage }}</p>
        <div class="action-row">
          <PillButton :disabled="wallet.frozen || !!shortage" :loading="busy" @click="payRenew">确认余额支付</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="action = ''">返回</PillButton>
        </div>
      </template>

      <template v-else-if="action === 'suspend'">
        <p>将向上游发起暂停请求，实例关联和到期时间保持不变。</p>
        <div class="action-row">
          <PillButton :loading="busy" icon="pause" @click="submitLifecycle('suspend')">确认暂停</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="action = ''">取消</PillButton>
        </div>
      </template>

      <template v-else-if="action === 'resume'">
        <p>将核对暂停原因与上游能力后发起恢复请求。若上游不支持恢复，将明确提示而不会自动新开实例。</p>
        <div class="action-row">
          <PillButton :loading="busy" icon="check" @click="submitLifecycle('resume')">确认恢复</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="action = ''">取消</PillButton>
        </div>
      </template>

      <template v-else-if="action === 'terminate'">
        <p>即将申请终止「<strong>{{ current.serviceNo }}</strong>」。<strong class="consequence">终止后数据将无法恢复。</strong></p>
        <p class="secondary small">提交终止申请后将立即阻止新续费，需重新验证身份并由运营人员最终执行。</p>
        <label class="stack">终止原因
          <select v-model="terminateReason">
            <option value="customer_request">自主申请终止</option>
            <option value="no_longer_needed">业务不再需要</option>
            <option value="other">其他原因</option>
          </select>
        </label>
        <Field v-model="confirmNo" :label="'输入「' + current.serviceNo + '」确认目标'" autocomplete="off"
          :error="confirmNo && confirmNo.trim() !== current.serviceNo ? '实例编号不匹配' : ''" />
        <Reauth />
        <div class="action-row">
          <PillButton variant="danger" size="large" icon="power" :loading="busy"
            :disabled="confirmNo.trim() !== current.serviceNo || !session?.account.recent"
            @click="submitTerminateRequest">确认提交终止申请</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="action = ''">取消</PillButton>
        </div>
      </template>

      <template v-else>
        <div v-if="current.status !== 'terminated'" class="action-row">
          <PillButton v-if="current.remoteId && current.status !== 'terminating' && current.status !== 'provisioning'"
            icon="clock" :disabled="busy" @click="begin('renew')">续费</PillButton>
          <PillButton v-if="current.status === 'active' && current.remoteId && !current.activeOperation"
            variant="secondary" icon="pause" :disabled="busy" @click="begin('suspend')">暂停</PillButton>
          <PillButton v-if="current.status === 'suspended' && current.suspendReason !== 'risk_control' && current.suspendReason !== 'admin_hold' && !current.activeOperation"
            variant="secondary" icon="check" :disabled="busy" @click="begin('resume')">恢复</PillButton>
          <PillButton v-if="current.remoteId" variant="secondary" icon="refresh" :disabled="busy" @click="triggerSync(current)">手动刷新</PillButton>
          <PillButton v-if="current.status !== 'terminating' && current.status !== 'provisioning'"
            variant="outline" icon="power" :disabled="busy" @click="begin('terminate')">申请终止</PillButton>
          <a :href="'/tickets#service=' + current.id">提交工单</a>
        </div>
        <details v-if="current.operations?.length" class="detail timeline">
          <summary>操作记录与时间线（{{ current.operations.length }}）</summary>
          <div class="stack timeline-list">
            <div v-for="op in current.operations" :key="op.id" class="stack op-card detail">
              <div class="row spread">
                <strong>{{ opActions[op.action] ?? op.action }}</strong>
                <StatusBadge :status="opBadge(op.state)" :label="opStates[op.state] ?? op.state" />
              </div>
              <span class="mono small secondary">操作键 {{ op.requestKey }}</span>
              <p v-if="op.safeMessage" class="small secondary">{{ op.safeMessage }}</p>
              <div v-for="ev in op.events" :key="ev.id" class="small secondary event-line">
                {{ localDate(ev.occurredAt) }} · {{ ev.message || ev.kind }}
              </div>
            </div>
          </div>
        </details>
      </template>
    </div>
  </Sheet>
</template>

<style scoped>
.head-copy { display: grid; gap: var(--space-xs); min-width: 0 }
.head-copy p { margin-top: var(--space-xs) }
.shop-link { text-decoration: none }
.shop-link:hover { text-decoration: underline }
.total-chip { background: var(--surface); color: var(--text-secondary); border: var(--line) solid var(--border) }
.service-toolbar { padding: var(--space-md); background: var(--surface); border: var(--line) solid var(--border); border-radius: var(--radius-card) }
.filter-field { display: grid; gap: 6px; flex: 1 1 180px; min-width: 0; max-width: 100%; font: var(--label) }
.service-toolbar .pill { flex: 0 1 auto }
.notice {
  padding: var(--space-md) var(--space-lg);
  background: var(--brand-soft);
  color: var(--link);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  font: var(--body-strong);
}
.service-card { grid-template-rows: auto minmax(0, 1fr) auto }
.service-body { gap: var(--space-md) }
.meta-row { justify-content: space-between }
.service-no { font: var(--body-strong); font-family: var(--mono); color: var(--heading) }
.cycle-chip { background: var(--surface-subtle); color: var(--text-secondary); font-weight: 500 }
.callout {
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-control);
  background: var(--warning-soft);
  color: var(--warning);
  line-height: 1.5;
}
.suspend-callout { background: var(--surface-subtle); color: var(--text-secondary) }
.kv-list { display: grid; gap: 0; margin: 0; border-top: var(--line) solid var(--divider) }
.kv-row {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  flex-wrap: wrap;
  gap: var(--space-xs) var(--space-md);
  padding-block: var(--space-sm);
  border-bottom: var(--line) solid var(--divider);
  font: var(--body-small);
}
.kv-row dt { color: var(--text-secondary); flex: 0 1 auto }
.kv-row dd { margin: 0; text-align: right; min-width: 0; overflow-wrap: anywhere; flex: 1 1 8rem }
.op-banner {
  display: flex;
  align-items: flex-start;
  gap: var(--space-xs);
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-control);
  background: var(--info-soft);
  color: var(--info);
}
.op-banner svg { margin-top: 2px }
.card-actions { gap: 4px }
.card-actions :deep(.pill) { padding-inline: 10px }
.pager { margin-top: var(--space-xs) }
.empty-cta { display: grid; justify-items: center }
.detail-sheet { min-width: 0 }
.sheet-status { margin-bottom: calc(-1 * var(--space-xs)) }
.alert-box { padding: var(--space-sm) var(--space-md); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
p[role="status"].callout { background: var(--warning-soft); color: var(--warning) }
.consequence { color: var(--danger) }
summary { min-height: var(--touch); cursor: pointer; font: var(--button); color: var(--link) }
.timeline { display: grid; gap: var(--space-md); min-width: 0 }
.timeline-list { min-width: 0 }
.op-card { padding: var(--space-md); border: var(--line) solid var(--border); border-radius: var(--radius-control); background: var(--surface-subtle) }
.event-line { overflow-wrap: anywhere }
@media (max-width: 640px) {
  .service-card .card-actions { justify-content: flex-start }
  .kv-row dd { flex-basis: 55%; text-align: right }
}
</style>
