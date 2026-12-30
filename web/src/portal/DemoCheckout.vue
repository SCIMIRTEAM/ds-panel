<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import HintIcon from '../ui/HintIcon.vue'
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
      notice.value = '渠道已收款但未回调，请财务在「支付与退款」中查询。'
    } else if (res.outcome) {
      const label = eventResults[res.outcome.result ?? ''] ?? '已处理'
      lastResult.value = '回调结果：' + label + (res.outcome.replay ? '（未重复入账）' : '') + (res.outcome.eventKey ? ' · 事件 ' + res.outcome.eventKey : '')
      notice.value = lastResult.value
    }
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  await load()
}

onMounted(load)
</script>

<template>
  <div class="page stack checkout-page">
    <PageHeader title="演示收银台">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新进度</PillButton>
      </template>
    </PageHeader>

    <Card v-if="failure || !payment" class="checkout-state">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>
    <template v-else>
      <section class="hero-banner paper payment-hero">
        <div class="payment-top">
          <h2>收银渠道 · {{ payment.channelName }}</h2>
          <StatusBadge :status="paymentBadge(payment.state)" :label="paymentStates[payment.state] ?? '待核对'" />
        </div>
        <div class="amount-block stack">
          <span class="secondary">应付金额</span>
          <strong class="checkout-amount">{{ money(payment.amountMinor, payment.currency) }}</strong>
        </div>
        <dl class="payment-meta">
          <div class="meta-row">
            <dt>订单号</dt>
            <dd class="mono">{{ payment.orderNo }}</dd>
          </div>
          <div class="meta-row">
            <dt>订单状态</dt>
            <dd>{{ states[payment.orderPayState as keyof typeof states] ?? '待核对' }}</dd>
          </div>
          <div class="meta-row">
            <dt>支付编号</dt>
            <dd class="mono">{{ payment.attemptRef }}（第 {{ payment.attemptNo }} 次）</dd>
          </div>
          <div v-if="payment.providerTxn" class="meta-row">
            <dt>渠道交易号</dt>
            <dd class="mono">{{ payment.providerTxn }}</dd>
          </div>
          <div v-if="payment.expiresAt && payment.state === 'pending'" class="meta-row">
            <dt>支付截止</dt>
            <dd>{{ localDate(payment.expiresAt) }}</dd>
          </div>
        </dl>
      </section>

      <Card :entrance="1" class="progress-card">
        <template #title><Icon name="monitor" module />收银进度</template>
        <template #action><HintIcon label="入账说明" text="浏览器仅显示进度，到账以服务端核验回调或查询结果为准。" /></template>
        <p v-if="payment.anomalyReason" role="alert" class="alert-box">
          异常标记：{{ anomalyReasons[payment.anomalyReason] ?? '待核对' }}
          <template v-if="payment.expectedAmountMinor">（应付 {{ money(payment.expectedAmountMinor, payment.expectedCurrency || payment.currency) }}，实收 {{ money(payment.amountMinor, payment.currency) }}）</template>
        </p>
        <p v-if="notice" role="status" class="notice">{{ notice }}</p>
        <p v-if="error" role="alert" class="alert-box">{{ error }}</p>

        <div v-if="session?.demoPaymentAllowed" class="stack sim-block detail">
          <h3>模拟支付回调</h3>
          <div class="card-grid portal-grid sim-buttons">
            <PillButton :loading="busy" icon="check" @click="simulate('paid')">模拟支付成功</PillButton>
            <PillButton variant="secondary" :disabled="busy" icon="clock" @click="simulate('delayed_paid')">模拟延迟到账</PillButton>
            <PillButton variant="secondary" :disabled="busy" icon="refresh" @click="simulate('duplicate')">模拟重复回调</PillButton>
            <PillButton variant="secondary" :disabled="busy" icon="sliders" @click="simulate('amount_mismatch')">模拟金额不符</PillButton>
            <PillButton variant="secondary" :disabled="busy" icon="layers" @click="simulate('second_payment')">模拟重复付款</PillButton>
            <PillButton variant="outline" :disabled="busy" icon="close" @click="simulate('failed')">模拟支付失败</PillButton>
          </div>
        </div>

        <template #footer>
          <div class="action-row footer-links">
            <a class="back-link" :href="payment.orderKind === 'topup' ? '/wallet' : '/orders#' + payment.orderId">
              <Icon name="wallet" v-if="payment.orderKind === 'topup'" :size="16" /><Icon v-else name="order" :size="16" />
              {{ payment.orderKind === 'topup' ? '返回我的钱包' : '返回我的订单' }}
            </a>
            <a class="all-link" href="/orders">查看全部订单</a>
          </div>
        </template>
      </Card>
    </template>
  </div>
</template>

<style scoped>
.payment-top { display: flex; justify-content: space-between; align-items: flex-start; flex-wrap: wrap; gap: var(--space-md) }
.amount-block { gap: var(--space-xs) }
.checkout-amount { font: 600 clamp(2rem, 6vw, 2.75rem)/1.15 var(--mono); font-variant-numeric: tabular-nums; color: var(--on-paper); overflow-wrap: anywhere }
.payment-meta { display: grid; gap: 0; margin: 0; border-top: var(--line) solid var(--paper-line) }
.meta-row {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  flex-wrap: wrap;
  gap: var(--space-xs) var(--space-md);
  padding-block: var(--space-sm);
  border-bottom: var(--line) solid var(--paper-line);
  font: var(--body-small);
}
.meta-row dt { color: var(--paper-secondary) }
.meta-row dd { margin: 0; text-align: right; color: var(--on-paper); min-width: 0; overflow-wrap: anywhere; flex: 1 1 10rem }
.alert-box { padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control); line-height: 1.6 }
.alert-box { background: var(--danger-soft) }
.sim-block { display: grid; gap: var(--space-md) }
.sim-buttons { gap: var(--space-sm) }
.footer-links { width: 100%; justify-content: space-between }
.footer-links a { text-decoration: none }
.footer-links a:hover { text-decoration: underline }
.back-link { gap: var(--space-xs) }
</style>
