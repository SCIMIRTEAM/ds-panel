<script setup lang="ts">
import { paths, type IconName } from './icons'

defineProps<{ name: IconName; size?: number; module?: boolean }>()
</script>

<template>
  <span :class="{ module }" aria-hidden="true">
    <svg :width="module ? 22 : size ?? 20" :height="module ? 22 : size ?? 20"
      viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65"
      stroke-linecap="round" stroke-linejoin="round">
      <path :d="paths[name]" />
    </svg>
  </span>
</template>

<style scoped>
span { display: inline-grid; place-items: center; flex: none }
.module {
  width: 40px;
  height: 40px;
  border-radius: 50%;
  background: var(--surface-subtle);
  color: var(--brand-primary);
}
</style>
