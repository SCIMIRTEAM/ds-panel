<script setup lang="ts">
// A static point mesh, drawn in one SVG path per row. No animation loop.
const rows = Array.from({ length: 38 }, (_, i) => {
  const t = i / 37
  let path = ''
  for (let x = 0; x <= 760; x += 7) {
    const u = x / 760
    const y = 110 + (t - .5) * (80 + 48 * Math.sin(9 * u + 3)) +
      (18 + 65 * u) * Math.sin(8.4 * u + t * 3.1 - .4) +
      24 * Math.sin(15 * u - t * 2)
    path += 'M' + x + ' ' + y.toFixed(1) + 'h.01'
  }
  return { path, width: 1.35 + 1.6 * t, opacity: .34 + .65 * t }
})
</script>

<template>
  <svg viewBox="0 0 756 210" preserveAspectRatio="none" fill="none" stroke-linecap="round" aria-hidden="true">
    <path v-for="(row, index) of rows" :key="index" :d="row.path"
      :stroke-width="row.width" :opacity="row.opacity" />
  </svg>
</template>

<style scoped>
svg {
  position: absolute;
  inset: 0 0 0 auto;
  width: 60%;
  height: 100%;
  pointer-events: none;
  stroke: var(--chart-selected);
  mask-image: linear-gradient(90deg, transparent, black 42%);
}
@media (max-width: 767px) {
  svg { width: 70%; height: 100px; inset: auto 0 0 auto; opacity: .42 }
}
</style>
