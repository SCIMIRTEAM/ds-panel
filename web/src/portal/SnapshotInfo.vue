<script setup lang="ts">
import { cycles, localDate, money, type Snapshot } from './commerce'
defineProps<{ item: Snapshot }>()
</script>

<template>
  <div class="stack">
    <div class="row spread"><h3>{{ item.name }}</h3><span class="mono">{{ item.sku }}</span></div>
    <div class="row spread"><span>新购 × 1</span><strong>{{ cycles[item.cycle] }}</strong></div>
    <div v-for="(value, key) in item.options" :key="key" class="row spread">
      <span class="secondary">{{ key }}</span><strong>{{ value }}</strong>
    </div>
    <hr />
    <div class="row spread"><span>应付</span><span class="kpi amount">{{ money(item.amountMinor, item.currency) }}</span></div>
    <div class="row spread"><span>续费</span><span class="amount">{{ money(item.renewMinor, item.currency) }}</span></div>
    <p class="small secondary">价格修订 {{ item.revision }} · 映射修订 {{ item.mappingRevision }}</p>
    <p class="small secondary">报价有效至 {{ localDate(item.expiresAt) }}</p>
  </div>
</template>
