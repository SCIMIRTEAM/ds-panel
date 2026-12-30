<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api, message, session } from '../portal/api'
import {
  anomalyReasons, eventResults, localDate, money, paymentBadge, paymentStates,
  refundBadge, refundReasons, refundStates, states,
  type PaymentAttempt, type PaymentChannel, type PaymentEvent, type PaymentRefund,
} from '../portal/commerce'
import Reauth from '../portal/Reauth.vue'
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

const tab = ref<'payments' | 'channels' | 'events' | 'refunds'>('payments')
const tabs = [
  { value: 'payments', label: '支付记录' },
  { value: 'channels', label: '支付渠道' },
  { value: 'events', label: '回调事件' },
  { value: 'refunds', label: '退款核实' },
]

const refundModes: Record<string, string> = { immediate: '立即成功', pending: '等待确认', failed: '拒绝退款' }
const noticeStatuses: Record<string, string> = {
  paid: '已付款', succeeded: '成功', failed: '失败', pending: '处理中', expired: '已过期', unknown: '待核实',
}
const refundErrors: Record<string, string> = {
  insufficient_balance_manual_review: '余额不足，需人工核实。',
  manual_cancelled: '已人工取消退款。',
  demo_refund_rejected: '演示渠道已拒绝退款。',
}
const channels = ref<PaymentChannel[]>([])
const payments = ref<PaymentAttempt[]>([])
const events = ref<PaymentEvent[]>([])
const refunds = ref<PaymentRefund[]>([])
const canManageChannels = ref(false)
const demoAllowed = computed(() => !!session.value?.demoPaymentAllowed)

const tabHelp = computed(() => ({
  payments: '显示符合筛选条件的支付尝试，未核实的款项无法手动标为已付。',
  channels: demoAllowed.value
    ? '演示环境可添加演示收银台，余额支付始终由站点账本处理。'
    : '仅站点所有者可配置渠道，回调签名密钥加密保存。',
  events: '通过验签的回调与主动查询结果按事件号去重。',
  refunds: '包括整单退款、异常款原路退款和待人工核实的充值退款。',
})[tab.value])

const anomalyCount = computed(() => payments.value.filter(p => p.anomalyReason || p.state === 'suspense' || p.state === 'mismatch').length)
const pendingRefundCount = computed(() => refunds.value.filter(r => r.state === 'pending' || r.state === 'manual').length)
const enabledChannelCount = computed(() => channels.value.filter(ch => ch.status === 'enabled').length)

const anomaliesOnly = ref(false)
const payStateFilter = ref('')
const orderNoFilter = ref('')
const refundStateFilter = ref('')

const busy = ref(false)
const loaded = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

// Channel create/edit sheet
const channelOpen = ref(false)
const editChannel = ref<PaymentChannel | null>(null)
const chPlugin = ref('demo-checkout')
const chAccountRef = ref('')
const chName = ref('')
const chStatus = ref<'enabled' | 'disabled'>('enabled')
const chSecret = ref('')
const chGenerateSecret = ref(true)
const chRefundMode = ref<'immediate' | 'pending' | 'failed'>('immediate')

// Refund initiation sheet
const refundOpen = ref(false)
const refundTarget = ref<PaymentAttempt | null>(null)
const refundReason = ref('')
const refundNote = ref('')

// Manual refund resolution sheet
const resolveOpen = ref(false)
const resolveTarget = ref<PaymentRefund | null>(null)
const resolveAction = ref<'retry' | 'cancel'>('retry')
const resolveNote = ref('')

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  const q = new URLSearchParams()
  if (anomaliesOnly.value) q.set('anomalies', 'true')
  if (payStateFilter.value) q.set('state', payStateFilter.value)
  if (orderNoFilter.value.trim()) q.set('orderNo', orderNoFilter.value.trim())
  if (refundStateFilter.value) q.set('refundState', refundStateFilter.value)
  try {
    const res = await api<{
      channels: PaymentChannel[]; payments: PaymentAttempt[]; events: PaymentEvent[]; refunds: PaymentRefund[]; canManageChannels: boolean
    }>('admin/payments' + (q.toString() ? '?' + q.toString() : ''))
    channels.value = res.channels
    payments.value = res.payments
    events.value = res.events
    refunds.value = res.refunds
    canManageChannels.value = res.canManageChannels
    loaded.value = true
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

function openCreateChannel() {
  editChannel.value = null
  chPlugin.value = demoAllowed.value ? 'demo-checkout' : ''
  chAccountRef.value = demoAllowed.value ? 'demo-merchant-1' : ''
  chName.value = demoAllowed.value ? '演示收银台' : ''
  chStatus.value = 'enabled'
  chSecret.value = ''
  chGenerateSecret.value = true
  chRefundMode.value = 'immediate'
  error.value = ''
  channelOpen.value = true
}

function openEditChannel(ch: PaymentChannel) {
  editChannel.value = ch
  chPlugin.value = ch.pluginId
  chAccountRef.value = ch.accountRef
  chName.value = ch.name
  chStatus.value = ch.status
  chSecret.value = ''
  chGenerateSecret.value = false
  const mode = ch.config?.refundMode
  chRefundMode.value = mode === 'pending' || mode === 'failed' ? mode : 'immediate'
  error.value = ''
  channelOpen.value = true
}

async function saveChannel() {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const body: Record<string, unknown> = {
      name: chName.value.trim(),
      status: chStatus.value,
      config: { refundMode: chRefundMode.value },
      generateSecret: chGenerateSecret.value,
    }
    if (chSecret.value.trim()) body.signingSecret = chSecret.value.trim()
    if (editChannel.value) {
      body.id = editChannel.value.id
      body.version = editChannel.value.version
    } else {
      body.pluginId = chPlugin.value.trim()
      body.accountRef = chAccountRef.value.trim()
    }
    await api('admin/payments/channels', body)
    channelOpen.value = false
    chSecret.value = ''
    notice.value = editChannel.value ? '渠道已更新。' : '支付渠道已添加，签名密钥已加密保存。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

async function queryPayment(p: PaymentAttempt) {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const res = await api<{ query: { result: string; observation: { Status?: string; status?: string } } }>('admin/payments/query', { paymentId: p.id })
    const lbl = eventResults[res.query.result] ?? paymentStates[res.query.result] ?? noticeStatuses[res.query.result] ?? '待核实'
    notice.value = '尝试号 ' + p.attemptRef + ' · ' + lbl
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  await load()
}

function openRefund(p: PaymentAttempt) {
  refundTarget.value = p
  refundReason.value = p.anomalyReason === 'amount_mismatch' || p.anomalyReason === 'currency_mismatch'
    ? 'amount_mismatch'
    : p.anomalyReason === 'late_cancelled' || p.anomalyReason === 'late_expired'
      ? 'late_payment'
      : p.anomalyReason === 'duplicate_payment'
        ? 'duplicate'
        : 'undelivered'
  refundNote.value = ''
  error.value = ''
  refundOpen.value = true
}

async function submitRefund() {
  if (busy.value || !refundTarget.value || !refundReason.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const res = await api<{ refund: PaymentRefund }>('admin/payments/refund', {
      paymentId: refundTarget.value.id,
      reason: refundReason.value,
      note: refundNote.value.trim(),
    }, 'pay-rf-' + refundTarget.value.id + '-' + crypto.randomUUID().slice(0, 8))
    refundOpen.value = false
    notice.value = '退款单 ' + res.refund.refundNo + ' · ' + (refundStates[res.refund.state] ?? '待核实')
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

async function queryRefund(r: PaymentRefund) {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const res = await api<{ refund: PaymentRefund }>('admin/payments/refunds/query', { refundId: r.id })
    notice.value = '退款 ' + r.refundNo + ' · ' + (refundStates[res.refund.state] ?? '待核实')
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  await load()
}

async function simulateRefund(r: PaymentRefund, scenario: string) {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const res = await api<{ outcome?: { result?: string } }>('payments/demo/simulate', { refundNo: r.refundNo, scenario })
    const lbl = eventResults[res.outcome?.result ?? ''] ?? '已处理'
    notice.value = '演示退款 ' + r.refundNo + ' · ' + lbl
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  await load()
}

function openResolve(r: PaymentRefund, action: 'retry' | 'cancel') {
  resolveTarget.value = r
  resolveAction.value = action
  resolveNote.value = ''
  error.value = ''
  resolveOpen.value = true
}

async function submitResolve() {
  if (busy.value || !resolveTarget.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const res = await api<{ refund: PaymentRefund }>('admin/payments/refunds/resolve', {
      refundId: resolveTarget.value.id,
      action: resolveAction.value,
      note: resolveNote.value.trim(),
    })
    resolveOpen.value = false
    notice.value = '人工退款单 ' + res.refund.refundNo + ' · ' + (refundStates[res.refund.state] ?? '待核实')
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

onMounted(load)
</script>

<template>
  <div class="page stack">
    <PageHeader title="支付与退款查账">
      <template #actions>
        <HintIcon label="查账说明" :text="tabHelp" />
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
        <PillButton v-if="canManageChannels" icon="plus" @click="openCreateChannel">新增支付渠道</PillButton>
      </template>
    </PageHeader>

    <div v-if="loaded" class="kpi-grid">
      <Card class="kpi-card" :entrance="0">
        <template #title><Icon name="payment" module />支付尝试</template>
        <p class="metric-value">{{ payments.length }}</p>
      </Card>
      <Card class="kpi-card" :entrance="1">
        <template #title><Icon name="alert" module />异常支付</template>
        <template #action><HintIcon label="异常支付说明" text="包括金额或币种不符、重复付款和晚到款。" /></template>
        <p class="metric-value">{{ anomalyCount }}</p>
      </Card>
      <Card class="kpi-card" :entrance="2">
        <template #title><Icon name="wallet" module />待处理退款</template>
        <p class="metric-value">{{ pendingRefundCount }} <span class="form-help">共 {{ refunds.length }} 笔</span></p>
      </Card>
      <Card class="kpi-card" :entrance="3">
        <template #title><Icon name="plug" module />已启用渠道</template>
        <p class="metric-value">{{ enabledChannelCount }} <span class="form-help">共 {{ channels.length }} 个</span></p>
      </Card>
    </div>

    <Segments v-if="loaded" v-model="tab" label="支付查账视图" :options="tabs" />
    <p v-if="notice" role="status" class="form-help">{{ notice }}</p>
    <p v-if="error && !channelOpen && !refundOpen && !resolveOpen" role="alert" class="alert-banner">{{ error }}</p>

    <Card v-if="failure || !loaded">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>

    <template v-else-if="tab === 'payments'">
      <form class="filter-bar" @submit.prevent="load">
        <Field v-model="orderNoFilter" label="订单号" icon="search" />
        <label>支付状态
          <select v-model="payStateFilter">
            <option value="">全部状态</option>
            <option v-for="(lbl, k) in paymentStates" :key="k" :value="k">{{ lbl }}</option>
          </select>
        </label>
        <label class="row check-line"><input v-model="anomaliesOnly" type="checkbox" /><span>仅看异常款</span></label>
        <PillButton type="submit" icon="sliders" :disabled="busy">筛选</PillButton>
      </form>

      <Card v-if="!payments.length">
        <LoadState state="empty" title="暂无支付记录" />
      </Card>
      <div v-else class="data-table-wrap admin-card-table">
        <table class="data-table">
          <thead>
            <tr><th>渠道与订单</th><th>金额与状态</th><th>交易标识</th><th>异常与退款</th><th>操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="p in payments" :key="p.id">
              <td data-label="渠道与订单">
                <div class="cell-stack">
                  <strong>{{ p.channelName }}</strong>
                  <span class="mono small">{{ p.orderNo }}</span>
                  <span class="small secondary">订单{{ states[p.orderPayState as keyof typeof states] ?? '待核实' }} · 第 {{ p.attemptNo }} 次支付</span>
                </div>
              </td>
              <td data-label="金额与状态">
                <div class="cell-stack">
                  <strong class="amount">{{ money(p.amountMinor, p.currency) }}</strong>
                  <StatusBadge :status="paymentBadge(p.state)" :label="paymentStates[p.state] ?? '待核实'" />
                  <span class="small secondary">{{ localDate(p.createdAt) }}</span>
                </div>
              </td>
              <td data-label="交易标识">
                <div class="cell-stack mono small">
                  <span>尝试号 {{ p.attemptRef }}</span>
                  <span v-if="p.providerTxn">交易号 {{ p.providerTxn }}</span>
                </div>
              </td>
              <td data-label="异常与退款">
                <div class="cell-stack">
                  <p v-if="p.anomalyReason" role="alert" class="anomaly-note">
                    {{ anomalyReasons[p.anomalyReason] ?? '其他异常' }}
                    <template v-if="p.expectedAmountMinor">（应付 {{ money(p.expectedAmountMinor, p.expectedCurrency || p.currency) }}）</template>
                  </p>
                  <p v-if="p.refundNo" class="small secondary refund-ref">退款 {{ p.refundNo }}（{{ refundStates[p.refundState ?? ''] ?? '待核实' }}）</p>
                  <span v-if="!p.anomalyReason && !p.refundNo" class="small secondary">—</span>
                </div>
              </td>
              <td data-label="操作">
                <div class="cell-actions action-row">
                  <PillButton v-if="p.channelId !== 'balance' && p.channelId !== 'demo'" variant="secondary" size="small" :disabled="busy" @click="queryPayment(p)">主动查询</PillButton>
                  <PillButton v-if="p.refundable" variant="secondary" size="small" icon="wallet" :disabled="busy" @click="openRefund(p)">原路退款</PillButton>
                  <span v-if="(p.channelId === 'balance' || p.channelId === 'demo') && !p.refundable" class="small secondary">—</span>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <template v-else-if="tab === 'channels'">
      <p v-if="!demoAllowed" role="alert" class="alert-banner">正式环境禁止添加或启用演示支付渠道。</p>

      <Card v-if="!channels.length">
        <LoadState state="empty" title="暂无支付渠道" />
      </Card>
      <div v-else class="data-table-wrap admin-card-table">
        <table class="data-table">
          <thead>
            <tr><th>渠道名称</th><th>状态</th><th>插件与商户</th><th>签名密钥与回调</th><th>操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="ch in channels" :key="ch.id">
              <td data-label="渠道名称">
                <strong>{{ ch.name }}</strong>
              </td>
              <td data-label="状态">
                <StatusBadge :status="ch.status === 'enabled' ? 'normal' : 'suspended'" :label="ch.status === 'enabled' ? '已启用' : '已停用'" />
              </td>
              <td data-label="插件与商户">
                <div class="cell-stack">
                  <p class="mono small">插件 {{ ch.pluginId }} · 商户 {{ ch.accountRef }}</p>
                  <p v-if="ch.config?.refundMode" class="small secondary">演示退款 · {{ refundModes[ch.config.refundMode] ?? '未知模式' }}</p>
                </div>
              </td>
              <td data-label="签名密钥与回调">
                <div class="cell-stack">
                  <p class="small secondary">签名密钥{{ ch.secretConfigured ? '已加密保存' + (ch.secretRotatedAt ? '（轮换于 ' + localDate(ch.secretRotatedAt) + '）' : '') : '未配置' }}</p>
                  <p class="mono small secondary callback-url">回调地址 /api/v1/payments/callback/{{ ch.id }}</p>
                </div>
              </td>
              <td data-label="操作">
                <div class="cell-actions action-row">
                  <PillButton v-if="canManageChannels" variant="secondary" size="small" icon="key" @click="openEditChannel(ch)">编辑渠道</PillButton>
                  <span v-else class="small secondary">—</span>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <template v-else-if="tab === 'events'">
      <Card v-if="!events.length">
        <LoadState state="empty" title="暂无回调或查询记录" />
      </Card>
      <div v-else class="data-table-wrap admin-card-table">
        <table class="data-table">
          <thead>
            <tr><th>渠道</th><th>处理结果</th><th>事件与交易号</th><th>金额</th><th>通知与时间</th></tr>
          </thead>
          <tbody>
            <tr v-for="ev in events" :key="ev.id">
              <td data-label="渠道">
                <strong>{{ ev.channelName }}</strong>
              </td>
              <td data-label="处理结果">
                <StatusBadge :status="ev.result === 'settled' || ev.result === 'refund_succeeded' ? 'normal' : ev.result.startsWith('rejected') || ev.result === 'mismatch' ? 'terminated' : 'checking'" :label="eventResults[ev.result] ?? '待核实'" />
              </td>
              <td data-label="事件与交易号">
                <div class="cell-stack mono small">
                  <span>事件 {{ ev.eventKey }}（{{ ev.eventKind === 'refund' ? '退款' : '支付' }}）</span>
                  <span v-if="ev.providerTxn">交易号 {{ ev.providerTxn }}</span>
                </div>
              </td>
              <td data-label="金额">
                <strong v-if="ev.amountMinor && ev.currency" class="amount">{{ money(ev.amountMinor, ev.currency) }}</strong>
                <span v-else class="secondary small">—</span>
              </td>
              <td data-label="通知与时间">
                <span class="small secondary">{{ noticeStatuses[ev.noticeStatus] ?? '待核实' }} · {{ localDate(ev.receivedAt) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <template v-else>
      <form class="filter-bar" @submit.prevent="load">
        <label>退款状态
          <select v-model="refundStateFilter">
            <option value="">全部状态</option>
            <option v-for="(lbl, k) in refundStates" :key="k" :value="k">{{ lbl }}</option>
          </select>
        </label>
        <PillButton type="submit" icon="sliders" :disabled="busy">筛选</PillButton>
      </form>

      <Card v-if="!refunds.length">
        <LoadState state="empty" title="暂无退款记录" />
      </Card>
      <div v-else class="data-table-wrap admin-card-table">
        <table class="data-table">
          <thead>
            <tr><th>退款单与订单</th><th>状态</th><th>金额</th><th>参考与说明</th><th>退款操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="r in refunds" :key="r.id">
              <td data-label="退款单与订单">
                <div class="cell-stack">
                  <strong class="mono">{{ r.refundNo }}</strong>
                  <span class="mono small">{{ r.orderNo }}</span>
                  <span class="small secondary">{{ r.channelName }} · {{ refundReasons[r.reason] ?? '其他原因' }}</span>
                </div>
              </td>
              <td data-label="状态">
                <StatusBadge :status="refundBadge(r.state)" :label="refundStates[r.state] ?? '待核实'" />
              </td>
              <td data-label="金额">
                <div class="cell-stack">
                  <strong class="amount">{{ money(r.amountMinor, r.currency) }}</strong>
                  <span v-if="r.heldMinor !== '0'" class="small secondary">已锁定 {{ money(r.heldMinor, r.currency) }}</span>
                </div>
              </td>
              <td data-label="参考与说明">
                <div class="cell-stack mono small">
                  <span v-if="r.providerTxn">原交易号 {{ r.providerTxn }}</span>
                  <span v-if="r.remoteRef">渠道退款号 {{ r.remoteRef }}</span>
                  <span class="secondary">{{ localDate(r.createdAt) }}</span>
                  <p v-if="r.lastError" role="alert" class="small last-error">{{ refundErrors[r.lastError] ?? '退款异常，请核对渠道记录。' }}</p>
                </div>
              </td>
              <td data-label="退款操作">
                <div class="cell-actions action-row">
                  <PillButton v-if="r.state === 'pending' && r.channelId !== 'balance' && r.channelId !== 'demo'" variant="secondary" size="small" :disabled="busy" @click="queryRefund(r)">查询退款</PillButton>
                  <PillButton v-if="r.state === 'manual'" variant="secondary" size="small" :disabled="busy" @click="openResolve(r, 'retry')">重试退款</PillButton>
                  <PillButton v-if="r.state === 'manual'" variant="outline" size="small" :disabled="busy" @click="openResolve(r, 'cancel')">取消退款</PillButton>
                  <template v-if="demoAllowed && r.channelId !== 'balance' && r.channelId !== 'demo'">
                    <PillButton v-if="r.state === 'pending'" variant="ghost" size="small" :disabled="busy" @click="simulateRefund(r, 'refund_succeeded')">模拟退款成功</PillButton>
                    <PillButton v-if="r.state === 'pending'" variant="ghost" size="small" :disabled="busy" @click="simulateRefund(r, 'refund_failed')">模拟退款失败</PillButton>
                    <PillButton v-if="r.state === 'succeeded'" variant="ghost" size="small" :disabled="busy" @click="simulateRefund(r, 'refund_stale_pending')">演练乱序旧状态</PillButton>
                  </template>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <Sheet v-model="channelOpen" :title="editChannel ? '编辑渠道与密钥' : '新增支付渠道'">
      <div class="trade stack">
        <form id="payment-channel" class="form-grid" @submit.prevent="saveChannel">
          <template v-if="!editChannel">
            <Field v-model="chPlugin" label="插件 ID" required :disabled="busy" />
            <Field v-model="chAccountRef" label="商户账号" required :disabled="busy" />
          </template>
          <p v-else class="full mono small">{{ editChannel.pluginId }} · {{ editChannel.accountRef }}</p>
          <Field v-model="chName" label="渠道名称" required :disabled="busy" />
          <label>状态
            <select v-model="chStatus">
              <option value="enabled">启用</option>
              <option value="disabled">停用</option>
            </select>
          </label>
          <label v-if="chPlugin === 'demo-checkout'" class="full">演示退款模式
            <select v-model="chRefundMode">
              <option v-for="(label, mode) in refundModes" :key="mode" :value="mode">{{ label }}</option>
            </select>
          </label>
          <div class="row full">
            <label class="row check-line"><input v-model="chGenerateSecret" type="checkbox" />自动生成签名密钥</label>
            <HintIcon label="签名密钥说明" text="服务器生成 32 字节随机密钥，明文不会回传。" />
          </div>
          <div v-if="!chGenerateSecret" class="full">
            <Field v-model="chSecret" label="回调签名密钥（HMAC）" type="password" autocomplete="new-password"
              :placeholder="editChannel ? '留空沿用原密钥' : undefined" :disabled="busy" />
          </div>
        </form>
        <Reauth />
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="channelOpen = false">取消</PillButton>
          <PillButton form="payment-channel" type="submit" :loading="busy" :disabled="!session?.account.recent">保存渠道</PillButton>
        </div>
      </div>
    </Sheet>

    <Sheet v-model="refundOpen" title="发起原路退款">
      <div v-if="refundTarget" class="trade stack">
        <p class="mono small">订单 {{ refundTarget.orderNo }}<template v-if="refundTarget.providerTxn"> · 交易号 {{ refundTarget.providerTxn }}</template></p>
        <div class="row spread"><span>退款金额</span><strong class="amount">{{ money(refundTarget.amountMinor, refundTarget.currency) }}</strong></div>
        <p class="warning">退款将锁定可退额度，充值余额不足时转人工核实。</p>
        <form id="payment-refund" class="form-grid" @submit.prevent="submitRefund">
          <label>退款原因
            <select v-model="refundReason">
              <option value="">请选择</option>
              <option v-for="(lbl, k) in refundReasons" :key="k" :value="k">{{ lbl }}</option>
            </select>
          </label>
          <Field v-model="refundNote" label="核实备注（可选）" :disabled="busy" />
        </form>
        <Reauth />
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="refundOpen = false">取消</PillButton>
          <PillButton form="payment-refund" type="submit" variant="danger" :loading="busy" :disabled="!refundReason || !session?.account.recent">确认发起退款</PillButton>
        </div>
      </div>
    </Sheet>

    <Sheet v-model="resolveOpen" :title="resolveAction === 'retry' ? '重试人工退款' : '取消人工退款'">
      <div v-if="resolveTarget" class="trade stack">
        <p class="mono small">退款单 {{ resolveTarget.refundNo }} · {{ money(resolveTarget.amountMinor, resolveTarget.currency) }}</p>
        <p class="warning">{{ resolveAction === 'retry' ? '将重新核对并锁定余额，向原渠道发起退款。' : '退款将标为失败，原订单恢复为已付款。' }}</p>
        <form id="payment-resolve" @submit.prevent="submitResolve">
          <Field v-model="resolveNote" label="处置说明" :disabled="busy" />
        </form>
        <Reauth />
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="resolveOpen = false">取消</PillButton>
          <PillButton form="payment-resolve" type="submit" :variant="resolveAction === 'cancel' ? 'danger' : 'primary'"
            :loading="busy" :disabled="!session?.account.recent">确认处置</PillButton>
        </div>
      </div>
    </Sheet>
  </div>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.kpi-card .metric-value { color: var(--heading) }
.alert-banner, .warning { padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control) }
.alert-banner { background: var(--danger-soft); color: var(--danger) }
.warning { background: var(--warning-soft); color: var(--warning) }
.check-line { min-height: var(--control-height); font: var(--label); cursor: pointer }
.check-line input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
.cell-stack { display: flex; flex-direction: column; align-items: flex-start; gap: var(--space-xs); min-width: 0; text-align: left }
.data-table th { white-space: nowrap }
.anomaly-note {
  padding: var(--space-sm) var(--space-md); background: var(--danger-soft); color: var(--danger);
  border-radius: var(--radius-control); font: var(--body-small);
}
.refund-ref, .last-error { font: var(--body-small) }
.callback-url { max-width: 34em }
</style>
