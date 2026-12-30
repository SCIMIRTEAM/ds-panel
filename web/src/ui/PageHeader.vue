<script setup lang="ts">
defineProps<{ title: string; subtitle?: string }>()
</script>

<template>
  <header class="page-header">
    <div class="heading">
      <div>
        <h1>{{ title }}</h1>
        <p v-if="subtitle">{{ subtitle }}</p>
      </div>
      <div v-if="$slots.meta" class="meta row"><slot name="meta" /></div>
    </div>
    <div v-if="$slots.actions" class="actions action-row"><slot name="actions" /></div>
  </header>
</template>

<style scoped>
.heading {
  display: flex;
  flex-wrap: wrap;
  align-self: stretch;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-sm);
}
.heading > * { min-width: 0; max-width: 100% }
.meta { align-self: center; font: var(--body-small); color: var(--text-secondary) }
@media (min-width: 640px) {
  .heading { flex: 1 1 12rem }
  .actions { margin-left: auto; justify-content: flex-end }
}
@media (width < 640px) {
  .meta { font: var(--caption); gap: var(--space-xs) }
}
</style>
