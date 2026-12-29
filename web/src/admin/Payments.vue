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
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'

const tab = ref<'payments' | 'channels' | 'events' | 'refunds'>('payments')
const tabs = [
  { value: 'payments', label: '支付与异常款' },
  { value: 'channels', label: '支付渠道' },
  { value: 'events', label: '回调事件' },
  { value: 'refunds', label: '退款核实' },
]

const channels = ref<PaymentChannel[]>([])
const payments = ref<PaymentAttempt[]>([])
const events = ref<PaymentEvent[]>([])
const refunds = ref<PaymentRefund[]>([])
const canManageChannels = ref(false)
const demoAllowed = computed(() => !!session.value?.demoPaymentAllowed)

const anomalyCount = computed(() => payments.value.filter(p => p.anomalyReason || p.state === 'suspense' || p.state === 'mismatch').length)
const pendingRefundCount = computed(() => refunds.value.filter(r => r.state === 'pending' || r.state === 'manual').length)
const enabledChannelCount = computed(() => channels.value.filter(ch => ch.status === 'enabled').length)

const anomaliesOnly = ref(false)
const payStateFilter = ref('')
const orderNoFilter = ref('')
const refundStateFilter = ref('')

const busy = ref(false)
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
    notice.value = editChannel.value ? '支付渠道配置已更新。' : '支付渠道已登记并加密保存签名密钥。'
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
    const lbl = eventResults[res.query.result] ?? paymentStates[res.query.result] ?? res.query.result
    notice.value = '主动查询完成（尝试号 ' + p.attemptRef + '）：' + lbl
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
    notice.value = '退款单 ' + res.refund.refundNo + ' 当前状态：' + (refundStates[res.refund.state] ?? res.refund.state)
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
    notice.value = '退款 ' + r.refundNo + ' 查询结果：' + (refundStates[res.refund.state] ?? res.refund.state)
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
    const lbl = eventResults[res.outcome?.result ?? ''] ?? res.outcome?.result ?? '已处理'
    notice.value = '演示退款回调（' + r.refundNo + '）：' + lbl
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
    notice.value = '人工退款单 ' + res.refund.refundNo + ' 已更新为：' + (refundStates[res.refund.state] ?? res.refund.state)
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

onMounted(load)
</script>

<template>
  <header class="page-header">
    <div>
      <h1>支付与退款查账</h1>
      <p>外部来款核验、异常款原路退款、回调去重与渠道密钥管理</p>
    </div>
    <div class="action-row">
      <PillButton v-if="canManageChannels" icon="layers" @click="openCreateChannel">新增支付渠道</PillButton>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
    </div>
  </header>

  <div class="kpi-grid">
    <Card class="kpi-card" :entrance="0">
      <template #title><Icon name="payment" module />支付尝试记录</template>
      <p class="metric-value">{{ payments.length }}</p>
      <p class="kpi-caption">当前筛选返回的收款尝试</p>
    </Card>
    <Card class="kpi-card" :entrance="1">
      <template #title><Icon name="alert" module />异常支付笔数</template>
      <p class="metric-value">{{ anomalyCount }}</p>
      <p class="kpi-caption">含金额/币种不符与晚到款</p>
    </Card>
    <Card class="kpi-card" :entrance="2">
      <template #title><Icon name="wallet" module />在途与人工退款</template>
      <p class="metric-value">{{ pendingRefundCount }}</p>
      <p class="kpi-caption">退款单共 {{ refunds.length }} 张</p>
    </Card>
    <Card class="kpi-card" :entrance="3">
      <template #title><Icon name="plug" module />启用支付渠道</template>
      <p class="metric-value">{{ enabledChannelCount }}</p>
      <p class="kpi-caption">已登记渠道共 {{ channels.length }} 个</p>
    </Card>
  </div>

  <Segments v-model="tab" label="支付查账视图" :options="tabs" />
  <p v-if="notice" role="status" class="notice-banner">{{ notice }}</p>
  <p v-if="error && !channelOpen && !refundOpen && !resolveOpen" role="alert" class="alert-banner">{{ error }}</p>

  <Card v-if="failure">
    <LoadState state="error" :title="failure" @retry="load" />
  </Card>

  <!-- Tab 1: Payments & Anomalies -->
  <template v-else-if="tab === 'payments'">
    <form class="toolbar filter-bar pay-filters" @submit.prevent="load">
      <Field v-model="orderNoFilter" label="订单号" icon="search" />
      <label class="stack filter-control">支付状态
        <select v-model="payStateFilter">
          <option value="">全部状态</option>
          <option v-for="(lbl, k) in paymentStates" :key="k" :value="k">{{ lbl }}</option>
        </select>
      </label>
      <label class="row check-filter"><input v-model="anomaliesOnly" type="checkbox" /><span>仅看异常款 / 待核对</span></label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选</PillButton>
    </form>

    <Card v-if="!payments.length">
      <LoadState state="empty" title="暂无支付记录" description="外部收银尝试、异常来款与站内入账记录会显示在此处。不提供手工将未知支付改为已支付的入口。" />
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
                <span class="small secondary">订单状态：{{ states[p.orderPayState as keyof typeof states] ?? p.orderPayState }} · 第 {{ p.attemptNo }} 次尝试</span>
              </div>
            </td>
            <td data-label="金额与状态">
              <div class="cell-stack">
                <strong class="amount">{{ money(p.amountMinor, p.currency) }}</strong>
                <StatusBadge :status="paymentBadge(p.state)" :label="paymentStates[p.state] ?? p.state" />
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
                  异常原因：{{ anomalyReasons[p.anomalyReason] ?? p.anomalyReason }}
                  <template v-if="p.expectedAmountMinor">（应付 {{ money(p.expectedAmountMinor, p.expectedCurrency || p.currency) }}）</template>
                </p>
                <p v-if="p.refundNo" class="small secondary refund-ref">关联退款：{{ p.refundNo }}（{{ refundStates[p.refundState ?? ''] ?? p.refundState }}）</p>
                <span v-if="!p.anomalyReason && !p.refundNo" class="small secondary">—</span>
              </div>
            </td>
            <td data-label="操作">
              <div class="cell-actions">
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

  <!-- Tab 2: Payment Channels -->
  <template v-else-if="tab === 'channels'">
    <Card :entrance="0">
      <template #title><Icon name="sliders" module />渠道安全边界</template>
      <p v-if="demoAllowed" class="secondary small boundary-copy">当前为演示环境：可登记 demo-checkout 演示收银渠道并配置加密签名密钥；余额支付固定走核心账本路径，不开放给插件替换。</p>
      <p v-else role="alert" class="alert-banner boundary-copy">正式环境：严禁注册或启用任何演示支付渠道（demo-checkout），仅允许经核验的正式支付渠道。</p>
    </Card>

    <Card v-if="!channels.length">
      <LoadState state="empty" title="尚未登记支付渠道" :description="canManageChannels ? '站点所有者可登记支付渠道并加密保存回调签名密钥。' : '请联系站点所有者配置支付渠道。'" />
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
                <p v-if="ch.config?.refundMode" class="small secondary">演示退款模式：{{ ch.config.refundMode }}</p>
              </div>
            </td>
            <td data-label="签名密钥与回调">
              <div class="cell-stack">
                <p class="small secondary">签名密钥：{{ ch.secretConfigured ? '已加密保存' + (ch.secretRotatedAt ? '（轮换于 ' + localDate(ch.secretRotatedAt) + '）' : '') : '未配置' }}</p>
                <p class="mono small secondary callback-url">机器回调端点 /api/v1/payments/callback/{{ ch.id }}</p>
              </div>
            </td>
            <td data-label="操作">
              <div class="cell-actions">
                <PillButton v-if="canManageChannels" variant="secondary" size="small" icon="key" @click="openEditChannel(ch)">编辑与密钥轮换</PillButton>
                <span v-else class="small secondary">—</span>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <!-- Tab 3: Callback Events -->
  <template v-else-if="tab === 'events'">
    <Card v-if="!events.length">
      <LoadState state="empty" title="暂无回调与查询事件" description="所有通过验签的支付/退款回调与主动查询核验结果均按事件号去重并不可篡改记录。" />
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
              <StatusBadge :status="ev.result === 'settled' || ev.result === 'refund_succeeded' ? 'normal' : ev.result.startsWith('rejected') || ev.result === 'mismatch' ? 'terminated' : 'checking'" :label="eventResults[ev.result] ?? ev.result" />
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
              <span class="small secondary">渠道通知：{{ ev.noticeStatus }} · {{ localDate(ev.receivedAt) }}</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <!-- Tab 4: Refunds & Manual Review -->
  <template v-else>
    <form class="toolbar filter-bar pay-filters" @submit.prevent="load">
      <label class="stack filter-control">退款状态
        <select v-model="refundStateFilter">
          <option value="">全部状态</option>
          <option v-for="(lbl, k) in refundStates" :key="k" :value="k">{{ lbl }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选</PillButton>
    </form>

    <Card v-if="!refunds.length">
      <LoadState state="empty" title="暂无退款记录" description="整单退款、异常款原路退款与充值余额不足转人工的记录均显示于此。" />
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
                <span class="small secondary">{{ r.channelName }} · 原因：{{ refundReasons[r.reason] ?? r.reason }}</span>
              </div>
            </td>
            <td data-label="状态">
              <StatusBadge :status="refundBadge(r.state)" :label="refundStates[r.state] ?? r.state" />
            </td>
            <td data-label="金额">
              <div class="cell-stack">
                <strong class="amount">{{ money(r.amountMinor, r.currency) }}</strong>
                <span v-if="r.heldMinor !== '0'" class="small secondary">已锁定用户可退余额：{{ money(r.heldMinor, r.currency) }}</span>
              </div>
            </td>
            <td data-label="参考与说明">
              <div class="cell-stack mono small">
                <span v-if="r.providerTxn">原交易号 {{ r.providerTxn }}</span>
                <span v-if="r.remoteRef">退款远端号 {{ r.remoteRef }}</span>
                <span class="secondary">{{ localDate(r.createdAt) }}</span>
                <p v-if="r.lastError" role="alert" class="small last-error">状态说明：{{ r.lastError }}</p>
              </div>
            </td>
            <td data-label="退款操作">
              <div class="cell-actions">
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

  <!-- Channel Save Sheet -->
  <Sheet v-model="channelOpen" :title="editChannel ? '编辑支付渠道与密钥' : '新增支付渠道'">
    <form class="trade stack" @submit.prevent="saveChannel">
      <template v-if="!editChannel">
        <div class="form-grid">
          <Field v-model="chPlugin" label="渠道插件标识" required :disabled="busy" />
          <Field v-model="chAccountRef" label="商户 / 账号引用" required :disabled="busy" />
        </div>
      </template>
      <p v-else class="mono small ref-banner">{{ editChannel.pluginId }} · {{ editChannel.accountRef }}</p>
      <div class="form-grid">
        <Field v-model="chName" label="渠道显示名称" required :disabled="busy" />
        <label class="stack field-label">状态
          <select v-model="chStatus">
            <option value="enabled">启用</option>
            <option value="disabled">停用</option>
          </select>
        </label>
      </div>
      <label v-if="chPlugin === 'demo-checkout'" class="stack field-label">演示退款模式
        <select v-model="chRefundMode">
          <option value="immediate">immediate（同步成功）</option>
          <option value="pending">pending（异步处理中，需回调或查询）</option>
          <option value="failed">failed（明确拒绝退款）</option>
        </select>
      </label>
      <label class="check-line"><input v-model="chGenerateSecret" type="checkbox" /><span>服务端自动生成 32 字节随机签名密钥（不回传明文）</span></label>
      <Field v-if="!chGenerateSecret" v-model="chSecret" label="回调 HMAC 签名密钥（留空保留现有密钥）" type="password" autocomplete="new-password" :disabled="busy" />
      <Reauth />
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div><PillButton type="submit" :loading="busy" :disabled="!session?.account.recent">保存渠道</PillButton></div>
    </form>
  </Sheet>

  <!-- Refund Initiation Sheet -->
  <Sheet v-model="refundOpen" title="发起原路退款">
    <form v-if="refundTarget" class="trade stack" @submit.prevent="submitRefund">
      <p class="mono small ref-banner">订单 {{ refundTarget.orderNo }} · 交易号 {{ refundTarget.providerTxn }}</p>
      <div class="kv-box row spread"><span>退款金额</span><strong class="amount">{{ money(refundTarget.amountMinor, refundTarget.currency) }}</strong></div>
      <p class="secondary small">退款将锁定原支付核对可退额；充值退款将先锁定用户可退余额，不足时转入人工核实。</p>
      <label class="stack field-label">退款原因
        <select v-model="refundReason">
          <option value="">请选择</option>
          <option v-for="(lbl, k) in refundReasons" :key="k" :value="k">{{ lbl }}</option>
        </select>
      </label>
      <Field v-model="refundNote" label="核实备注（可选）" :disabled="busy" />
      <Reauth />
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div><PillButton type="submit" variant="danger" :loading="busy" :disabled="!refundReason || !session?.account.recent">确认发起退款</PillButton></div>
    </form>
  </Sheet>

  <!-- Manual Refund Resolution Sheet -->
  <Sheet v-model="resolveOpen" :title="resolveAction === 'retry' ? '重试人工退款' : '取消人工退款'">
    <form v-if="resolveTarget" class="trade stack" @submit.prevent="submitResolve">
      <p class="mono small ref-banner">退款单 {{ resolveTarget.refundNo }} · {{ money(resolveTarget.amountMinor, resolveTarget.currency) }}</p>
      <p class="secondary small">{{ resolveAction === 'retry' ? '将重新核对并锁定用户可用余额，然后向原支付渠道发起退款。' : '将标记此人工退款失败并恢复原订单已付款状态。' }}</p>
      <Field v-model="resolveNote" label="处置说明" :disabled="busy" />
      <Reauth />
      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div><PillButton type="submit" :variant="resolveAction === 'cancel' ? 'danger' : 'primary'" :loading="busy" :disabled="!session?.account.recent">确认处置</PillButton></div>
    </form>
  </Sheet>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.kpi-card .metric-value { margin: 0; color: var(--heading) }
.kpi-caption { margin: 0; font: var(--body-small); color: var(--text-secondary) }

.notice-banner, .alert-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control); font: var(--body);
}
.notice-banner {
  background: var(--success-soft); color: var(--success);
  border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border));
}
.alert-banner { background: var(--danger-soft); color: var(--danger) }
.boundary-copy { line-height: 1.65 }
p.boundary-copy { padding: var(--space-md) var(--space-lg) }

.filter-bar {
  padding: var(--space-lg); background: var(--surface);
  border: var(--line) solid var(--border); border-radius: var(--radius-card);
}
.pay-filters > .field { flex: 1 1 180px; min-width: 0 }
.filter-control { flex: 1 1 170px; min-width: 0 }
.check-filter { min-height: var(--touch); align-items: center; flex: 0 1 auto; font: var(--label); cursor: pointer }
.check-filter input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }

.cell-stack { display: flex; flex-direction: column; align-items: flex-start; gap: 4px; min-width: 0; text-align: left }
.cell-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 6px; min-width: 0 }
.cell-stack p { margin: 0 }
.amount { white-space: nowrap }
.data-table th { white-space: nowrap }
.anomaly-note {
  padding: var(--space-sm) var(--space-md); background: var(--danger-soft); color: var(--danger);
  border-radius: var(--radius-control); font: var(--body-small); line-height: 1.6;
}
.refund-ref, .last-error { font: var(--body-small) }
.callback-url { max-width: 34em }

.form-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md); min-width: 0 }
@media (min-width: 540px) { .form-grid { grid-template-columns: repeat(2, minmax(0, 1fr)) } }
.field-label { min-width: 0; font: var(--label) }
.ref-banner { padding: var(--space-sm) var(--space-md); background: var(--surface-subtle); border-radius: var(--radius-control) }
.kv-box { padding: var(--space-md); background: var(--surface-subtle); border-radius: var(--radius-control) }
.check-line {
  display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-sm);
  min-height: var(--touch); font: var(--label); cursor: pointer; min-width: 0;
}
.check-line input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }

@media (max-width: 640px) {
  .cell-stack { align-items: flex-end; text-align: right }
}
</style>
