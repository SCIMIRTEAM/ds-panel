<script lang="ts">
export const tabs = [
  { key: 'overview', label: '概览' },
  { key: 'server', label: '服务器' },
  { key: 'shop', label: '商城' },
  { key: 'ticket', label: '工单' },
  { key: 'user', label: '我的' },
] as const
export type Tab = typeof tabs[number]['key']
</script>

<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { spring } from './motion'

const selected = defineModel<Tab>({ required: true })
const props = defineProps<{ unread?: number; backoffice?: boolean }>()
const adminTabs = [
  { key: 'overview', label: '概览', icon: 'overview' },
  { key: 'shop', label: '交易', icon: 'order' },
  { key: 'server', label: '服务', icon: 'server' },
  { key: 'ticket', label: '工单', icon: 'ticket' },
  { key: 'user', label: '更多', icon: 'sliders' },
] as const
const bar = ref<HTMLElement>()
const beam = ref<HTMLElement>()
const entries = () => props.backoffice ? adminTabs : tabs
const index = () => entries().findIndex(tab => tab.key === selected.value)
const light = spring(index(), x => {
  beam.value!.style.transform = 'translateX(' + x * 100 + '%)'
})
let activeIcon: HTMLElement | null = null
const bounce = spring(1, scale => {
  if (activeIcon) activeIcon.style.transform = 'scale(' + scale + ')'
})
const observer = new ResizeObserver(([entry]) => {
  light.jump(index())
  bounce.jump(1)
  document.documentElement.style.setProperty('--nav-height', entry.contentRect.height + 'px')
})

onMounted(() => {
  light.jump(index())
  observer.observe(bar.value!)
})
onUnmounted(() => {
  light.stop()
  bounce.stop()
  observer.disconnect()
  document.documentElement.style.removeProperty('--nav-height')
})
watch(selected, () => {
  bounce.jump(1)
  if (bar.value?.querySelector('button:focus-visible')) {
    light.jump(index())
    return
  }
  light.move(index(), 'spotlight')
  activeIcon = bar.value!.querySelectorAll<HTMLElement>('.symbol')[index()]
  bounce.jump(.86)
  bounce.move(1, 'icon')
})
</script>

<template>
  <nav aria-label="主导航">
    <div ref="bar" class="bar">
      <div ref="beam" class="beam" aria-hidden="true" />
      <button v-for="({ key, label }, i) in entries()" :key="key" type="button"
        :aria-current="key === selected ? 'page' : undefined"
        :aria-label="key === 'ticket' && unread ? label + '，' + unread + ' 条未读' : label"
        @click="selected = key">
        <span class="symbol">
          <Icon :name="backoffice ? adminTabs[i].icon : key" :size="24" />
          <span v-if="key === 'ticket' && unread" aria-hidden="true" class="count">
            {{ unread > 99 ? '99+' : unread }}
          </span>
        </span>
        {{ label }}
      </button>
    </div>
  </nav>
</template>

<style scoped>
nav {
  position: fixed;
  z-index: 10;
  inset: auto 0 0;
  padding-bottom: var(--safe-bottom);
  background: var(--bar-surface);
  backdrop-filter: blur(20px);
  box-shadow: 0 -1px var(--divider);
}
.bar {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  max-width: 680px;
  margin-inline: auto;
  position: relative;
  min-height: 56px;
}
.beam {
  position: absolute;
  width: 20%;
  height: min(100%, 62px);
  pointer-events: none;
}
.beam::before, .beam::after { content: ""; position: absolute }
.beam::before {
  inset: 0 0 auto;
  margin-inline: auto;
  background: var(--brand-primary);
  width: 32px;
  box-shadow: 0 2px 8px var(--beam-start);
  height: 3px;
  border-radius: 0 0 3px 3px;
}
.beam::after {
  --half: 16px;
  inset: 0;
  clip-path: polygon(calc(50% - var(--half)) 0, calc(50% + var(--half)) 0, 98% 100%, 2% 100%);
  background: linear-gradient(var(--beam-start) 0%, var(--beam-mid) 55%, var(--beam-end) 100%);
}
button {
  display: flex;
  flex-direction: column;
  justify-content: center;
  align-items: center;
  gap: 2px;
  padding-block: 6px;
  position: relative;
  color: var(--nav-label);
  font: 400 .6875rem/.875rem var(--sans);
  outline-offset: -3px;
}
.symbol { position: relative; display: flex; color: var(--nav-idle) }
button[aria-current] { color: var(--nav-active); font-weight: 600 }
button[aria-current] .symbol { color: var(--brand-primary) }
.count {
  position: absolute;
  left: 65%;
  top: -5px;
  padding-inline: 4px;
  min-width: 17px;
  border-radius: var(--radius-pill);
  font: 600 .6875rem/max(17px, .875rem) var(--sans);
  font-variant-numeric: tabular-nums;
  box-shadow: 0 0 0 2px var(--surface);
  background: var(--danger);
  color: var(--on-danger);
}
@media (hover: hover) and (pointer: fine) {
  button:hover, button:hover .symbol { color: var(--nav-active) }
}
</style>
