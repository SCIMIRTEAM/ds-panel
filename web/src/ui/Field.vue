<script setup lang="ts">
import { ref, useId } from 'vue'
import PasswordRules from './PasswordRules.vue'
import Icon from './Icon.vue'
import type { IconName } from './icons'

defineOptions({ inheritAttrs: false })
defineProps<{
  label: string
  type?: 'text' | 'password' | 'multiline'
  error?: string
  passwordRules?: boolean
  icon?: IconName
}>()
const model = defineModel<string>({ required: true })
const id = useId()
function description(error?: string, rules?: boolean) {
  return [rules && id + '-rules', error && id + '-error'].filter(Boolean).join(' ') || undefined
}
const revealed = ref(false)
const control = ref<HTMLInputElement | HTMLTextAreaElement>()
defineExpose({ focus: () => control.value?.focus() })
</script>

<template>
  <div class="field">
    <label :for="id">{{ label }}</label>
    <div class="well" :class="{ invalid: error }">
      <Icon v-if="icon" class="lead" :name="icon" />
      <textarea v-if="type === 'multiline'" :id="id" ref="control" v-model="model" rows="2" v-bind="$attrs"
        :aria-invalid="!!error" :aria-describedby="description(error, passwordRules)" />
      <input v-else :id="id" ref="control" v-model="model" v-bind="$attrs"
        :type="type === 'password' && !revealed ? 'password' : 'text'"
        :aria-invalid="!!error" :aria-describedby="description(error, passwordRules)" />
      <button v-if="type === 'password'" type="button" class="icon-action"
        :aria-label="(revealed ? '隐藏' : '显示') + label" :aria-controls="id"
        @click="revealed = !revealed">
        <Icon :name="revealed ? 'eyeOff' : 'eye'" />
      </button>
    </div>
    <PasswordRules v-if="passwordRules" :id="id + '-rules'" :password="model" />
    <p v-if="error" :id="id + '-error'" role="alert">{{ error }}</p>
  </div>
</template>

<style scoped>
.field { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--field-gap); min-width: 0 }
label { font: var(--label) }
.well {
  display: flex;
  align-items: center;
  position: relative;
  padding-inline: var(--field-padding);
  gap: var(--space-sm);
  background: var(--well);
  border-radius: var(--radius-control);
  border: var(--line) solid var(--field-border);
  transition: border-color var(--selection) ease, box-shadow var(--selection) ease;
  min-height: var(--control-height);
}
input, textarea { width: 100%; outline: none; padding-block: var(--space-sm) }
input { min-height: calc(var(--control-height) - 2 * var(--line)) }
textarea { resize: vertical; min-height: 74px }
::placeholder { color: var(--text-secondary); opacity: 1 }
.lead, button { color: var(--text-secondary) }
button.icon-action { min-height: var(--control-height); margin-block: calc(-1 * var(--line)); margin-right: -10px }
.well:has(:disabled) { color: var(--text-muted) }
@media (hover: hover) and (pointer: fine) {
  .well:where(:hover:not(:has(:disabled))) { border-color: var(--field-edge) }
}
.well.invalid { --focus: var(--danger); border-color: var(--danger) }
[role="alert"] { color: var(--danger); font: var(--body-small) }
.well:focus-within {
  border-color: var(--focus);
  box-shadow: var(--rim);
  background: var(--surface);
}
.well:focus-within .lead { color: var(--focus) }
</style>
