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
  <Card>
    <template #title><Icon name="server" module />检测结果</template>
    <p role="status" class="summary">
      <strong v-if="blocked">{{ blocked }} 项阻断，请按提示修复后重新检测。</strong>
      <strong v-else-if="warnings">无阻断项，请检查警告。</strong>
      <strong v-else>全部检查通过。</strong>
      <span class="secondary">共 {{ checks.length }} 项 · {{ warnings }} 项警告</span>
    </p>
    <ul>
      <li v-for="item in checks" :key="item.id" :data-check="item.id">
        <div class="row">
          <h3>{{ item.title }}</h3>
          <span :class="['badge', item.status]">
            {{ labels[item.status][0] }}
            <Icon :name="labels[item.status][1]" :size="14" />
          </span>
        </div>
        <p class="secondary">{{ item.reason }}</p>
        <p v-if="item.fix" class="fix">{{ item.fix }}</p>
      </li>
    </ul>
  </Card>
</template>

<style scoped>
.summary, .row { display: flex; flex-wrap: wrap; gap: var(--space-sm); justify-content: space-between }
.summary { padding-bottom: var(--space-xs) }
ul { list-style: none; margin: 0; padding: 0 }
li { padding-block: var(--space-md); border-top: var(--line) solid var(--divider) }
li:last-child { padding-bottom: 0 }
h3 { font: var(--body-strong) }
p.secondary { margin-top: var(--space-xs); font: var(--body-small) }
.fix { margin-top: var(--space-sm); font: var(--body) }
.badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  border-radius: var(--radius-pill);
  font: var(--caption);
  font-weight: 600;
  padding: 4px 9px;
}
.badge::before {
  content: "";
  background: currentColor;
  width: var(--dot);
  height: var(--dot);
  border-radius: 50%;
}
.pass { color: var(--success); background: var(--success-soft) }
.warn { color: var(--warning); background: var(--warning-soft) }
.block { color: var(--danger); background: var(--danger-soft) }
</style>
