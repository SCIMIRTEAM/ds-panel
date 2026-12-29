<script setup lang="ts">
import { ref, useId } from 'vue'
import Icon from './Icon.vue'

defineOptions({ inheritAttrs: false })
defineProps<{
  label: string
  type?: 'text' | 'password' | 'multiline'
  error?: string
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
.field { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-xs) }
label { font: var(--label) }
.well {
  display: flex;
  align-items: center;
  position: relative;
  padding-inline: var(--space-md) var(--space-xs);
  background: var(--well);
  border-radius: var(--radius-control);
  border: var(--line) solid var(--field-edge);
  min-height: 46px;
}
input, textarea { width: 100%; outline: none; padding-block: var(--space-sm); min-height: 44px }
textarea { resize: vertical; min-height: 74px }
::placeholder { color: var(--text-secondary); opacity: 1 }
button { color: var(--text-secondary) }
.invalid { border-color: var(--danger) }
p { color: var(--danger); font: var(--body-small) }
.well:focus-within { border-color: var(--focus) }
.well:focus-within::after {
  content: "";
  pointer-events: none;
  position: absolute;
  inset: -2px;
  border: 2px solid var(--focus);
  border-radius: inherit;
  animation: focus 200ms var(--ease) 60ms backwards;
}
@keyframes focus { from { transform: scale(.97); opacity: .72 } }
</style>
