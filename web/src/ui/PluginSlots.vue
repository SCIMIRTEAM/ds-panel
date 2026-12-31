<script setup lang="ts">
import { computed } from 'vue'
import { slots, type SlotName } from '../themes/appearance'
import Icon from './Icon.vue'
import Card from './Card.vue'
import PillButton from './PillButton.vue'
import StatusBadge from './StatusBadge.vue'

const props = defineProps<{ name: SlotName }>()
const items = computed(() => slots.value.filter(s => s.slot === props.name))
const destinations = ['/home', '/shop', '/orders', '/services', '/tickets', '/wallet', '/account']
const isHome = computed(() => props.name.startsWith('home.'))
const isGrid = computed(() => props.name === 'portal.dashboard.cards' || props.name === 'home.access.footer')
function perform(action?: string) {
  if (action === 'refresh') location.reload()
  if (action === 'scroll-top') window.scrollTo(0, 0)
}
</script>

<template>
  <aside v-if="items.length" :class="isGrid ? 'dashboard-slots' : 'stack'" aria-label="插件提供的内容">
    <template v-for="(s, i) in items" :key="s.pluginId + i">
      <Card v-if="s.view === 'card' || s.view === 'metric'">
        <template #title><Icon v-if="isGrid" module name="plug" />{{ s.label }}</template>
        <span :class="{ metric: s.view === 'metric' }">{{ s.value }}</span>
      </Card>
      <StatusBadge v-else-if="s.view === 'badge'" status="checking" :label="s.label" />
      <a v-else-if="!isHome && s.view === 'link' && s.href && destinations.includes(s.href)" :href="s.href">{{ s.label }}</a>
      <PillButton v-else-if="s.view === 'action' && ['refresh', 'scroll-top'].includes(s.action ?? '')"
        variant="secondary" @click="perform(s.action)">{{ s.label }}</PillButton>
    </template>
  </aside>
</template>

<style scoped>
aside { justify-items: start }
.dashboard-slots { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(240px, 100%), 1fr)); gap: var(--grid-gap); align-items: center }
.dashboard-slots > * { min-width: 0 }
.dashboard-slots :deep(.card) { align-self: stretch }
aside :deep(.card) { width: 100% }
.metric { text-align: right; font: var(--kpi); font-variant-numeric: tabular-nums }
</style>
