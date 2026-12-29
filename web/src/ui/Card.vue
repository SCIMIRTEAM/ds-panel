<script setup lang="ts">
import { ref } from 'vue'

const entering = ref(!matchMedia('(prefers-reduced-motion: reduce)').matches)
defineProps<{ paper?: boolean; entrance?: number }>()
</script>

<template>
  <section class="card" :class="{ paper, enter: entering && entrance != null && entrance >= 0 && entrance < 4 }"
    @animationend.self="entering = false" @animationcancel.self="entering = false"
    :style="{ animationDelay: entrance != null ? entrance * 32 + 'ms' : undefined }">
    <header v-if="$slots.title || $slots.action" class="row">
      <h2 v-if="$slots.title" class="row"><slot name="title" /></h2>
      <slot name="action" />
    </header>
    <slot />
    <footer v-if="$slots.footer" class="row"><slot name="footer" /></footer>
  </section>
</template>

<style scoped>
.card {
  display: grid;
  align-content: start;
  gap: var(--space-md);
  padding: var(--card-padding);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-card);
  background: var(--surface);
  min-width: 0;
  grid-template-columns: minmax(0, 1fr);
  overflow-wrap: anywhere;
  transition: border-color var(--normal) ease, box-shadow var(--normal) ease;
}
.card > header, .card > footer { justify-content: space-between }
.card > footer { align-self: end }
h2 { gap: 10px }
@media (hover: hover) and (pointer: fine) {
  .card:not(.paper):hover { box-shadow: var(--lift); border-color: var(--border-hover) }
}
.paper {
  --heading: var(--on-paper);
  --focus: var(--on-paper);
  background: radial-gradient(ellipse at top right, var(--paper-highlight), transparent 65%), var(--paper);
  color: var(--on-paper);
  border-color: var(--brand-navy-border);
}
@media (prefers-reduced-motion: no-preference) {
  .enter { animation: arrive 200ms var(--ease) backwards }
}
@keyframes arrive {
  from { opacity: .48; transform: translateY(8px) }
}
</style>
