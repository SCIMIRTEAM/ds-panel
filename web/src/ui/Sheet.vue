<script setup lang="ts">
import { onBeforeUnmount, ref, useId, watch } from 'vue'
import Icon from './Icon.vue'

defineProps<{ title: string }>()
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
    <dialog ref="dialog" :aria-labelledby="id" @keydown.tab="trap"
      @cancel.prevent="open = false" @click.self="open = false">
      <div class="body">
        <span class="handle" aria-hidden="true" />
        <header>
          <h2 :id="id">{{ title }}</h2>
          <button class="icon-action" type="button" aria-label="关闭弹层" autofocus @click="open = false">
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
  border: 0;
  border-radius: var(--radius-sheet) var(--radius-sheet) 0 0;
  box-shadow: var(--raised);
}
dialog::backdrop { background: var(--scrim) }
dialog[open] { animation: slide var(--slow) var(--ease) }
dialog[open]::backdrop { animation: dim var(--normal) var(--ease) }
.body {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 14px;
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
header { display: flex; justify-content: space-between; gap: var(--space-sm); align-items: center }
@keyframes slide { from { transform: translateY(100%) } }
@keyframes dim { from { opacity: 0 } }
@keyframes appear { from { transform: scale(.97); opacity: .72 } }
@media (min-width: 768px) {
  dialog[open] { margin: auto; border-radius: var(--radius-sheet); animation-name: appear }
  .handle { display: none }
}
</style>
