<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import { api, message, session } from './api'
import { localDate, money, parseAmount, zeroDecimals, type PaymentAttempt, type PublicPaymentChannel, type Wallet } from './commerce'
import { currencySymbol } from '../site/settings'

defineEmits<{ shop: [] }>()
const types = { topup: '余额充值', purchase: '余额支付', renew: '余额续费', reversal: '整单冲正' }
const currency = session.value!.currency
const wallet = ref<Wallet>()
const channels = ref<PublicPaymentChannel[]>([])
const selectedChannel = ref('')
const error = ref('')
const failure = ref('')
const notice = ref('')
const busy = ref(false)
const open = ref(false)
const extOpen = ref(false)
const offset = ref(0)
const value = ref('')
const minor = computed(() => parseAmount(value.value, currency))
let requestKey = ''

async function fetchWallet(start = 0) {
  failure.value = ''
  try {
    const [wRes, chRes] = await Promise.all([
      api<{ wallet: Wallet }>('me/wallet?offset=' + start),
      api<{ channels: PublicPaymentChannel[] }>('payments/channels').catch(() => ({ channels: [] })),
    ])
    wallet.value = wRes.wallet
    channels.value = chRes.channels
    if (!selectedChannel.value && chRes.channels.length) selectedChannel.value = chRes.channels[0].id
    offset.value = start
  } catch (err) { failure.value = message(err) }
}
async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  try { await fetchWallet(start) }
  finally { busy.value = false }
}
function begin() {
  requestKey = crypto.randomUUID()
  value.value = error.value = notice.value = ''
  open.value = true
}
function beginExternal() {
  requestKey = crypto.randomUUID()
  value.value = error.value = notice.value = ''
  extOpen.value = true
}
async function credit() {
  if (busy.value || !minor.value) return
  busy.value = true
  error.value = ''
  try {
    await api('me/wallet/topup', { amountMinor: minor.value }, requestKey)
    await fetchWallet()
    open.value = false
    notice.value = '演示充值已入账'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
async function startChannelTopUp() {
  if (busy.value || !minor.value || !selectedChannel.value) return
  busy.value = true
  error.value = ''
  try {
    const ord = await api<{ order: { id: string; version: number } }>('me/wallet/topup-order', { amountMinor: minor.value }, 'topup-ord-' + requestKey)
    const chk = await api<{ payment: PaymentAttempt }>('orders/checkout', {
      orderId: ord.order.id, version: ord.order.version, channelId: selectedChannel.value,
    }, 'topup-chk-' + requestKey)
    if (chk.payment.checkoutUrl) {
      location.assign(chk.payment.checkoutUrl)
      return
    }
    extOpen.value = false
    notice.value = '充值单已创建，等待到账。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
onMounted(() => load())
</script>

<template>
  <div class="page stack wallet-page">
    <PageHeader title="我的钱包">
      <template #actions>
        <PillButton variant="ghost" :disabled="busy" icon="refresh" @click="load(offset)">刷新余额</PillButton>
        <PillButton class="shop" icon="shop" @click="$emit('shop')">商城</PillButton>
      </template>
    </PageHeader>

    <Card v-if="failure || !wallet">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load()" />
    </Card>
    <template v-else>
      <section class="hero-banner paper wallet-hero">
        <div class="row spread">
          <h2>可用余额</h2>
          <StatusBadge v-if="wallet.frozen" status="terminated" icon="lock" label="资金已冻结" />
        </div>

        <div class="balance-block stack">
          <strong class="amount kpi balance-kpi">{{ money(wallet.availableMinor, currency) }}</strong>
          <div class="hero-stats">
            <div>
              <span class="secondary">余额</span>
              <strong class="hero-stat">{{ money(wallet.balanceMinor, currency) }}</strong>
            </div>
            <div>
              <span class="secondary">冻结金额</span>
              <strong class="hero-stat">{{ money(wallet.heldMinor, currency) }}</strong>
            </div>
            <div>
              <span class="secondary">结算币种</span>
              <strong class="hero-stat">{{ currencySymbol(currency) }} {{ currency }}</strong>
            </div>
          </div>
        </div>

        <div class="action-row hero-actions">
          <PillButton v-if="channels.length" :disabled="busy || wallet.frozen" icon="layers" @click="beginExternal">渠道充值</PillButton>
          <PillButton v-if="session?.demoTopUp" :variant="channels.length ? 'secondary' : 'primary'" :disabled="busy || wallet.frozen" icon="wallet" @click="begin">演示充值</PillButton>
          <a class="hero-link" href="/orders">我的订单</a>
        </div>
      </section>

      <p v-if="wallet.frozen" role="alert" class="frozen-alert">对账异常，资金操作已暂停，请联系管理员。</p>
      <p v-if="notice" role="status" class="notice">{{ notice }}</p>

      <Card :entrance="1" class="ledger-card">
        <template #title><Icon module name="ledger" />余额流水</template>
        <template #action><span class="secondary small">{{ wallet.entries.length }} 条</span></template>
        <LoadState v-if="!wallet.entries.length" state="empty" title="暂无流水" />
        <div v-else class="data-table-wrap admin-card-table">
          <table class="data-table ledger-table">
            <thead>
              <tr>
                <th scope="col">类型 / 单号</th>
                <th scope="col">变动金额</th>
                <th scope="col">入账时间</th>
                <th scope="col">流水编号</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="e in wallet.entries" :key="e.id">
                <td data-label="流水类型">
                  <div class="cell type-cell">
                    <strong>{{ types[e.kind] }}</strong>
                    <span class="mono small secondary">{{ e.orderNo }}</span>
                  </div>
                </td>
                <td data-label="变动金额">
                  <div class="cell amount-cell">
                    <span class="amount" :class="{ credit: !e.deltaMinor.startsWith('-') }">{{ money(e.deltaMinor, currency) }}</span>
                  </div>
                </td>
                <td data-label="入账时间">
                  <div class="cell small secondary">{{ localDate(e.postedAt) }} · {{ session?.timezone }}</div>
                </td>
                <td data-label="流水编号">
                  <div class="cell mono small entry-id">{{ e.id }}</div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="offset || wallet.entries.length === 30" class="pager">
          <PillButton variant="secondary" :disabled="busy || !offset" @click="load(offset - 30)">上一页</PillButton>
          <span>第 {{ offset / 30 + 1 }} 页</span>
          <PillButton variant="secondary" :disabled="busy || wallet.entries.length !== 30" @click="load(offset + 30)">下一页</PillButton>
        </div>
      </Card>
    </template>
  </div>

  <Sheet v-model="open" title="演示充值">
    <form class="trade stack wallet-form" @submit.prevent="credit">
      <p class="form-help">演示充值不会实际扣款。</p>
      <Field v-model="value" :label="'充值金额（' + currency + '）'" inputmode="decimal" maxlength="22" required
        :disabled="busy" :error="value && !minor ? (zeroDecimals(currency) ? '请输入正整数' : '请输入正数，最多两位小数') : ''" />
      <div class="preview-row row spread"><span>入账金额</span><span class="amount">{{ minor ? money(minor, currency) : '—' }}</span></div>
      <p v-if="error" role="alert" class="error-box">{{ error }}</p>
      <div class="form-actions">
        <PillButton type="submit" icon="wallet" :loading="busy" :disabled="!minor">确认充值</PillButton>
      </div>
    </form>
  </Sheet>
  <Sheet v-model="extOpen" title="外部支付渠道充值">
    <form class="trade stack wallet-form" @submit.prevent="startChannelTopUp">
      <label class="stack">支付渠道
        <select v-model="selectedChannel">
          <option v-for="ch in channels" :key="ch.id" :value="ch.id">{{ ch.name }}</option>
        </select>
      </label>
      <Field v-model="value" :label="'充值金额（' + currency + '）'" inputmode="decimal" maxlength="22" required
        :disabled="busy" :error="value && !minor ? (zeroDecimals(currency) ? '请输入正整数' : '请输入正数，最多两位小数') : ''" />
      <div class="preview-row row spread"><span>入账金额</span><span class="amount">{{ minor ? money(minor, currency) : '—' }}</span></div>
      <p v-if="error" role="alert" class="error-box">{{ error }}</p>
      <div class="form-actions">
        <PillButton type="submit" icon="arrow" :loading="busy" :disabled="!minor || !selectedChannel">前往收银台充值</PillButton>
      </div>
    </form>
  </Sheet>
</template>

<style scoped>
.balance-block { gap: var(--space-lg) }
.balance-kpi { text-align: left; color: var(--on-paper); font-size: clamp(2rem, 5vw, 2.75rem); line-height: 1.15 }
.hero-stats { padding-top: var(--space-md); border-top: var(--line) solid var(--paper-line) }
.hero-stat { color: var(--on-paper); font: 600 1.05rem/1.4 var(--mono); font-variant-numeric: tabular-nums; overflow-wrap: anywhere }
.hero-stats .secondary { font: var(--caption) }
.hero-actions { gap: var(--space-sm) }
.hero-actions .primary { --fill: var(--on-paper); --primary-hover: var(--paper-secondary); color: var(--paper) }
.hero-actions .secondary {
  --fill: var(--ripple);
  --border: var(--paper-line);
  --brand-soft: var(--paper-line);
  background: transparent;
  color: var(--on-paper);
}
.hero-actions .pill:disabled { --fill: var(--ripple); color: var(--paper-secondary); background: transparent }
.hero-link {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height);
  padding: 0 18px;
  border-radius: var(--radius-pill);
  border: var(--line) solid var(--paper-line);
  color: var(--on-paper) !important;
  font: var(--button);
  text-decoration: none;
}
.hero-link:hover { background: var(--ripple) }
.frozen-alert { padding: var(--space-md) var(--space-lg); background: var(--danger-soft); border-radius: var(--radius-control); line-height: 1.5 }
.ledger-table th { white-space: nowrap }
.ledger-table th:nth-child(2) { text-align: right }
@container (width > 1060px) {
  .ledger-table { table-layout: fixed }
  .ledger-table th:nth-child(1) { width: 30% }
  .ledger-table th:nth-child(2) { width: 16% }
  .ledger-table th:nth-child(3) { width: 25% }
  .ledger-table th:nth-child(4) { width: 29% }
}
.cell { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 3px; justify-items: start }
.type-cell strong { color: var(--heading); font: var(--body-strong) }
.amount-cell { justify-items: end; text-align: right }
.ledger-table .amount { white-space: normal; overflow-wrap: anywhere; text-align: right; max-width: 100% }
.credit { color: var(--success) }
.entry-id { overflow-wrap: anywhere }
.preview-row { padding: var(--space-md) var(--space-lg); background: var(--surface-subtle); border-radius: var(--radius-control) }
.error-box { padding: var(--space-md); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
@media (max-width: 767px) { .shop { display: none } }
</style>
