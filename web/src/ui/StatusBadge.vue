<script lang="ts">
export const statuses = {
  normal: ['正常', 'success', 'check'],
  unpaid: ['待支付', 'warning', 'clock'],
  checking: ['核对中', 'info', 'refresh'],
  suspended: ['已暂停', 'neutral', 'pause'],
  terminated: ['已终止', 'danger', 'close'],
} as const

export type Status = keyof typeof statuses
</script>

<script setup lang="ts">
import Icon from './Icon.vue'
import type { IconName } from './icons'

defineProps<{ status: Status; prefix?: string; label?: string; icon?: IconName }>()
</script>

<template>
  <span class="badge" :style="{
    color: 'var(--' + statuses[status][1] + ')',
    backgroundColor: 'var(--' + statuses[status][1] + '-soft)',
  }">
    <Icon :name="icon ?? statuses[status][2]" :size="14" />
    <span>{{ prefix }}{{ label ?? statuses[status][0] }}</span>
  </span>
</template>

<style scoped>
.badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 5px 10px;
  vertical-align: middle;
  font: var(--caption);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  border-radius: var(--radius-pill);
  width: fit-content;
  max-width: 100%;
  white-space: nowrap;
  flex-shrink: 0;
}
</style>
