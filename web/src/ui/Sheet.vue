<script setup lang="ts">
import { onBeforeUnmount, ref, useId, watch } from 'vue'
import Icon from './Icon.vue'

defineProps<{ title: string; drawer?: boolean; wide?: boolean }>()
const open = defineModel<boolean>({ required: true })
const id = useId()
const dialog = ref<HTMLDialogElement>()
let trigger: HTMLElement | null = null

function close() {
  dialog.value?.close()
  trigger?.focus({ preventScroll: true })
  trigger = null
}

watch(open, value => {
  if (value) {
    trigger = document.activeElement instanceof HTMLElement ? document.activeElement : null
    dialog.value!.classList.toggle('instant', !!trigger?.matches(':focus-visible'))
    dialog.value!.showModal()
  } else {
    close()
  }
}, { flush: 'post' })
onBeforeUnmount(close)

function trap(event: KeyboardEvent) {
  const items = Array.from(dialog.value!.querySelectorAll<HTMLElement>(
    'button:enabled, a[href], input:enabled:not([type="radio"]), input:checked, textarea:enabled, select:enabled, [tabindex="0"]'
  )).filter(item => item.getClientRects().length > 0)
  const first = items[0]
  const last = items.at(-1)!
  if (event.shiftKey ? document.activeElement === first : document.activeElement === last) {
    event.preventDefault()
    const next = event.shiftKey ? last : first
    next.focus()
  }
}
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" :class="{ drawer, wide }" :aria-label="drawer ? title : undefined" :aria-labelledby="drawer ? undefined : id" @keydown.tab="trap"
      @cancel.prevent="open = false" @click.self="open = false">
      <div class="body">
        <span class="handle" aria-hidden="true" />
        <header>
          <slot name="title"><h2 :id="id">{{ title }}</h2></slot>
          <button class="icon-action" type="button" :aria-label="drawer ? '关闭菜单' : '关闭弹层'" autofocus @click="open = false">
            <Icon name="close" />
          </button>
        </header>
        <slot v-if="open" />
      </div>
    </dialog>
  </Teleport>
</template>

<style scoped>
:global(html:has(dialog[open])) { overflow: hidden }
dialog {
  width: min(100%, 560px);
  max-width: 100%;
  max-height: 92dvh;
  overscroll-behavior: contain;
  padding: 0;
  margin: auto auto 0;
  background: var(--surface);
  color: var(--text-primary);
  border: 1px solid var(--border);
  border-bottom: 0;
  border-radius: var(--radius-sheet) var(--radius-sheet) 0 0;
  box-shadow: var(--raised);
}
dialog.wide { width: min(100%, 1040px) }
dialog::backdrop { background: var(--scrim) }
dialog[open] { animation: slide var(--slow) var(--ease-drawer) }
dialog[open]::backdrop { animation: dim var(--normal) var(--ease) }
.body {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-lg);
  padding: var(--space-xl);
  padding-bottom: max(var(--safe-bottom), 16px);
}
.handle {
  justify-self: center;
  width: 40px;
  height: 4px;
  border-radius: var(--radius-pill);
  background: var(--border);
}
header .icon-action { background: var(--surface-subtle); color: var(--text-secondary) }
header h2 { font: var(--app-bar-title) }
@media (hover: hover) and (pointer: fine) {
  header .icon-action:hover { color: var(--link); background: var(--brand-soft) }
}
header { display: flex; justify-content: space-between; gap: var(--space-sm); align-items: center }
dialog.drawer {
  inset: 0 auto 0 0;
  margin: 0;
  width: min(320px, 90vw);
  height: 100dvh;
  max-height: 100dvh;
  border: 0;
  border-radius: 0 var(--radius-card) var(--radius-card) 0;
  animation-name: reveal;
}
.drawer .body { height: 100%; grid-template-rows: auto minmax(0, 1fr); padding: 0; gap: 0 }
.drawer header { padding: var(--space-sm) var(--space-lg) }
.drawer .handle { display: none }
dialog[open].instant, dialog[open].instant::backdrop { animation: none }
@keyframes reveal { from { transform: translateX(-100%) } }
@keyframes slide { from { transform: translateY(100%) } }
@keyframes dim { from { opacity: 0 } }
@keyframes appear { from { transform: scale(.97); opacity: .72 } }
@media (min-width: 768px) {
  .body { padding: var(--space-xxl) }
  dialog[open] { border-bottom: 1px solid var(--border); margin: auto; border-radius: var(--radius-sheet); animation-name: appear }
  .handle { display: none }
}
</style>
