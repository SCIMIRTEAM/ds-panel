<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Reauth from './Reauth.vue'
import SnapshotInfo from './SnapshotInfo.vue'
import { api, message, session } from './api'
import {
  anomalyReasons, deliveryStates, localDate, money, paymentBadge, paymentStates,
  refundBadge, refundStates, states,
  type Order, type PaymentAttempt, type PaymentRefund, type PublicPaymentChannel, type Wallet,
} from './commerce'

const props = defineProps<{ admin: boolean }>()
const path = props.admin ? 'admin/orders' : 'orders'
const has = (perm: string) => session.value?.account.permissions.includes(perm)
const canCancel = computed(() => !props.admin || has('orders.cancel'))
const list = ref<Order[]>()
const status = ref('')
const delivery = ref('')
const user = ref('')
const orderNo = ref('')
const providerTxn = ref('')
const sortKey = ref('created_at')
const direction = ref('desc')
const offset = ref(0)
const current = ref<Order>()
const open = ref(false)
const confirm = ref<'' | 'cancel' | 'balance' | 'refund' | 'checkout'>('')
const titles = { cancel: '确认取消订单', balance: '余额支付', refund: '整单冲正', checkout: '选择支付渠道' }
const reason = ref('')
const wallet = ref<Wallet>()
const channels = ref<PublicPaymentChannel[]>([])
const selectedChannel = ref('')
const orderPayments = ref<PaymentAttempt[]>([])
const orderRefunds = ref<PaymentRefund[]>([])
const canRefund = computed(() => props.admin && has('refund.review') && current.value?.payState === 'paid')
const badge = (o: Order) => o.payState === 'paid' ? 'normal' : o.payState === 'unpaid' ? 'unpaid' : o.payState === 'refund_pending' ? 'checking' : 'suspended'
const shortage = computed(() => {
  if (!wallet.value || !current.value) return ''
  const delta = BigInt(current.value.amountMinor) - BigInt(wallet.value.availableMinor)
  return delta > 0n ? money(delta.toString(), current.value.currency) : ''
})
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

function detail(item: Order) {
  current.value = item
  error.value = ''
  confirm.value = ''
  reason.value = ''
  wallet.value = undefined
  orderPayments.value = []
  orderRefunds.value = []
  open.value = true
  void loadOrderTimeline(item)
}
async function loadOrderTimeline(item: Order) {
  try {
    const reqs: Promise<unknown>[] = [
      api<{ payments: PaymentAttempt[]; refunds: PaymentRefund[] }>('orders/payments?id=' + item.id)
        .then(r => { orderPayments.value = r.payments; orderRefunds.value = r.refunds })
        .catch(() => {}),
    ]
    if (!props.admin && item.payState === 'unpaid') {
      reqs.push(api<{ channels: PublicPaymentChannel[] }>('payments/channels')
        .then(r => {
          channels.value = r.channels
          if (!selectedChannel.value && r.channels.length) selectedChannel.value = r.channels[0].id
        })
        .catch(() => {}))
    }
    await Promise.all(reqs)
  } catch { /* non-blocking timeline */ }
}
async function startCheckout() {
  const o = current.value
  if (!o || !selectedChannel.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const res = await api<{ payment: PaymentAttempt }>('orders/checkout', {
      orderId: o.id, version: o.version, channelId: selectedChannel.value,
    }, 'chk-' + o.id + '-' + o.version + '-' + crypto.randomUUID().slice(0, 8))
    if (res.payment.checkoutUrl) {
      location.assign(res.payment.checkoutUrl)
      return
    }
    open.value = false
    notice.value = '已创建支付尝试 ' + res.payment.attemptRef
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  const q = new URLSearchParams({ status: status.value, offset: String(start), sort: sortKey.value, direction: direction.value })
  if (delivery.value) q.set('delivery', delivery.value)
  if (user.value) q.set('user', user.value.trim())
  if (orderNo.value) q.set('orderNo', orderNo.value.trim())
  if (providerTxn.value) q.set('providerTxn', providerTxn.value.trim())
  try {
    list.value = (await api<{ orders: Order[] }>(path + '?' + q)).orders
    offset.value = start
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}
async function checkBalance() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    wallet.value = (await api<{ wallet: Wallet }>('me/wallet')).wallet
    confirm.value = 'balance'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
async function change(action: 'cancel' | 'pay' | 'balance' | 'refund') {
  const o = current.value
  if (!o || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const body = { id: o.id, version: o.version, ...(action === 'refund' ? { reason: reason.value } : {}) }
    await api(path + '/' + action, body, action + '-' + o.id + '-' + o.version)
    open.value = false
    notice.value = action === 'refund' ? '整单冲正已入账' : action === 'cancel' ? '订单已取消' : '余额支付成功'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load(offset.value)
}
onMounted(async () => {
  if (props.admin && location.hash) {
    const params = new URLSearchParams(location.hash.slice(1))
    if (params.get('status')) status.value = params.get('status') ?? ''
    if (params.get('delivery')) delivery.value = params.get('delivery') ?? ''
    history.replaceState(null, '', location.pathname)
  }
  await load()
  if (!props.admin && location.hash) {
    const order = list.value?.find(o => o.id === location.hash.slice(1))
    if (order) detail(order)
    history.replaceState(null, '', location.pathname)
  }
})
</script>

<template>
  <div class="stack orders-page">
    <header class="page-header">
      <div class="head-copy">
        <span class="eyebrow">{{ admin ? 'ORDER OPERATIONS' : 'ORDER HISTORY' }}</span>
        <h1>{{ admin ? '订单管理' : '我的订单' }}</h1>
        <p>{{ admin ? '检索订单状态、支付流水与交付进度，处理异常订单。' : '跟踪每笔订单的支付与交付状态，随时完成付款或售后申请。' }}</p>
      </div>
      <div class="action-row">
        <span v-if="list" class="chip count-chip">{{ list.length }} 笔订单</span>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新订单</PillButton>
      </div>
    </header>

    <form class="order-filters toolbar" :class="{ 'admin-order-filters': admin }" @submit.prevent="load()">
      <Field v-if="admin" v-model="orderNo" label="订单号" />
      <Field v-if="admin && has('orders.read')" v-model="user" label="用户编号" />
      <Field v-if="admin && has('orders.read')" v-model="providerTxn" label="支付交易号" />
      <label class="filter-select">订单状态
        <select v-model="status">
          <option value="">全部状态</option>
          <option v-for="(label, key) in states" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label v-if="admin" class="filter-select">交付状态
        <select v-model="delivery">
          <option value="">全部交付态</option>
          <option v-for="(label, key) in deliveryStates" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <template v-if="admin">
        <label class="filter-select compact">排序
          <select v-model="sortKey">
            <option value="created_at">按创建时间</option>
            <option value="amount_minor">按金额</option>
          </select>
        </label>
        <label class="filter-select compact">方向
          <select v-model="direction">
            <option value="desc">降序</option>
            <option value="asc">升序</option>
          </select>
        </label>
      </template>
      <PillButton type="submit" variant="secondary" icon="sliders" class="order-filter-submit" :disabled="busy">筛选订单</PillButton>
    </form>

    <p v-if="notice" role="status" class="notice">{{ notice }}</p>
    <Card v-if="failure || !list">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load()" />
    </Card>
    <Card v-else-if="!list.length">
      <LoadState state="empty" title="暂无匹配订单" :description="admin ? '请检查筛选条件。' : '可以调整筛选条件，或前往商城选择商品。'" />
    </Card>
    <template v-else>
      <div class="data-table-wrap admin-card-table">
        <table class="data-table orders-table" :class="{ 'admin-orders-table': admin }">
          <thead>
            <tr>
              <th scope="col">商品 / 订单号</th>
              <th v-if="admin" scope="col">用户</th>
              <th scope="col">状态</th>
              <th scope="col">金额</th>
              <th v-if="admin" scope="col">交付状态</th>
              <th scope="col">创建时间</th>
              <th scope="col">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="o in list" :key="o.id">
              <td data-label="商品订单">
                <div class="cell order-cell">
                  <strong>{{ o.name }}</strong>
                  <span class="mono secondary order-no">{{ o.orderNo }}</span>
                </div>
              </td>
              <td v-if="admin" data-label="用户编号">
                <div class="cell mono small user-id-text">{{ o.userId || '—' }}</div>
              </td>
              <td data-label="订单状态">
                <div class="cell"><StatusBadge :status="badge(o)" :label="states[o.payState]" /></div>
              </td>
              <td data-label="金额">
                <div class="cell amount">{{ money(o.amountMinor, o.currency) }}</div>
              </td>
              <td v-if="admin" data-label="交付状态">
                <div class="cell small secondary">{{ deliveryStates[o.deliveryState] ?? o.deliveryState }}</div>
              </td>
              <td data-label="创建时间">
                <div class="cell small secondary time-text">{{ localDate(o.createdAt) }}</div>
              </td>
              <td data-label="操作">
                <section class="cell row-action">
                  <span class="row-product-name">{{ o.name }}</span>
                  <PillButton variant="secondary" size="small" icon="right" @click="detail(o)">查看详情</PillButton>
                </section>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-if="offset || list?.length === 30" class="row spread pager">
        <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 30)">上一页</PillButton>
        <PillButton variant="secondary" :disabled="list?.length !== 30 || busy" @click="load(offset + 30)">下一页</PillButton>
      </div>
    </template>
  </div>

  <Sheet v-model="open" :title="confirm ? titles[confirm] : '订单详情'">
    <div v-if="current" class="trade stack order-detail">
      <div class="sheet-head row spread">
        <StatusBadge :status="badge(current)" :label="states[current.payState]" />
        <span class="mono small order-no">{{ current.orderNo }}</span>
      </div>
      <SnapshotInfo v-if="current.snapshot" :item="current.snapshot" />
      <div v-else class="fallback-summary row spread">
        <strong>{{ current.name }}</strong>
        <span class="kpi amount">{{ money(current.amountMinor, current.currency) }}</span>
      </div>
      <p v-if="current.payState === 'unpaid'" class="secondary small meta-line">支付截止 {{ localDate(current.expiresAt) }} · {{ session?.timezone }}</p>
      <p v-if="error" role="alert" class="error-box">{{ error }}</p>
      <p v-if="current.payState === 'paid' && current.kind !== 'topup'" class="delivery-note small">
        已付款 · {{ deliveryStates[current.deliveryState] ?? current.deliveryState }}
      </p>
      <template v-if="confirm === 'balance' && wallet">
        <div class="row spread"><span>可用余额</span><span class="amount">{{ money(wallet.availableMinor, wallet.currency) }}</span></div>
        <p v-if="wallet.frozen" role="alert" class="error-box">对账发现差异，资金操作已暂停。</p>
        <p v-else-if="shortage" role="alert" class="error-box">余额不足，还差 {{ shortage }}</p>
        <div class="action-row">
          <PillButton :disabled="wallet.frozen || !!shortage" :loading="busy" @click="change('balance')">确认余额支付</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="confirm = ''">返回详情</PillButton>
        </div>
      </template>
      <template v-else-if="confirm === 'refund'">
        <p>{{ current.kind === 'topup' ? '将从用户钱包扣回全部充值金额。可用余额不足时无法冲正。' : '全部实付金额将退回原用户钱包，订单将停止等待交付。' }}</p>
        <p class="mono small secondary">用户编号 {{ current.userId }}</p>
        <label class="stack">冲正原因
          <select v-model="reason">
            <option value="">请选择</option>
            <option value="undelivered">确认未交付</option><option value="duplicate">重复交易</option>
            <option value="customer_request">用户申请</option><option value="reconciliation">对账核实</option>
          </select>
        </label>
        <Reauth />
        <div class="action-row">
          <PillButton variant="danger" :loading="busy" :disabled="!reason || !session?.account.recent" @click="change('refund')">确认整单冲正</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="confirm = ''">返回详情</PillButton>
        </div>
      </template>
      <template v-else-if="confirm === 'checkout'">
        <p class="secondary small">选择已启用的外部支付渠道。浏览器页面仅展示进度，实际入账以服务端验签回调或主动查询为准。</p>
        <label class="stack">支付渠道
          <select v-model="selectedChannel">
            <option v-for="ch in channels" :key="ch.id" :value="ch.id">{{ ch.name }}</option>
          </select>
        </label>
        <div class="action-row">
          <PillButton :loading="busy" :disabled="!selectedChannel" @click="startCheckout">前往收银台</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="confirm = ''">返回详情</PillButton>
        </div>
      </template>
      <template v-else-if="confirm === 'cancel'">
        <p>取消后此订单无法恢复，重新购买时需要获取新报价。</p>
        <div class="action-row">
          <PillButton variant="danger" :loading="busy" @click="change('cancel')">确认取消</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="confirm = ''">保留订单</PillButton>
        </div>
      </template>
      <template v-else-if="current.payState === 'unpaid'">
        <div class="action-row">
          <PillButton v-if="!admin && current.kind !== 'topup'" :loading="busy" @click="checkBalance">余额支付</PillButton>
          <PillButton v-if="!admin && channels.length" variant="secondary" :loading="busy" @click="confirm = 'checkout'; error = ''">外部渠道支付</PillButton>
          <PillButton v-else-if="!admin" variant="secondary" :loading="busy" @click="change('pay')">发起付款</PillButton>
          <PillButton v-if="canCancel" variant="outline" :disabled="busy" @click="confirm = 'cancel'; error = ''">取消未付订单</PillButton>
        </div>
      </template>
      <div v-else-if="canRefund" class="action-row">
        <PillButton variant="outline" @click="confirm = 'refund'; error = ''">整单冲正</PillButton>
      </div>
      <a v-if="!admin && !confirm" class="support-link" :href="'/tickets#order=' + current.id">就本订单提交工单</a>

      <div v-if="!confirm && (orderPayments.length || orderRefunds.length)" class="stack detail timeline">
        <h3>支付与退款时间线</h3>
        <article v-for="p in orderPayments" :key="p.id" class="stack attempt-card">
          <div class="row spread">
            <span class="small">{{ p.channelName }} · 第 {{ p.attemptNo }} 次</span>
            <StatusBadge :status="paymentBadge(p.state)" :label="paymentStates[p.state] ?? p.state" />
          </div>
          <span class="mono small">尝试号 {{ p.attemptRef }} · {{ money(p.amountMinor, p.currency) }}</span>
          <span v-if="p.providerTxn" class="mono small secondary">交易号 {{ p.providerTxn }}</span>
          <span v-if="p.anomalyReason" class="small secondary">异常标记：{{ anomalyReasons[p.anomalyReason] ?? p.anomalyReason }}</span>
          <a v-if="!admin && p.state === 'pending' && p.checkoutUrl" :href="p.checkoutUrl">继续前往收银台</a>
        </article>
        <article v-for="rf in orderRefunds" :key="rf.id" class="stack attempt-card">
          <div class="row spread">
            <span class="mono small">退款 {{ rf.refundNo }}</span>
            <StatusBadge :status="refundBadge(rf.state)" :label="refundStates[rf.state] ?? rf.state" />
          </div>
          <span class="small secondary">{{ money(rf.amountMinor, rf.currency) }} · {{ localDate(rf.createdAt) }}</span>
        </article>
      </div>
    </div>
  </Sheet>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.head-copy { display: grid; gap: var(--space-xs); min-width: 0 }
.count-chip { background: var(--surface); color: var(--text-secondary); border: var(--line) solid var(--border) }
.order-filters {
  display: flex;
  flex-wrap: wrap;
  align-items: end;
  gap: var(--space-sm);
  padding: var(--space-md) var(--space-lg);
  background: var(--surface);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-card);
}
.order-filters > :deep(.field), .order-filters > .field { flex: 1 1 180px; min-width: 0 }
.filter-select { display: grid; gap: 6px; flex: 1 1 160px; min-width: 0; max-width: 100%; font: var(--label) }
.filter-select.compact { flex: 1 1 120px }
.filter-select select {
  min-width: 0; max-width: 100%; width: 100%;
  color: inherit; font: var(--body); border: var(--line) solid var(--field-edge); min-height: 46px;
  background: var(--well); border-radius: var(--radius-control); padding: var(--space-md);
}
.notice {
  padding: var(--space-md) var(--space-lg);
  background: var(--brand-soft);
  color: var(--link);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  font: var(--body-strong);
}
.row-product-name { display: none }
.orders-table { table-layout: auto }
.orders-table :is(th, td) { overflow-wrap: anywhere }
.cell { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); justify-items: start; gap: 3px }
.order-cell strong { color: var(--heading); font: var(--body-strong) }
.order-no { font-size: .78rem }
.time-text { white-space: normal }
.amount-cell, .cell.amount { justify-items: end; text-align: right; max-width: 100%; white-space: nowrap }
.orders-table .cell.amount { white-space: nowrap; overflow-wrap: normal }
.orders-table .row-action { min-width: 0; max-width: 100% }
.orders-table .row-action :deep(.pill) { flex: 0 0 auto; white-space: nowrap }
.row-action { display: flex; justify-content: flex-end; position: relative; grid-template-columns: none }
.pager { margin-top: var(--space-xs) }
.order-detail { min-width: 0 }
.sheet-head { align-items: center }
.order-detail .mono { overflow-wrap: anywhere }
.meta-line { margin-top: calc(-1 * var(--space-xs)) }
.fallback-summary {
  padding: var(--space-lg);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
}
.delivery-note { color: var(--info); padding: var(--space-sm) var(--space-md); background: var(--info-soft); border-radius: var(--radius-control) }
.error-box { padding: var(--space-md); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
.support-link { width: fit-content }
.timeline { display: grid; gap: var(--space-md); min-width: 0 }
.attempt-card {
  padding: var(--space-md);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  gap: var(--space-xs);
  min-width: 0;
}
@media (max-width: 640px) {
  .orders-table .cell { justify-self: stretch }
  .orders-table .cell.amount, .orders-table .row-action { justify-self: end; justify-items: end }
  .row-action { display: flex }
  .order-cell { text-align: right; justify-items: end }
  .order-no { font-size: .72rem }
}
@media (min-width: 641px) {
  .orders-table th:nth-last-child(1) { text-align: right }
}
.order-filter-submit { width: 100%; align-self: end }
.order-filters.admin-order-filters {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: end;
  gap: 12px 16px;
  padding: var(--space-md) var(--space-lg);
}
.admin-order-filters .filter-select { font: var(--label); white-space: nowrap }
.admin-order-filters .filter-select select { white-space: normal }
.admin-orders-table { table-layout: fixed }
.admin-orders-table th { white-space: nowrap }
.admin-orders-table :is(th, td) { padding-inline: 10px }
.admin-orders-table th:nth-child(1) { width: 25% }
.admin-orders-table th:nth-child(2) { width: 17% }
.admin-orders-table th:nth-child(3) { width: 12% }
.admin-orders-table th:nth-child(4) { width: 13% }
.admin-orders-table th:nth-child(5) { width: 10% }
.admin-orders-table th:nth-child(6) { width: 10% }
.admin-orders-table th:nth-child(7) { width: 128px }
.admin-orders-table .cell.amount { justify-items: start; text-align: left; white-space: nowrap }
.admin-orders-table .user-id-text { font-size: .78rem }
.admin-orders-table .time-text { white-space: normal }
@container (max-width: 1060px) {
  .admin-orders-table { table-layout: auto }
}
@media (max-width: 560px) {
  .order-filters.admin-order-filters { gap: 10px 12px; padding: 14px }
}
@container (min-width: 900px) {
  .order-filters.admin-order-filters { grid-template-columns: repeat(4, minmax(0, 1fr)) }
}
</style>
