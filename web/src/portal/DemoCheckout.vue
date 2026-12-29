<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message, session } from './api'
import {
  anomalyReasons, eventResults, localDate, money, paymentBadge, paymentStates, states,
  type PaymentAttempt,
} from './commerce'

const attemptRef = computed(() => decodeURIComponent(location.pathname.replace(/^\/checkout\/demo\//, '')))
const payment = ref<PaymentAttempt>()
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')
const lastResult = ref('')

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    payment.value = (await api<{ payment: PaymentAttempt }>('payments/checkout?attempt=' + encodeURIComponent(attemptRef.value))).payment
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

async function simulate(scenario: string) {
  if (busy.value || !payment.value) return
  busy.value = true
  error.value = notice.value = lastResult.value = ''
  try {
    const res = await api<{ outcome?: { eventKey?: string; result?: string; replay?: boolean }; simulated?: string }>('payments/demo/simulate', {
      attemptRef: payment.value.attemptRef,
      scenario,
    })
    if (res.simulated === 'delayed_paid') {
      notice.value = '远端演示渠道已记录付款，但未推送回调；请由财务在后台「支付与退款」发起主动查询核实入账。'
    } else if (res.outcome) {
      const label = eventResults[res.outcome.result ?? ''] ?? res.outcome.result ?? '已处理'
      lastResult.value = '回调处理结果：' + label + (res.outcome.replay ? '（幂等重放，未重复入账）' : '') + (res.outcome.eventKey ? ' · 事件 ' + res.outcome.eventKey : '')
      notice.value = lastResult.value
    }
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  await load()
}

onMounted(load)
</script>

<template>
  <div class="row spread">
    <h1>演示收银台</h1>
    <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新进度</PillButton>
  </div>
  <Card v-if="failure || !payment">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>
  <template v-else>
    <Card paper :entrance="0">
      <div class="row spread">
        <h2>收银渠道 · {{ payment.channelName }}</h2>
        <StatusBadge :status="paymentBadge(payment.state)" :label="paymentStates[payment.state] ?? payment.state" />
      </div>
      <strong class="amount kpi">{{ money(payment.amountMinor, payment.currency) }}</strong>
      <div class="row spread small">
        <span>订单编号</span>
        <span class="mono">{{ payment.orderNo }}</span>
      </div>
      <div class="row spread small">
        <span>订单状态</span>
        <span>{{ states[payment.orderPayState as keyof typeof states] ?? payment.orderPayState }}</span>
      </div>
      <div class="row spread small">
        <span>支付尝试号</span>
        <span class="mono">{{ payment.attemptRef }}（第 {{ payment.attemptNo }} 次）</span>
      </div>
      <div v-if="payment.providerTxn" class="row spread small">
        <span>渠道交易号</span>
        <span class="mono">{{ payment.providerTxn }}</span>
      </div>
      <div v-if="payment.expiresAt && payment.state === 'pending'" class="row spread small">
        <span>收银截止</span>
        <span>{{ localDate(payment.expiresAt) }}</span>
      </div>
    </Card>

    <Card :entrance="1">
      <template #title><Icon name="monitor" module />收银进度说明</template>
      <p class="secondary">浏览器跳转结果仅展示收银进度，绝不直接将订单标记为已支付；实际入账严格依赖服务端验证渠道回调签名或主动查询结果。</p>
      <p v-if="payment.anomalyReason" role="alert">
        异常标记：{{ anomalyReasons[payment.anomalyReason] ?? payment.anomalyReason }}
        <template v-if="payment.expectedAmountMinor">（应付 {{ money(payment.expectedAmountMinor, payment.expectedCurrency || payment.currency) }}，实收 {{ money(payment.amountMinor, payment.currency) }}）</template>
      </p>
      <p v-if="notice" role="status">{{ notice }}</p>
      <p v-if="error" role="alert">{{ error }}</p>

      <div v-if="session?.demoPaymentAllowed" class="stack detail">
        <h3>演示环境回调演练（服务端签名发送）</h3>
        <div class="row wrap">
          <PillButton :loading="busy" icon="check" @click="simulate('paid')">模拟支付成功（发送验签回调）</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="simulate('delayed_paid')">模拟延迟到账（待主动查询）</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="simulate('duplicate')">模拟重复回调</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="simulate('amount_mismatch')">模拟金额不符回调</PillButton>
          <PillButton variant="secondary" :disabled="busy" @click="simulate('second_payment')">模拟同单第二笔来款</PillButton>
          <PillButton variant="outline" :disabled="busy" @click="simulate('failed')">模拟支付失败</PillButton>
        </div>
      </div>

      <template #footer>
        <a :href="payment.orderKind === 'topup' ? '/wallet' : '/orders#' + payment.orderId">{{ payment.orderKind === 'topup' ? '返回我的钱包' : '返回我的订单' }}</a>
        <a href="/orders">查看全部订单</a>
      </template>
    </Card>
  </template>
</template>

<style scoped>
.paper .kpi { font-size: 1.8rem; line-height: 1.25 }
.wrap { flex-wrap: wrap }
</style>
