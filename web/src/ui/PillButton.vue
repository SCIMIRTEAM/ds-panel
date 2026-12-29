<script setup lang="ts">
import { ref } from 'vue'
import Icon from './Icon.vue'
import type { IconName } from './icons'
import { useVisibleMotion } from './motion'

withDefaults(defineProps<{
  variant?: 'primary' | 'secondary' | 'ghost' | 'danger' | 'outline'
  size?: 'small' | 'normal' | 'large'
  icon?: IconName
  loading?: boolean
  disabled?: boolean
  type?: 'button' | 'submit' | 'reset'
}>(), { variant: 'primary', size: 'normal', type: 'button' })

const root = ref<HTMLElement | null>(null)
const running = useVisibleMotion(root)
</script>

<template>
  <button ref="root" :type="type" class="pill" :class="[variant, size]" :disabled="disabled || loading"
    :aria-busy="loading" :aria-label="loading ? '处理中' : undefined">
    <span class="content" :class="{ pending: loading }">
      <Icon v-if="icon" :name="icon" :size="16" />
      <span><slot /></span>
    </span>
    <span v-if="loading" class="progress" :class="{ running }" aria-hidden="true" />
  </button>
</template>

<style scoped>
.pill {
  position: relative;
  isolation: isolate;
  display: inline-grid;
  place-items: center;
  min-height: var(--touch);
  max-width: 100%;
  border-radius: var(--radius-pill);
  padding: 0 14px;
  font: var(--button);
  color: var(--on-primary);
  background: var(--heading);
  --fill: var(--primary);
}
.pill::before {
  content: "";
  position: absolute;
  inset: 0;
  border-radius: inherit;
  z-index: -1;
  background: var(--fill);
  opacity: var(--press-opacity, 1);
}
.small { padding-inline: 10px }
.large { min-height: 50px }
.secondary { --fill: var(--well); background: var(--surface); color: var(--text-primary) }
.ghost, .outline { --fill: transparent; background: transparent; color: var(--link) }
.outline { color: var(--danger); border: var(--line) solid var(--danger) }
.danger { --fill: var(--danger); color: var(--on-danger) }
.pill:disabled:not([aria-busy="true"]) {
  color: var(--disabled);
  background: var(--disabled-soft);
  --fill: var(--disabled-soft);
  border-color: transparent;
}
.content {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding-block: var(--space-xs);
  min-width: 0;
}
.pending { visibility: hidden }
.progress {
  position: absolute;
  width: 18px;
  height: 18px;
  border: 2px solid;
  border-right-color: transparent;
  border-radius: 50%;
}
.running { animation: spin 1s linear infinite }
@keyframes spin { to { transform: rotate(1turn) } }
@media (hover: hover) and (pointer: fine) {
  .pill:enabled:hover:not(:active)::before { opacity: .94 }
  .secondary:enabled:hover, .ghost:enabled:hover { --fill: var(--brand-soft) }
  .outline:enabled:hover { --fill: var(--danger-soft) }
}
</style>
