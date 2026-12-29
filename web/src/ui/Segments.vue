<script setup lang="ts" generic="T extends string">
import { useId } from 'vue'
import Icon from './Icon.vue'
import type { IconName } from './icons'

defineProps<{ label: string; options: readonly { value: T; label: string; icon?: IconName }[] }>()
const selected = defineModel<T>({ required: true })
const name = useId()
</script>

<template>
  <div class="segments" role="radiogroup" :aria-label="label">
    <label v-for="item in options" :key="item.value" data-press>
      <input v-model="selected" type="radio" :name="name" :value="item.value" :aria-label="item.label" />
      <span class="option">
        <Icon v-if="item.icon" :name="item.icon" :size="16" />
        <span class="option-label">{{ item.label }}</span>
      </span>
    </label>
  </div>
</template>

<style scoped>
.segments {
  display: grid;
  grid-auto-columns: minmax(0, 1fr);
  grid-auto-flow: column;
  padding: 3px;
  gap: 2px;
  background: var(--well);
  border-radius: var(--radius-pill);
  max-width: 100%;
}
label { min-width: 0; display: grid; position: relative; cursor: pointer; border-radius: inherit }
input { position: absolute; opacity: 0; margin: 0; inset: 0; width: 100%; height: 100%; cursor: inherit }
.option {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: var(--space-xs);
  min-width: 0;
  min-height: var(--control-height);
  padding: 4px 10px;
  border-radius: inherit;
  color: var(--text-secondary);
  font: var(--label);
  text-align: center;
  pointer-events: none;
}
input:checked + .option { color: var(--on-primary); background: var(--segment); font-weight: 600 }
input:focus-visible + .option { outline: 3px solid var(--focus); outline-offset: 1px }
@media (hover: hover) and (pointer: fine) {
  input:not(:focus-visible) + .option { transition: color var(--selection) ease, background-color var(--selection) ease }
  label:hover input:not(:checked) + .option { background: var(--surface-hover); color: var(--link) }
}
</style>
