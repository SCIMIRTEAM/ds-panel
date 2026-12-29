<script setup lang="ts">
import { ref, useId } from 'vue'
import Icon from './Icon.vue'
import type { IconName } from './icons'

defineOptions({ inheritAttrs: false })
defineProps<{
  label: string
  type?: 'text' | 'password' | 'multiline'
  error?: string
  icon?: IconName
}>()
const model = defineModel<string>({ required: true })
const id = useId()
const revealed = ref(false)
const control = ref<HTMLInputElement | HTMLTextAreaElement>()
defineExpose({ focus: () => control.value?.focus() })
</script>

<template>
  <div class="field">
    <label :for="id">{{ label }}</label>
    <div class="well" :class="{ invalid: error }">
      <Icon v-if="icon" class="lead" :name="icon" :size="18" />
      <textarea v-if="type === 'multiline'" :id="id" ref="control" v-model="model" rows="2" v-bind="$attrs"
        :aria-invalid="!!error" :aria-describedby="error ? id + '-error' : undefined" />
      <input v-else :id="id" ref="control" v-model="model" v-bind="$attrs"
        :type="type === 'password' && !revealed ? 'password' : 'text'"
        :aria-invalid="!!error" :aria-describedby="error ? id + '-error' : undefined" />
      <button v-if="type === 'password'" type="button" class="icon-action"
        :aria-label="(revealed ? '隐藏' : '显示') + label" :aria-controls="id"
        @click="revealed = !revealed">
        <Icon :name="revealed ? 'eyeOff' : 'eye'" />
      </button>
    </div>
    <p v-if="error" :id="id + '-error'" role="alert">{{ error }}</p>
  </div>
</template>

<style scoped>
.field { display: grid; grid-template-columns: minmax(0, 1fr); gap: 6px; min-width: 0 }
label { font: var(--label) }
.well {
  display: flex;
  align-items: center;
  position: relative;
  padding-inline: 14px;
  gap: var(--space-sm);
  background: var(--well);
  border-radius: var(--radius-control);
  border: var(--line) solid color-mix(in srgb, var(--field-edge) 36%, var(--border));
  transition: border-color var(--selection) ease, box-shadow var(--selection) ease;
  min-height: 46px;
}
input, textarea { width: 100%; outline: none; padding-block: var(--space-sm); min-height: 44px }
textarea { resize: vertical; min-height: 74px }
::placeholder { color: var(--text-secondary); opacity: 1 }
.lead, button { color: var(--text-secondary) }
button { margin-right: -10px }
.well:has(:disabled) { color: var(--text-muted) }
@media (hover: hover) and (pointer: fine) {
  .well:where(:hover:not(:has(:disabled))) { border-color: var(--field-edge) }
}
.well.invalid { --focus: var(--danger); border-color: var(--danger) }
p { color: var(--danger); font: var(--body-small) }
.well:focus-within {
  border-color: var(--focus);
  box-shadow: var(--rim);
  background: var(--surface);
}
.well:focus-within .lead { color: var(--focus) }
</style>
