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

defineProps<{ status: Status; prefix?: string; label?: string }>()
</script>

<template>
  <span class="badge" :style="{
    color: 'var(--' + statuses[status][1] + ')',
    backgroundColor: 'var(--' + statuses[status][1] + '-soft)',
  }">
    <span>{{ prefix }}{{ label ?? statuses[status][0] }}</span>
    <Icon :name="statuses[status][2]" :size="14" />
  </span>
</template>

<style scoped>
.badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 9px;
  font: var(--caption);
  font-weight: 600;
  border-radius: var(--radius-pill);
  width: fit-content;
  max-width: 100%;
}
.badge::before {
  content: "";
  width: var(--dot);
  height: var(--dot);
  border-radius: 50%;
  background: currentColor;
  flex: none;
}
</style>
