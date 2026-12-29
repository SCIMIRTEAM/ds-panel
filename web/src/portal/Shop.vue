<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import { api, message, session } from './api'
import { cycles, money, type Catalog, type Order, type Price, type Product, type Quote } from './commerce'
import SnapshotInfo from './SnapshotInfo.vue'

const catalog = ref<Catalog>()
const selected = ref<Product>()
const cycle = ref<Price['cycle']>('month')
const options = ref<Record<string, string>>({})
const price = computed(() => selected.value?.prices.find(p => p.cycle === cycle.value))
const open = ref(false)
const busy = ref(false)
const failure = ref('')
const error = ref('')
const quote = ref<Quote>()
const stale = ref(false)

async function load() {
  failure.value = ''
  try { catalog.value = (await api<{ catalog: Catalog }>('products')).catalog }
  catch (err) { failure.value = message(err) }
}
function configure(product: Product) {
  selected.value = product
  cycle.value = product.prices[0].cycle
  options.value = Object.fromEntries(Object.entries(product.optionsSchema).map(([k, values]) => [k, values[0]]))
  quote.value = undefined
  stale.value = false
  error.value = ''
  open.value = true
}
async function requestQuote() {
  if (!selected.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const res = await api<{ quote: Quote }>('quotes', { productId: selected.value.id, cycle: cycle.value, options: options.value })
    quote.value = res.quote
    stale.value = false
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
async function buy() {
  if (!quote.value || stale.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const quoteId = quote.value.id
    const res = await api<{ order: Order }>('orders', { quoteId }, 'purchase-' + quoteId)
    location.assign('/orders#' + res.order.id)
  } catch (err) {
    stale.value = err instanceof Error && ['quote_changed', 'quote_expired'].includes(err.message)
    error.value = message(err)
    busy.value = false
  }
}
onMounted(load)
</script>

<template>
  <div class="row spread"><h1>商城</h1><PillButton variant="ghost" icon="refresh" @click="load">刷新商品</PillButton></div>
  <Card v-if="failure || !catalog">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>
  <Card v-else-if="!catalog.products.length">
    <LoadState state="empty" title="暂无在售商品" description="商品上架后会显示在这里。" action="刷新" @action="load" />
  </Card>
  <div v-else class="commerce-grid">
    <Card v-for="(p, i) in catalog.products" :key="p.id" :entrance="i" class="product">
      <template #title><Icon name="server" module />{{ p.name }}</template>
      <span class="mono secondary">{{ p.sku }}</span>
      <div class="stack">
        <div v-for="(values, key) in p.optionsSchema" :key="key" class="row spread">
          <span class="secondary">{{ key }}</span><span>{{ values.join(' / ') }}</span>
        </div>
        <p v-if="p.purchaseLimit" class="small secondary">每人限购 {{ p.purchaseLimit }} 份</p>
        <hr />
        <div v-for="plan in p.prices" :key="plan.cycle" class="row spread">
          <strong>{{ cycles[plan.cycle] }}</strong>
          <div class="totals">
            <div class="amount">{{ money(plan.amountMinor, plan.currency) }}</div>
            <span class="small secondary">续费 {{ money(plan.renewMinor, plan.currency) }}</span>
          </div>
        </div>
      </div>
      <PillButton :disabled="!p.prices.length || busy" size="large" icon="sliders" @click="configure(p)">选择配置</PillButton>
    </Card>
  </div>
  <Sheet v-model="open" :title="quote ? '确认报价' : '选择配置'">
    <div v-if="selected" class="trade stack">
      <template v-if="!quote">
        <h3>{{ selected.name }}</h3>
        <label v-for="(values, key) in selected.optionsSchema" :key="key" class="stack">
          {{ key }}
          <select v-model="options[key]" :disabled="busy"><option v-for="v in values" :key="v">{{ v }}</option></select>
        </label>
        <Segments v-model="cycle" label="计费周期" :options="selected.prices.map(p => ({ value: p.cycle, label: cycles[p.cycle] }))" />
        <div v-if="price" class="row spread"><span>新购 × 1</span><span class="kpi amount">{{ money(price.amountMinor, price.currency) }}</span></div>
      </template>
      <template v-else>
        <SnapshotInfo :item="quote.snapshot" />
        <p class="small secondary">站点时区 {{ session?.timezone }} · 下单后 30 分钟内有效</p>
      </template>
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton v-if="!quote || stale" :loading="busy" @click="requestQuote">{{ stale ? '重新获取报价' : '获取报价' }}</PillButton>
      <PillButton v-else :loading="busy" icon="order" @click="buy">确认下单</PillButton>
      <PillButton v-if="quote && !stale" variant="secondary" :disabled="busy" @click="quote = undefined; error = ''">修改配置</PillButton>
      <PillButton v-if="error" variant="secondary" :disabled="busy" @click="open = false; load()">返回并刷新商品</PillButton>
    </div>
  </Sheet>
</template>

<style scoped>
.product { grid-template-rows: auto auto 1fr auto }
.totals { text-align: right }
</style>
