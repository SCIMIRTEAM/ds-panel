<script setup lang="ts">
import { computed } from 'vue'
import { siteInfo } from '../site/settings'

// Each row is a five-bit mask, read from left to right.
const glyphs = {
  D: [30, 17, 17, 17, 17, 17, 30],
  S: [15, 16, 16, 14, 1, 1, 30],
  '-': [0, 0, 0, 31, 0, 0, 0],
  P: [30, 17, 17, 30, 16, 16, 16],
  a: [0, 0, 14, 1, 15, 17, 15],
  n: [0, 0, 22, 25, 17, 17, 17],
  e: [0, 0, 14, 17, 31, 16, 15],
  l: [12, 4, 4, 4, 4, 4, 14],
}
const defaultName = 'DS-Panel'
const name = computed(() => siteInfo.value.name || defaultName)
const dots = Array.from(defaultName).flatMap((letter, i) =>
  glyphs[letter as keyof typeof glyphs].flatMap((row, y) =>
    [0, 1, 2, 3, 4].filter(x => row & (16 >> x)).map(x => ({
      x: 2 + (i * 6 + x) * 4, y: 2 + y * 4,
    }))))
const width = defaultName.length * 24 + 10
</script>

<template>
  <svg v-if="name === defaultName" role="img" :aria-label="defaultName" :viewBox="'0 0 ' + width + ' 28'" width="164" fill="currentColor">
    <circle v-for="(dot, i) in dots" :key="i" :cx="dot.x" :cy="dot.y" r="1.7" />
    <circle :cx="width - 4" cy="23" r="4" fill="var(--mark-accent, var(--brand-primary))" />
  </svg>
  <span v-else class="wordmark-text" role="img" :aria-label="name">{{ name }}</span>
</template>

<style scoped>
svg { flex: 0 1 auto; min-width: 0; color: var(--heading); max-width: 100%; height: auto }
.wordmark-text {
  min-width: 0;
  max-width: 100%;
  color: var(--heading);
  font: var(--app-bar-title);
  font-size: 1.125rem;
  overflow-wrap: anywhere;
}
</style>
