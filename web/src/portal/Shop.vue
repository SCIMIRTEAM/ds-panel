<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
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
const query = ref('')
const cycleFilter = ref('')
const filtered = computed(() => {
  const items = catalog.value?.products ?? []
  const q = query.value.trim().toLowerCase()
  return items.filter(p => {
    if (q && !p.name.toLowerCase().includes(q) && !p.sku.toLowerCase().includes(q) && !p.group?.toLowerCase().includes(q)) return false
    if (cycleFilter.value && !p.prices.some(plan => plan.cycle === cycleFilter.value)) return false
    return true
  })
})
function leadPrice(product: Product) { return product.prices[0] }
function specEntries(product: Product) { return Object.entries(product.optionsSchema) }
function specTiles(product: Product) {
  const s = product.specs
  if (!s) return []
  return [
    { label: 'CPU', value: s.cpu ? `${s.cpu} 核` : '—' },
    { label: '内存', value: s.memoryMB ? (s.memoryMB >= 1024 ? `${Math.round(s.memoryMB / 102.4) / 10} 吉字节` : `${s.memoryMB} 兆字节`) : '—' },
    { label: '系统盘', value: s.diskGB ? `${s.diskGB} 吉字节` : '—' },
    { label: '带宽', value: s.bandwidthMbps ? `${s.bandwidthMbps} 兆` : '—' },
    { label: 'IP 数量', value: s.ipCount ? `${s.ipCount} 个` : '—' },
  ]
}
function stockText(product: Product) { return product.soldOut ? '已售罄' : '现货可购' }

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
  <div class="page stack shop-page">
    <PageHeader title="商城">
      <template v-if="catalog" #meta>{{ catalog.products.length }} 款在售</template>
      <template #actions>
        <PillButton variant="ghost" icon="refresh" @click="load">刷新商品</PillButton>
      </template>
    </PageHeader>

    <form class="filter-bar shop-filters" @submit.prevent>
      <Field v-model="query" label="搜索商品" icon="search" placeholder="商品名称或 SKU" />
      <label>计费周期
        <select v-model="cycleFilter">
          <option value="">全部周期</option>
          <option v-for="(label, key) in cycles" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
    </form>

    <Card v-if="failure || !catalog">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>
    <Card v-else-if="!catalog.products.length">
      <LoadState state="empty" title="暂无在售商品" action="刷新" @action="load" />
    </Card>
    <Card v-else-if="!filtered.length">
      <LoadState state="empty" title="暂无匹配商品" action="清除筛选" @action="query = ''; cycleFilter = ''" />
    </Card>
    <div v-else class="card-grid portal-grid product-grid">
      <Card v-for="(p, i) in filtered" :key="p.id" :entrance="i" class="product">
        <template #title><Icon name="server" module />{{ p.name }}</template>
        <div class="product-body stack">
          <div class="sku-line row spread">
            <div class="row sku-chips"><span v-if="p.group" class="chip">{{ p.group }}</span><span class="chip sku-chip">{{ p.sku }}</span></div>
            <span class="stock-tag" :class="{ sold: p.soldOut }">{{ stockText(p) }}</span>
          </div>
          <div v-if="p.specs" class="spec-tiles">
            <div v-for="tile in specTiles(p)" :key="tile.label" class="spec-tile">
              <span>{{ tile.label }}</span><strong>{{ tile.value }}</strong>
            </div>
          </div>
          <div v-if="specEntries(p).length" class="spec-chips">
            <span v-for="([key, values]) in specEntries(p)" :key="key" class="spec-chip">
              <span class="spec-key">{{ key }}</span>
              <strong>{{ values.join(' / ') }}</strong>
            </span>
          </div>
          <div v-else-if="!p.specs" class="spec-chips"><span class="chip">标准配置</span></div>

          <div v-if="leadPrice(p)" class="price-panel">
            <div class="price-top row spread">
              <span class="section-label">{{ cycles[leadPrice(p)!.cycle] }}起</span>
              <span class="secondary small">最低周期价</span>
            </div>
            <strong class="price-value">{{ money(leadPrice(p)!.amountMinor, leadPrice(p)!.currency) }}</strong>
            <div class="cycle-plans">
              <div v-for="plan in p.prices" :key="plan.cycle" class="cycle-plan">
                <span class="cycle-name">{{ cycles[plan.cycle] }}</span>
                <strong class="mono">{{ money(plan.amountMinor, plan.currency) }}</strong>
                <small>续费 {{ money(plan.renewMinor, plan.currency) }}</small>
              </div>
            </div>
          </div>
          <p v-else class="small secondary">暂未配置价格</p>
          <p v-if="p.purchaseLimit" class="small limit-note">每人限购 {{ p.purchaseLimit }} 份</p>
        </div>

        <template #footer>
          <PillButton class="buy-cta" :disabled="p.soldOut || !p.prices.length || busy" icon="sliders" @click="configure(p)">{{ p.soldOut ? '售罄' : '选择配置' }}</PillButton>
        </template>
      </Card>
    </div>
  </div>

  <Sheet v-model="open" :title="quote ? '确认报价' : '选择配置'">
    <div v-if="selected" class="trade stack config-sheet">
      <template v-if="!quote">
        <div class="sheet-product row spread">
          <h3>{{ selected.name }}</h3>
          <span class="mono small secondary">{{ selected.sku }}</span>
        </div>
        <div v-if="specEntries(selected).length" class="form-grid">
          <label v-for="(values, key) in selected.optionsSchema" :key="key">
            {{ key }}
            <select v-model="options[key]" :disabled="busy"><option v-for="v in values" :key="v">{{ v }}</option></select>
          </label>
        </div>
        <div class="cycle-segments">
          <span>计费周期</span>
          <Segments v-model="cycle" label="计费周期" :options="selected.prices.map(p => ({ value: p.cycle, label: cycles[p.cycle] }))" />
        </div>
        <div v-if="price" class="price-summary row spread">
          <span>新购 × 1</span>
          <span class="kpi amount">{{ money(price.amountMinor, price.currency) }}</span>
        </div>
      </template>
      <template v-else>
        <SnapshotInfo :item="quote.snapshot" />
        <p class="form-help">请在下单后 30 分钟内付款（{{ session?.timezone }}）。</p>
      </template>
      <p v-if="error" role="alert" class="error-box">{{ error }}</p>
      <div class="form-actions">
        <PillButton v-if="error" variant="secondary" :disabled="busy" @click="open = false; load()">返回并刷新商品</PillButton>
        <PillButton v-if="quote && !stale" variant="secondary" :disabled="busy" @click="quote = undefined; error = ''">修改配置</PillButton>
        <PillButton v-if="!quote || stale" :loading="busy" :disabled="!selected.prices.length" icon="receipt" @click="requestQuote">{{ stale ? '重新获取报价' : '获取报价' }}</PillButton>
        <PillButton v-else :loading="busy" icon="order" @click="buy">确认下单</PillButton>
      </div>
    </div>
  </Sheet>
</template>

<style scoped>
@media (min-width: 640px) {
  .shop-filters { grid-template-columns: repeat(2, minmax(0, 1fr)) }
}
.product { grid-template-rows: auto minmax(0, 1fr) auto; align-content: stretch }
.sku-chip { background: var(--surface-subtle); color: var(--text-secondary); font-family: var(--mono); font-weight: 400 }
.product-body { gap: var(--space-lg) }
.spec-chips { display: flex; flex-wrap: wrap; gap: var(--space-xs); min-width: 0 }
.spec-chip {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  max-width: 100%;
  padding: 5px 10px;
  border-radius: var(--radius-pill);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
  font: var(--caption);
  color: var(--text-primary);
}
.spec-key { color: var(--text-secondary); font-weight: 500 }
.spec-chip strong { font-family: var(--mono); font-weight: 600; overflow-wrap: anywhere }
.price-panel {
  display: grid;
  gap: var(--space-xs);
  padding: var(--space-lg);
  border-radius: var(--radius-control);
  background: linear-gradient(135deg, var(--brand-soft), var(--surface-subtle));
  border: var(--line) solid var(--border);
}
.price-top .secondary { text-align: right }
.price-value {
  font: 600 1.75rem/1.25 var(--mono);
  font-variant-numeric: tabular-nums;
  color: var(--heading);
  letter-spacing: -.02em;
  overflow-wrap: anywhere;
}
.stock-tag { flex: none; padding: 3px 10px; border-radius: var(--radius-pill); background: var(--brand-soft); color: var(--brand-primary); font: var(--caption); font-weight: 600 }
.stock-tag.sold { background: var(--surface-subtle); color: var(--text-secondary) }
.sku-line { align-items: center; gap: var(--space-xs) }
.sku-chips { flex-wrap: wrap; gap: 4px; min-width: 0 }
.spec-tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 6.5rem), 1fr)); gap: var(--space-xs) }
.spec-tile { display: flex; flex-direction: column; gap: 2px; min-width: 0; padding: 8px 10px; border: var(--line) solid var(--border); border-radius: var(--radius-control); background: var(--surface-subtle) }
.spec-tile span { font: var(--caption); color: var(--text-secondary) }
.spec-tile strong { font: var(--body-small); color: var(--heading); overflow-wrap: anywhere }
.cycle-plans { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 7.5rem), 1fr)); gap: var(--space-xs); margin-top: var(--space-sm); padding-top: var(--space-sm); border-top: var(--line) solid var(--divider) }
.cycle-plan { display: flex; flex-direction: column; gap: 3px; min-width: 0; padding: 8px; border-radius: var(--radius-control); background: var(--surface); border: var(--line) solid var(--border) }
.cycle-name { font: var(--caption); color: var(--text-secondary) }
.cycle-plan strong { font: var(--body-strong); overflow-wrap: anywhere }
.cycle-plan small { font: var(--caption); color: var(--text-secondary); overflow-wrap: anywhere }
.limit-note { color: var(--text-secondary) }
.buy-cta { width: 100% }
.config-sheet { min-width: 0 }
.sheet-product { align-items: baseline }
.cycle-segments { display: grid; gap: var(--field-gap); font: var(--label) }
.cycle-segments :deep(.segments) { width: 100% }
.price-summary {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
}
.error-box { padding: var(--space-md); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
@media (max-width: 640px) {
  .price-value { font-size: 1.5rem }
}
</style>
