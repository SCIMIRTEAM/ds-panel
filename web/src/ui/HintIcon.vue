<script setup lang="ts">
import { onBeforeUnmount, ref, useId } from 'vue'
import Icon from './Icon.vue'

withDefaults(defineProps<{ text: string; label?: string }>(), { label: '说明' })

const id = useId()
const button = ref<HTMLButtonElement>()
const tip = ref<HTMLElement>()
let hideTimer: number | undefined

function position() {
  const anchor = button.value!.getBoundingClientRect()
  const el = tip.value!
  const viewport = window.visualViewport
  const gutter = 8
  const left = (viewport?.offsetLeft ?? 0) + gutter
  const top = (viewport?.offsetTop ?? 0) + gutter
  const width = (viewport?.width ?? document.documentElement.clientWidth) - 2 * gutter
  const height = (viewport?.height ?? document.documentElement.clientHeight) - 2 * gutter
  const above = anchor.top - gutter - top
  const below = top + height - anchor.bottom - gutter
  el.style.maxWidth = `min(20rem, ${width}px)`
  el.style.maxHeight = Math.min(height, Math.max(above, below)) + 'px'
  const box = el.getBoundingClientRect()
  const x = anchor.left + (anchor.width - box.width) / 2
  const y = above >= box.height ? anchor.top - gutter - box.height : anchor.bottom + gutter
  el.style.left = Math.max(left, Math.min(x, left + width - box.width)) + 'px'
  el.style.top = Math.max(top, Math.min(y, top + height - box.height)) + 'px'
}

// A native popover stays above clipping containers and dialogs, and handles Esc and outside clicks.
function show() {
  clearTimeout(hideTimer)
  if (tip.value?.matches(':popover-open')) return
  tip.value!.showPopover()
  position()
  window.addEventListener('scroll', position, true)
  window.addEventListener('resize', position)
  window.visualViewport?.addEventListener('resize', position)
  window.visualViewport?.addEventListener('scroll', position)
}

function cleanup() {
  clearTimeout(hideTimer)
  window.removeEventListener('scroll', position, true)
  window.removeEventListener('resize', position)
  window.visualViewport?.removeEventListener('resize', position)
  window.visualViewport?.removeEventListener('scroll', position)
}

function hide() {
  tip.value?.hidePopover()
}

function leave(event: PointerEvent) {
  if (event.pointerType !== 'touch' && !button.value?.matches(':focus')) {
    // Allow the pointer to cross the gap to the tooltip.
    hideTimer = window.setTimeout(hide, 150)
  }
}

onBeforeUnmount(cleanup)
</script>

<template>
  <span class="hint-icon" @pointerenter="$event.pointerType !== 'touch' && show()" @pointerleave="leave">
    <button ref="button" type="button" :aria-label="label" :aria-describedby="id"
      @focus="show" @blur="hide" @click.stop="show">
      <Icon name="info" :size="16" />
    </button>
    <span :id="id" ref="tip" class="tooltip" role="tooltip" popover="auto"
      @beforetoggle="$event.newState === 'closed' && cleanup()">{{ text }}</span>
  </span>
</template>

<style scoped>
.hint-icon { display: inline-flex; flex: none; vertical-align: middle }
button {
  display: inline-grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: var(--radius-pill);
  color: var(--text-secondary);
}
button:is(:hover, :focus-visible) { color: var(--link); background: var(--brand-soft) }
@media (pointer: coarse) {
  button { width: var(--touch); height: var(--touch) }
}
.tooltip {
  position: fixed;
  inset: auto;
  margin: 0;
  width: max-content;
  padding: var(--space-sm) var(--space-md);
  border: 0;
  border-radius: var(--radius-module);
  box-shadow: var(--raised);
  background: var(--text-primary);
  color: var(--background);
  font: var(--body-small);
  text-align: left;
  white-space: normal;
  overflow-wrap: anywhere;
}
</style>
