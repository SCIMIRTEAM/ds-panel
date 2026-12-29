<script setup lang="ts">
import { computed } from 'vue'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import type { Check } from './api'

const props = defineProps<{ checks: Check[] }>()
const labels = {
  pass: ['通过', 'check'],
  warn: ['警告', 'alert'],
  block: ['阻断', 'close'],
} as const

const blocked = computed(() => props.checks.filter(row => row.status === 'block').length)
const warnings = computed(() => props.checks.filter(row => row.status === 'warn').length)
</script>

<template>
  <Card class="checklist">
    <template #title><Icon name="server" module />检测结果</template>
    <template #action><span class="chip">{{ checks.length }} 项</span></template>
    <p role="status" class="summary">
      <strong v-if="blocked">{{ blocked }} 项阻断，请按提示修复后重新检测。</strong>
      <strong v-else-if="warnings">无阻断项，请检查警告。</strong>
      <strong v-else>全部检查通过。</strong>
      <span class="secondary">共 {{ checks.length }} 项 · {{ warnings }} 项警告</span>
    </p>
    <ul>
      <li v-for="item in checks" :key="item.id" :data-check="item.id">
        <span class="mark" :class="item.status" aria-hidden="true">
          <Icon :name="labels[item.status][1]" :size="16" />
        </span>
        <div class="body">
          <div class="head">
            <h3>{{ item.title }}</h3>
            <span :class="['badge', item.status]">{{ labels[item.status][0] }}</span>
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
  grid-template-columns: auto minmax(0, 1fr);
  gap: var(--space-md);
  align-items: start;
  padding: var(--space-md) var(--space-lg);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface);
}
.mark {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: var(--radius-pill);
}
.mark.pass { color: var(--success); background: var(--success-soft) }
.mark.warn { color: var(--warning); background: var(--warning-soft) }
.mark.block { color: var(--danger); background: var(--danger-soft) }
.body { display: grid; gap: 6px; min-width: 0 }
.head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--space-sm) }
h3 { font: var(--body-strong) }
.reason { margin: 0; font: var(--code); color: var(--text-secondary); overflow-wrap: anywhere }
.fix {
  margin: 0;
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-small);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
  font: var(--code);
  color: var(--text-primary);
  overflow-wrap: anywhere;
}
.badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  border-radius: var(--radius-pill);
  font: var(--caption);
  font-weight: 600;
  padding: 4px 10px;
}
.badge.pass { color: var(--success); background: var(--success-soft) }
.badge.warn { color: var(--warning); background: var(--warning-soft) }
.badge.block { color: var(--danger); background: var(--danger-soft) }
@media (max-width: 520px) {
  li { padding: var(--space-md) }
  .mark { width: 28px; height: 28px }
}
</style>
