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
  <div class="row spread">
    <h1>支付与退款查账</h1>
    <div class="row">
      <PillButton v-if="canManageChannels" icon="layers" @click="openCreateChannel">新增支付渠道</PillButton>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
    </div>
  </div>

  <Segments v-model="tab" label="支付查账视图" :options="tabs" />
  <p v-if="notice" role="status">{{ notice }}</p>
  <p v-if="error && !channelOpen && !refundOpen && !resolveOpen" role="alert">{{ error }}</p>

  <Card v-if="failure">
    <LoadState state="error" :title="failure" @retry="load" />
  </Card>

  <!-- Tab 1: Payments & Anomalies -->
  <template v-else-if="tab === 'payments'">
    <form class="pay-filters" @submit.prevent="load">
      <Field v-model="orderNoFilter" label="订单号" />
      <label class="stack">支付状态
        <select v-model="payStateFilter">
          <option value="">全部状态</option>
          <option v-for="(lbl, k) in paymentStates" :key="k" :value="k">{{ lbl }}</option>
        </select>
      </label>
      <label class="row check-filter"><input v-model="anomaliesOnly" type="checkbox" />仅看异常款 / 待核对</label>
      <PillButton type="submit" variant="secondary" :disabled="busy">筛选</PillButton>
    </form>

    <Card v-if="!payments.length">
      <LoadState state="empty" title="暂无支付记录" description="外部收银尝试、异常来款与站内入账记录会显示在此处。不提供手工将未知支付改为已支付的入口。" />
    </Card>
    <div v-else class="commerce-grid">
      <Card v-for="(p, i) in payments" :key="p.id" :entrance="i">
        <template #title><Icon name="order" module />{{ p.channelName }}</template>
        <template #action><StatusBadge :status="paymentBadge(p.state)" :label="paymentStates[p.state] ?? p.state" /></template>
        <div class="row spread">
          <span class="mono">{{ p.orderNo }}</span>
          <strong class="amount">{{ money(p.amountMinor, p.currency) }}</strong>
        </div>
        <p class="small secondary">订单状态：{{ states[p.orderPayState as keyof typeof states] ?? p.orderPayState }} · 第 {{ p.attemptNo }} 次尝试</p>
        <p class="mono small">尝试号 {{ p.attemptRef }}</p>
        <p v-if="p.providerTxn" class="mono small">交易号 {{ p.providerTxn }}</p>
        <p v-if="p.anomalyReason" role="alert">
          异常原因：{{ anomalyReasons[p.anomalyReason] ?? p.anomalyReason }}
          <template v-if="p.expectedAmountMinor">（应付 {{ money(p.expectedAmountMinor, p.expectedCurrency || p.currency) }}）</template>
        </p>
        <p v-if="p.refundNo" class="small secondary">关联退款：{{ p.refundNo }}（{{ refundStates[p.refundState ?? ''] ?? p.refundState }}）</p>
        <p class="small secondary">{{ localDate(p.createdAt) }}</p>
        <template #footer>
          <div class="row wrap">
            <PillButton v-if="p.channelId !== 'balance' && p.channelId !== 'demo'" variant="secondary" size="small" :disabled="busy" @click="queryPayment(p)">主动查询</PillButton>
            <PillButton v-if="p.refundable" variant="outline" size="small" :disabled="busy" @click="openRefund(p)">原路退款</PillButton>
          </div>
        </template>
      </Card>
    </div>
  </template>

  <!-- Tab 2: Payment Channels -->
  <template v-else-if="tab === 'channels'">
    <Card :entrance="0">
      <template #title><Icon name="sliders" module />渠道安全边界</template>
      <p v-if="demoAllowed" class="secondary">当前为演示环境：可登记 demo-checkout 演示收银渠道并配置加密签名密钥；余额支付固定走核心账本路径，不开放给插件替换。</p>
      <p v-else role="alert">正式环境：严禁注册或启用任何演示支付渠道（demo-checkout），仅允许经核验的正式支付渠道。</p>
    </Card>

    <Card v-if="!channels.length">
      <LoadState state="empty" title="尚未登记支付渠道" :description="canManageChannels ? '站点所有者可登记支付渠道并加密保存回调签名密钥。' : '请联系站点所有者配置支付渠道。'" />
    </Card>
    <div v-else class="commerce-grid">
      <Card v-for="(ch, i) in channels" :key="ch.id" :entrance="i">
        <template #title><Icon name="layers" module />{{ ch.name }}</template>
        <template #action><StatusBadge :status="ch.status === 'enabled' ? 'normal' : 'suspended'" :label="ch.status === 'enabled' ? '已启用' : '已停用'" /></template>
        <p class="mono small">插件 {{ ch.pluginId }} · 商户 {{ ch.accountRef }}</p>
        <p class="small secondary">
          签名密钥：{{ ch.secretConfigured ? '已加密保存' + (ch.secretRotatedAt ? '（轮换于 ' + localDate(ch.secretRotatedAt) + '）' : '') : '未配置' }}
        </p>
        <p v-if="ch.config?.refundMode" class="small secondary">演示退款模式：{{ ch.config.refundMode }}</p>
        <p class="mono small secondary">机器回调端点 /api/v1/payments/callback/{{ ch.id }}</p>
        <template v-if="canManageChannels" #footer>
          <PillButton variant="secondary" size="small" @click="openEditChannel(ch)">编辑与密钥轮换</PillButton>
        </template>
      </Card>
    </div>
  </template>

  <!-- Tab 3: Callback Events -->
  <template v-else-if="tab === 'events'">
    <Card v-if="!events.length">
      <LoadState state="empty" title="暂无回调与查询事件" description="所有通过验签的支付/退款回调与主动查询核验结果均按事件号去重并不可篡改记录。" />
    </Card>
    <div v-else class="commerce-grid">
      <Card v-for="(ev, i) in events" :key="ev.id" :entrance="i">
        <template #title><Icon name="monitor" module />{{ ev.channelName }}</template>
        <template #action><StatusBadge :status="ev.result === 'settled' || ev.result === 'refund_succeeded' ? 'normal' : ev.result.startsWith('rejected') || ev.result === 'mismatch' ? 'terminated' : 'checking'" :label="eventResults[ev.result] ?? ev.result" /></template>
        <p class="mono small">事件 {{ ev.eventKey }}（{{ ev.eventKind === 'refund' ? '退款' : '支付' }}）</p>
        <p v-if="ev.providerTxn" class="mono small">交易号 {{ ev.providerTxn }}</p>
        <p v-if="ev.amountMinor && ev.currency" class="amount">{{ money(ev.amountMinor, ev.currency) }}</p>
        <p class="small secondary">渠道通知：{{ ev.noticeStatus }} · {{ localDate(ev.receivedAt) }}</p>
      </Card>
    </div>
  </template>

  <!-- Tab 4: Refunds & Manual Review -->
  <template v-else>
    <form class="pay-filters" @submit.prevent="load">
      <label class="stack">退款状态
        <select v-model="refundStateFilter">
          <option value="">全部状态</option>
          <option v-for="(lbl, k) in refundStates" :key="k" :value="k">{{ lbl }}</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" :disabled="busy">筛选</PillButton>
    </form>

    <Card v-if="!refunds.length">
      <LoadState state="empty" title="暂无退款记录" description="整单退款、异常款原路退款与充值余额不足转人工的记录均显示于此。" />
    </Card>
    <div v-else class="commerce-grid">
      <Card v-for="(r, i) in refunds" :key="r.id" :entrance="i">
        <template #title><Icon name="order" module />{{ r.refundNo }}</template>
        <template #action><StatusBadge :status="refundBadge(r.state)" :label="refundStates[r.state] ?? r.state" /></template>
        <div class="row spread">
          <span class="mono">{{ r.orderNo }}</span>
          <strong class="amount">{{ money(r.amountMinor, r.currency) }}</strong>
        </div>
        <p class="small secondary">{{ r.channelName }} · 原因：{{ refundReasons[r.reason] ?? r.reason }}</p>
        <p v-if="r.providerTxn" class="mono small">原交易号 {{ r.providerTxn }}</p>
        <p v-if="r.remoteRef" class="mono small">退款远端号 {{ r.remoteRef }}</p>
        <p v-if="r.heldMinor !== '0'" class="small secondary">已锁定用户可退余额：{{ money(r.heldMinor, r.currency) }}</p>
        <p v-if="r.lastError" role="alert">状态说明：{{ r.lastError }}</p>
        <p class="small secondary">{{ localDate(r.createdAt) }}</p>
        <template #footer>
          <div class="row wrap">
            <PillButton v-if="r.state === 'pending' && r.channelId !== 'balance' && r.channelId !== 'demo'" variant="secondary" size="small" :disabled="busy" @click="queryRefund(r)">查询退款</PillButton>
            <PillButton v-if="r.state === 'manual'" variant="secondary" size="small" :disabled="busy" @click="openResolve(r, 'retry')">重试退款</PillButton>
            <PillButton v-if="r.state === 'manual'" variant="outline" size="small" :disabled="busy" @click="openResolve(r, 'cancel')">取消退款</PillButton>
            <template v-if="demoAllowed && r.channelId !== 'balance' && r.channelId !== 'demo'">
              <PillButton v-if="r.state === 'pending'" variant="ghost" size="small" :disabled="busy" @click="simulateRefund(r, 'refund_succeeded')">模拟退款成功</PillButton>
              <PillButton v-if="r.state === 'pending'" variant="ghost" size="small" :disabled="busy" @click="simulateRefund(r, 'refund_failed')">模拟退款失败</PillButton>
              <PillButton v-if="r.state === 'succeeded'" variant="ghost" size="small" :disabled="busy" @click="simulateRefund(r, 'refund_stale_pending')">演练乱序旧状态</PillButton>
            </template>
          </div>
        </template>
      </Card>
    </div>
  </template>

  <!-- Channel Save Sheet -->
  <Sheet v-model="channelOpen" :title="editChannel ? '编辑支付渠道与密钥' : '新增支付渠道'">
    <form class="trade stack" @submit.prevent="saveChannel">
      <template v-if="!editChannel">
        <Field v-model="chPlugin" label="渠道插件标识" required :disabled="busy" />
        <Field v-model="chAccountRef" label="商户 / 账号引用" required :disabled="busy" />
      </template>
      <p v-else class="mono small">{{ editChannel.pluginId }} · {{ editChannel.accountRef }}</p>
      <Field v-model="chName" label="渠道显示名称" required :disabled="busy" />
      <label class="stack">状态
        <select v-model="chStatus">
          <option value="enabled">启用</option>
          <option value="disabled">停用</option>
        </select>
      </label>
      <label v-if="chPlugin === 'demo-checkout'" class="stack">演示退款模式
        <select v-model="chRefundMode">
          <option value="immediate">immediate（同步成功）</option>
          <option value="pending">pending（异步处理中，需回调或查询）</option>
          <option value="failed">failed（明确拒绝退款）</option>
        </select>
      </label>
      <label class="row"><input v-model="chGenerateSecret" type="checkbox" />服务端自动生成 32 字节随机签名密钥（不回传明文）</label>
      <Field v-if="!chGenerateSecret" v-model="chSecret" label="回调 HMAC 签名密钥（留空保留现有密钥）" type="password" autocomplete="new-password" :disabled="busy" />
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" :loading="busy" :disabled="!session?.account.recent">保存渠道</PillButton>
    </form>
  </Sheet>

  <!-- Refund Initiation Sheet -->
  <Sheet v-model="refundOpen" title="发起原路退款">
    <form v-if="refundTarget" class="trade stack" @submit.prevent="submitRefund">
      <p class="mono small">订单 {{ refundTarget.orderNo }} · 交易号 {{ refundTarget.providerTxn }}</p>
      <div class="row spread"><span>退款金额</span><strong class="amount">{{ money(refundTarget.amountMinor, refundTarget.currency) }}</strong></div>
      <p class="secondary small">退款将锁定原支付核对可退额；充值退款将先锁定用户可退余额，不足时转入人工核实。</p>
      <label class="stack">退款原因
        <select v-model="refundReason">
          <option value="">请选择</option>
          <option v-for="(lbl, k) in refundReasons" :key="k" :value="k">{{ lbl }}</option>
        </select>
      </label>
      <Field v-model="refundNote" label="核实备注（可选）" :disabled="busy" />
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" variant="danger" :loading="busy" :disabled="!refundReason || !session?.account.recent">确认发起退款</PillButton>
    </form>
  </Sheet>

  <!-- Manual Refund Resolution Sheet -->
  <Sheet v-model="resolveOpen" :title="resolveAction === 'retry' ? '重试人工退款' : '取消人工退款'">
    <form v-if="resolveTarget" class="trade stack" @submit.prevent="submitResolve">
      <p class="mono small">退款单 {{ resolveTarget.refundNo }} · {{ money(resolveTarget.amountMinor, resolveTarget.currency) }}</p>
      <p class="secondary small">{{ resolveAction === 'retry' ? '将重新核对并锁定用户可用余额，然后向原支付渠道发起退款。' : '将标记此人工退款失败并恢复原订单已付款状态。' }}</p>
      <Field v-model="resolveNote" label="处置说明" :disabled="busy" />
      <Reauth />
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" :variant="resolveAction === 'cancel' ? 'danger' : 'primary'" :loading="busy" :disabled="!session?.account.recent">确认处置</PillButton>
    </form>
  </Sheet>
</template>

<style scoped>
.pay-filters { display: flex; flex-wrap: wrap; align-items: end; gap: var(--space-sm) }
.pay-filters > :not(button) { flex: 1 1 190px; min-width: 0 }
.check-filter { min-height: var(--touch); align-items: center }
.wrap { flex-wrap: wrap }
input[type=checkbox] { width: 20px; height: 20px; accent-color: var(--brand-primary) }
</style>
