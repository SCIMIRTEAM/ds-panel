<script setup lang="ts">
import { computed, ref } from 'vue'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { formatAmount } from '../ui/format'
import { modules, samples } from './samples'
import DotWave from './DotWave.vue'

const props = defineProps<{ missing: boolean }>()
defineEmits<{ navigate: [key: 'server' | 'ticket', expiring?: boolean] }>()
const hidden = ref(false)
const balance = computed(() => formatAmount(props.missing ? undefined : 1280))
const expiring = samples.server.filter(row => row.expiring).length
const wallet = ref(false)
const orders = ref(false)
</script>

<template>
  <div class="overview">
    <Card paper :entrance="0" class="summary">
      <DotWave />
      <div class="facts">
        <div>
          <div class="fact-title">
            账户余额
            <button type="button" class="icon-action" :aria-label="hidden ? '显示余额' : '隐藏余额'"
              @click="hidden = !hidden">
              <Icon :name="hidden ? 'eyeOff' : 'eye'" :size="18" />
            </button>
          </div>
          <div class="number">
            <span v-if="!missing" class="currency">¥</span>{{ hidden ? '••••' : balance }}
          </div>
          <PillButton class="details" data-press="strong" variant="secondary" size="small" @click="wallet = true">
            余额明细
          </PillButton>
        </div>
        <div>
          <div class="fact-title">7 天内到期</div>
          <div class="number">{{ missing ? '—' : expiring }}<span class="unit">台</span></div>
          <button type="button" class="expiring" @click="$emit('navigate', 'server', true)">
            查看实例 <Icon name="arrow" :size="16" />
          </button>
        </div>
      </div>
    </Card>
    <Card v-for="(item, i) in modules" :key="item.key" :entrance="i + 1" class="metric" data-press="card">
      <template #title>
        <Icon :name="item.key" :stroke-width="1.65" module />{{ item.label }}
      </template>
      <template #action>
        <button type="button" class="icon-action" :aria-label="'查看' + item.label"
          @click="item.key === 'order' ? orders = true : $emit('navigate', item.key)">
          <Icon name="right" />
        </button>
      </template>
      <div class="metric-row">
        <div class="kpi">{{ missing ? '—' : samples[item.key].length }}<span>{{ item.unit }}</span></div>
        <StatusBadge v-if="!missing" :status="item.status"
          :prefix="samples[item.key].filter(row => row.status === item.status).length + ' ' + item.unit" />
      </div>
    </Card>
  </div>
  <Sheet v-model="wallet" title="余额明细">
    <div class="line"><span>账户余额（元）</span><span class="amount">{{ balance }}</span></div>
    <hr />
    <div class="line"><span>上期余额（元）</span><span class="amount">{{ formatAmount(null) }}</span></div>
    <p class="secondary">仅展示示例金额。横线表示暂无数据。</p>
  </Sheet>
  <Sheet v-model="orders" title="订单示例">
    <div v-for="order in samples.order" :key="order.label" class="line">
      {{ order.label }}<StatusBadge :status="order.status" />
    </div>
  </Sheet>
</template>

<style scoped>
.overview { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md) }
.summary { grid-column: 1 / -1; position: relative; overflow: hidden }
.facts {
  position: relative;
  display: flex;
  flex-wrap: wrap;
  align-items: start;
  gap: 12px clamp(32px, 5vw, 80px);
  width: fit-content;
  max-width: 100%;
}
.facts > div { min-width: 0 }
.fact-title { display: flex; align-items: center; min-height: 44px; font: var(--body); color: var(--paper-secondary) }
.icon-action:hover { color: var(--on-paper); background: var(--ripple) }
.number {
  display: flex;
  align-items: baseline;
  gap: 6px;
  font: 500 2rem/2.25rem var(--mono);
  margin: 2px 0 var(--space-lg);
}
.unit { font: var(--body-strong) }
.currency { font: 500 1.5rem/1.875rem var(--sans) }
.details { background: var(--on-paper); color: var(--brand-navy); padding-inline: 16px; --fill: var(--on-paper) }
.details:enabled:hover { background: var(--paper-secondary); color: var(--brand-navy) }
.expiring { font: var(--button); display: flex; align-items: center; gap: 6px; min-height: 44px }
.metric { min-height: var(--metric); position: relative }
.metric :deep(header) { flex-wrap: nowrap }
.metric :deep(h2) { gap: 6px }
.metric button { color: var(--text-secondary); justify-items: end }
.metric button::after { content: ""; position: absolute; inset: 0; border-radius: var(--radius-card) }
.metric button:focus-visible { outline: none }
.metric button:focus-visible::after { outline: 3px solid var(--focus); outline-offset: 2px }
.metric-row, .line { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px }
.kpi span { margin-left: 6px; font: var(--body-small); color: var(--text-secondary) }
@media (hover: hover) and (pointer: fine) {
  .metric:hover { border-color: var(--brand-primary) }
  .metric button:hover { color: var(--link); background: transparent }
}
@media (max-width: 767px) {
  .facts { gap: 12px 24px }
  .number { font: var(--kpi) }
  .currency { font: var(--value) }
  .expiring { background: var(--paper); border-radius: var(--radius-pill); padding: 0 8px }
  .metric { grid-template-columns: 1fr }
}
@media (min-width: 768px) {
  .facts { margin: 0 12px 8px }
  .summary { min-height: 184px }
  .overview { grid-template-columns: repeat(3, minmax(0, 1fr)) }
  .metric { grid-row: span 2; grid-template-rows: subgrid }
  .number { font-size: 2.25rem; line-height: 2.625rem }
}
@media (min-width: 1200px) {
  .overview { grid-template-columns: repeat(12, minmax(0, 1fr)) }
  .metric { grid-column: span 4 }
}
</style>
