<script setup lang="ts">
import { ref } from 'vue'
import PillButton from '../ui/PillButton.vue'
import { formatBytes } from './support'

const files = defineModel<File[]>({ required: true })
const input = ref<HTMLInputElement>()

function pick() {
  if (!input.value) return
  files.value = Array.from(input.value.files ?? []).slice(0, 5)
  input.value.value = ''
}
</script>

<template>
  <div class="attachments">
    <div class="row">
      <span>附件</span>
      <span class="form-help">最多 5 个，每个不超过 5 MiB</span>
    </div>
    <div class="row">
      <input ref="input" hidden aria-label="附件" type="file" multiple accept=".png,.jpg,.jpeg,.webp,.pdf,.txt,.log" @change="pick" />
      <PillButton variant="secondary" icon="plus" @click="input?.click()">选择文件</PillButton>
      <span class="form-help" aria-live="polite">{{ files.length ? '已选 ' + files.length + ' 个文件' : '未选择文件' }}</span>
    </div>
    <span v-for="(file, i) in files" :key="i" class="form-help">{{ file.name }}（{{ formatBytes(file.size) }}）</span>
  </div>
</template>

<style scoped>
.attachments { display: grid; gap: var(--field-gap); font: var(--label) }
</style>
