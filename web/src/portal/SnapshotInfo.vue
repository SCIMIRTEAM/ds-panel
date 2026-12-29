<script setup lang="ts">
import { cycles, localDate, money, type Snapshot } from './commerce'
defineProps<{ item: Snapshot }>()
</script>

<template>
  <div class="snapshot stack">
    <div class="snap-head">
      <div class="snap-title">
        <span class="eyebrow">商品快照</span>
        <h3>{{ item.name }}</h3>
      </div>
      <span class="chip sku-chip">{{ item.sku }}</span>
    </div>
    <dl class="snap-rows">
      <div class="snap-row">
        <dt>新购 × 1</dt>
        <dd>{{ cycles[item.cycle] }}</dd>
      </div>
      <div v-for="(value, key) in item.options" :key="key" class="snap-row">
        <dt>{{ key }}</dt>
        <dd class="mono">{{ value }}</dd>
      </div>
    </dl>
    <div class="snap-total">
      <span class="secondary">应付</span>
      <span class="kpi amount">{{ money(item.amountMinor, item.currency) }}</span>
    </div>
    <div class="snap-row renew-row">
      <span class="secondary">续费</span>
      <span class="amount">{{ money(item.renewMinor, item.currency) }}</span>
    </div>
    <div class="snap-meta">
      <p>价格修订 {{ item.revision }} · 映射修订 {{ item.mappingRevision }}</p>
      <p>报价有效至 {{ localDate(item.expiresAt) }}</p>
    </div>
  </div>
</template>

<style scoped>
.snapshot {
  gap: var(--space-md);
  padding: var(--space-lg);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
}
.snap-head { display: flex; align-items: flex-start; justify-content: space-between; flex-wrap: wrap; gap: var(--space-sm) }
.snap-title { display: grid; gap: var(--space-xs); min-width: 0 }
.snap-title h3 { overflow-wrap: anywhere }
.sku-chip { background: var(--surface); color: var(--text-secondary); font-family: var(--mono); font-weight: 400 }
.snap-rows { display: grid; gap: var(--space-xs); margin: 0 }
.snap-row { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: var(--space-xs) var(--space-md); font: var(--body-small) }
.snap-row dt, .snap-row > .secondary { color: var(--text-secondary) }
.snap-row dd { margin: 0; font-weight: 600; overflow-wrap: anywhere }
.snap-total {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-sm);
  padding-top: var(--space-md);
  border-top: var(--line) solid var(--divider);
}
.renew-row .amount { font-size: 1rem }
.snap-meta { display: grid; gap: 2px; color: var(--text-muted); font: var(--caption) }
</style>
