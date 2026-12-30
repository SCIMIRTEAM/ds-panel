<script setup lang="ts">
import { computed } from 'vue'
import Card from '../ui/Card.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Icon from '../ui/Icon.vue'
import type { Check } from './api'

const props = defineProps<{ checks: Check[] }>()
const labels = {
  pass: ['通过', 'normal', 'check'],
  warn: ['警告', 'unpaid', 'alert'],
  block: ['阻断', 'terminated', 'close'],
} as const

const blocked = computed(() => props.checks.filter(row => row.status === 'block').length)
const warnings = computed(() => props.checks.filter(row => row.status === 'warn').length)
</script>

<template>
  <Card class="checklist">
    <template #title><Icon name="server" module />检测结果</template>
    <template #action><span class="form-help">{{ checks.length }} 项</span></template>
    <p role="status" class="summary">
      <strong v-if="blocked">{{ blocked }} 项阻断，请修复后重新检测。</strong>
      <strong v-else-if="warnings">请检查 {{ warnings }} 项警告。</strong>
      <strong v-else>全部检查通过。</strong>
      <span v-if="blocked && warnings" class="secondary">{{ warnings }} 项警告</span>
    </p>
    <ul>
      <li v-for="item in checks" :key="item.id" :data-check="item.id">
        <div class="body">
          <div class="head">
            <h3>{{ item.title }}</h3>
            <StatusBadge :status="labels[item.status][1]" :icon="labels[item.status][2]" :label="labels[item.status][0]" />
          </div>
          <p class="reason">{{ item.reason }}</p>
          <p v-if="item.fix" class="fix">{{ item.fix }}</p>
        </div>
      </li>
    </ul>
  </Card>
</template>

<style scoped>
.summary { display: flex; flex-wrap: wrap; gap: var(--space-sm); justify-content: space-between; margin: 0 }
.summary strong { font: var(--body-strong) }
ul { list-style: none; margin: 0; padding: 0; display: grid; gap: var(--space-sm) }
li {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-md);
  align-items: start;
  padding: var(--space-md) var(--space-lg);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface);
}
.body { display: grid; gap: 6px; min-width: 0 }
.head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--space-sm) }
h3 { font: var(--body-strong) }
.reason { margin: 0; font: var(--caption); color: var(--text-secondary); overflow-wrap: anywhere }
.fix {
  margin: 0;
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-module);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
  font: var(--caption);
  color: var(--text-primary);
  overflow-wrap: anywhere;
}
</style>
