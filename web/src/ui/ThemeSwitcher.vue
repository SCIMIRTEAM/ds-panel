<script setup lang="ts">
import { mode, modes } from '../themes/mode'
import Segments from './Segments.vue'
</script>

<template>
  <Segments v-model="mode" class="themes" label="外观模式" :options="modes" />
</template>

<style scoped>
.themes {
  --control-height: 32px;
  flex: none;
  width: max-content;
}
.themes :deep(.option) { gap: 6px; padding-inline: 12px }
.themes :deep(input:checked + .option) {
  color: var(--link);
  background: var(--surface);
  box-shadow: 0 1px 4px var(--shadow);
}
@media (max-width: 767px) {
  .themes { --control-height: var(--touch) }
  .themes :deep(.option) { min-width: var(--touch); padding: 0 }
  .themes :deep(.option-label) { display: none }
}
</style>
