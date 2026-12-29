<script setup lang="ts">
import { paths, type IconName } from './icons'

defineProps<{ name: IconName; size?: number; module?: boolean; strokeWidth?: number }>()
</script>

<template>
  <span :class="{ module }" aria-hidden="true">
    <svg :width="module ? 22 : size ?? 20" :height="module ? 22 : size ?? 20"
      viewBox="0 0 24 24" fill="none" stroke="currentColor" :stroke-width="strokeWidth ?? 1.75"
      stroke-linecap="round" stroke-linejoin="round">
      <path :d="paths[name]" />
    </svg>
  </span>
</template>

<style scoped>
span { display: inline-grid; place-items: center; flex: none; vertical-align: middle }
.module {
  width: 40px;
  height: 40px;
  border-radius: 14px;
  background: var(--brand-soft);
  color: var(--brand-primary);
}
</style>
