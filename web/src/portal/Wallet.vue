<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import { api, message, session } from './api'
import { localDate, money, parseAmount, zeroDecimals, type PaymentAttempt, type PublicPaymentChannel, type Wallet } from './commerce'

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

async function load(start = 0) {
  if (busy.value) return
  busy.value = true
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
    open.value = false
    notice.value = '演示充值已入账'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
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
    notice.value = '充值单已创建，等待收银回调确认。'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
onMounted(() => load())
</script>

<template>
  <div class="stack wallet-page">
    <header class="page-header">
      <div class="head-copy">
        <span class="eyebrow">WALLET &amp; LEDGER</span>
        <h1>我的钱包</h1>
        <p>管理可用余额、查看资金冻结情况与每一笔账户流水。</p>
      </div>
      <div class="action-row">
        <PillButton variant="ghost" :disabled="busy" icon="refresh" @click="load(offset)">刷新余额</PillButton>
        <PillButton class="shop" icon="shop" @click="$emit('shop')">商城</PillButton>
      </div>
    </header>

    <Card v-if="failure || !wallet">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load()" />
    </Card>
    <template v-else>
      <section class="hero-banner paper wallet-hero">
        <div class="hero-top">
          <div class="stack hero-title">
            <span class="eyebrow">AVAILABLE BALANCE</span>
            <h2>可用余额</h2>
          </div>
          <div class="row">
            <span class="chip currency-chip">{{ currency }}</span>
            <span v-if="wallet.frozen" class="chip frozen-chip">资金已冻结</span>
          </div>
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
              <strong class="hero-stat">{{ currency }}</strong>
            </div>
          </div>
        </div>

        <div class="action-row hero-actions">
          <PillButton v-if="channels.length" :disabled="busy || wallet.frozen" icon="layers" @click="beginExternal">渠道充值</PillButton>
          <PillButton v-if="session?.demoTopUp" :variant="channels.length ? 'secondary' : 'primary'" :disabled="busy || wallet.frozen" icon="wallet" @click="begin">演示充值</PillButton>
          <a class="hero-link" href="/orders">查看我的订单</a>
        </div>
      </section>

      <p v-if="wallet.frozen" role="alert" class="frozen-alert">对账发现差异，资金操作已暂停。请联系站点管理员。</p>
      <p v-if="notice" role="status" class="notice">{{ notice }}</p>

      <Card :entrance="1" class="ledger-card">
        <template #title><Icon module name="ledger" />余额流水</template>
        <template #action><span class="chip ledger-count">{{ wallet.entries.length }} 条</span></template>
        <LoadState v-if="!wallet.entries.length" state="empty" title="暂无流水" description="本人的充值、支付和冲正记录会显示在这里。" />
        <div v-else class="ledger-shell">
        <div class="data-table-wrap ledger-wrap">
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
        </div>
        <div v-if="offset || wallet.entries.length === 30" class="row spread pager">
          <PillButton variant="secondary" :disabled="busy || !offset" @click="load(offset - 30)">上一页</PillButton>
          <PillButton variant="secondary" :disabled="busy || wallet.entries.length !== 30" @click="load(offset + 30)">下一页</PillButton>
        </div>
      </Card>
    </template>
  </div>

  <Sheet v-model="open" title="演示充值">
    <form class="trade stack wallet-form" @submit.prevent="credit">
      <p class="secondary">仅用于演示站点，不会产生实际收款。</p>
      <Field v-model="value" :label="'充值金额（' + currency + '）'" inputmode="decimal" maxlength="22" required
        :disabled="busy" :error="value && !minor ? (zeroDecimals(currency) ? '请输入正整数' : '请输入正数，最多两位小数') : ''" />
      <div class="preview-row row spread"><span>入账金额</span><span class="amount">{{ minor ? money(minor, currency) : '—' }}</span></div>
      <p v-if="error" role="alert" class="error-box">{{ error }}</p>
      <PillButton type="submit" icon="wallet" :loading="busy" :disabled="!minor">确认充值</PillButton>
    </form>
  </Sheet>
  <Sheet v-model="extOpen" title="外部支付渠道充值">
    <form class="trade stack wallet-form" @submit.prevent="startChannelTopUp">
      <p class="secondary small">余额充值仅能通过已启用的外部支付渠道完成，不可使用站内余额给自己充值。</p>
      <label class="stack">支付渠道
        <select v-model="selectedChannel">
          <option v-for="ch in channels" :key="ch.id" :value="ch.id">{{ ch.name }}</option>
        </select>
      </label>
      <Field v-model="value" :label="'充值金额（' + currency + '）'" inputmode="decimal" maxlength="22" required
        :disabled="busy" :error="value && !minor ? (zeroDecimals(currency) ? '请输入正整数' : '请输入正数，最多两位小数') : ''" />
      <div class="preview-row row spread"><span>入账金额</span><span class="amount">{{ minor ? money(minor, currency) : '—' }}</span></div>
      <p v-if="error" role="alert" class="error-box">{{ error }}</p>
      <PillButton type="submit" icon="arrow" :loading="busy" :disabled="!minor || !selectedChannel">前往收银台充值</PillButton>
    </form>
  </Sheet>
</template>

<style scoped>
.head-copy { display: grid; gap: var(--space-xs); min-width: 0 }
.wallet-hero { gap: var(--space-xl) }
.hero-top { display: flex; justify-content: space-between; align-items: flex-start; flex-wrap: wrap; gap: var(--space-md) }
.hero-title { gap: var(--space-xs) }
.currency-chip { font-family: var(--mono) }
.frozen-chip { background: var(--danger-soft); color: var(--danger) }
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
.notice {
  padding: var(--space-md) var(--space-lg);
  background: var(--brand-soft);
  color: var(--link);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  font: var(--body-strong);
}
.ledger-card { gap: var(--space-lg) }
.ledger-count { background: var(--surface-subtle); color: var(--text-secondary) }
.ledger-shell { min-width: 0; container-type: inline-size }
/* 表格模式：固定列宽 + 允许换行，金额不再溢出压到相邻列 */
.ledger-table { table-layout: fixed; width: 100% }
.ledger-table :is(th, td) { overflow-wrap: anywhere; min-width: 0 }
.ledger-table th:nth-child(1) { width: 28% }
.ledger-table th:nth-child(2) { width: 24% }
.ledger-table th:nth-child(3) { width: 26% }
.ledger-table th:nth-child(4) { width: 22% }
.cell { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 3px; justify-items: start }
.type-cell strong { color: var(--heading); font: var(--body-strong) }
.amount-cell { justify-items: end; text-align: right }
.ledger-table .amount { white-space: normal; overflow-wrap: anywhere; text-align: right; max-width: 100% }
.credit { color: var(--success) }
.entry-id { overflow-wrap: anywhere }
.pager { margin-top: var(--space-xs) }
/* 窄容器（平板竖屏 / 手机）：流水改为卡片，参考 admin-layout.css */
@container (max-width: 760px) {
  .ledger-wrap { border: 0; background: transparent; border-radius: 0; overflow: visible }
  .ledger-table, .ledger-table tbody { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md) }
  .ledger-table thead {
    position: absolute; width: 1px; height: 1px; overflow: hidden;
    clip-path: inset(50%); white-space: nowrap;
  }
  .ledger-table tbody tr {
    display: grid; grid-template-columns: minmax(0, 1fr);
    padding: 4px var(--space-lg);
    background: var(--surface);
    border: var(--line) solid var(--border);
    border-radius: var(--radius-card);
  }
  .ledger-table tbody tr + tr { border-top: var(--line) solid var(--border) }
  .ledger-table tbody td {
    display: grid;
    grid-template-columns: minmax(96px, 34%) minmax(0, 1fr);
    gap: var(--space-sm);
    align-items: center;
    min-width: 0;
    padding: 10px 0;
    text-align: right;
    justify-items: end;
  }
  .ledger-table tbody td + td { border-top: var(--line) solid var(--divider) }
  .ledger-table tbody td::before {
    content: attr(data-label);
    justify-self: start; text-align: left;
    color: var(--text-secondary); font: var(--label);
    overflow-wrap: normal;
  }
  .ledger-table tbody td > * { grid-column: 2; min-width: 0; max-width: 100%; text-align: right; justify-items: end }
  .ledger-table tbody td .cell { justify-items: end; align-items: flex-end; text-align: right }
}
.wallet-form { min-width: 0 }
.wallet-form .stack { font: var(--label) }
.preview-row { padding: var(--space-md) var(--space-lg); background: var(--surface-subtle); border-radius: var(--radius-control) }
.error-box { padding: var(--space-md); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
@media (max-width: 767px) { .shop { display: none } }
@media (max-width: 640px) {
  .ledger-table .cell { justify-self: end; text-align: right; justify-items: end }
  .ledger-table .type-cell { justify-items: end }
}
</style>
