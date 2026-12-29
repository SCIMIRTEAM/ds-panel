<script setup lang="ts">
import { computed } from 'vue'
import { slots, type SlotName } from '../themes/appearance'
import Card from './Card.vue'
import PillButton from './PillButton.vue'
import StatusBadge from './StatusBadge.vue'

const props = defineProps<{ name: SlotName }>()
const items = computed(() => slots.value.filter(s => s.slot === props.name))
const destinations = ['/home', '/shop', '/orders', '/services', '/tickets', '/wallet', '/account']
function perform(action?: string) {
  if (action === 'refresh') location.reload()
  if (action === 'scroll-top') window.scrollTo(0, 0)
}
</script>

<template>
  <aside v-if="items.length" class="stack" aria-label="插件提供的内容">
    <template v-for="(s, i) in items" :key="s.pluginId + i">
      <Card v-if="s.view === 'card' || s.view === 'metric'">
        <template #title>{{ s.label }}</template>
        <span :class="{ metric: s.view === 'metric' }">{{ s.value }}</span>
      </Card>
      <StatusBadge v-else-if="s.view === 'badge'" status="checking" :label="s.label" />
      <a v-else-if="s.view === 'link' && s.href && destinations.includes(s.href)" :href="s.href">{{ s.label }}</a>
      <PillButton v-else-if="s.view === 'action' && ['refresh', 'scroll-top'].includes(s.action ?? '')"
        variant="secondary" @click="perform(s.action)">{{ s.label }}</PillButton>
    </template>
  </aside>
</template>

<style scoped>
aside { justify-items: start }
aside :deep(.card) { width: 100% }
.metric { text-align: right; font: var(--kpi); font-variant-numeric: tabular-nums }
</style>
