<script lang="ts">
// Project the front hemisphere into a small set of paths, grouped by dot size.
function sphere() {
  const paths = Array<string>(6).fill('')
  const tilt = .28
  for (let row = 1; row < 44; row++) {
    const angle = Math.PI * row / 44
    const radius = Math.sin(angle)
    const height = Math.cos(angle)
    for (let column = 0; column < 88; column++) {
      const longitude = Math.PI * column / 44
      const x = radius * Math.sin(longitude)
      const z = radius * Math.cos(longitude)
      const depth = z * Math.cos(tilt) - height * Math.sin(tilt)
      if (depth < 0) continue
      const y = height * Math.cos(tilt) + z * Math.sin(tilt)
      const size = Math.round(5 * Math.min(depth, radius))
      paths[size] += 'M' + (100 * x).toFixed(1) + ' ' + (100 * y).toFixed(1) + 'h.01'
    }
  }
  return paths
}
const mesh = sphere()
</script>

<script setup lang="ts">
import { useId } from 'vue'
const id = useId()
</script>

<template>
  <svg viewBox="-170 -130 340 260" fill="none" aria-hidden="true" stroke-linecap="round">
    <defs>
      <linearGradient :id="id" x1="0" y1="0" x2=".65" y2="1">
        <stop stop-color="var(--on-paper)" />
        <stop offset=".54" stop-color="var(--chart-selected)" />
        <stop offset="1" stop-color="var(--brand-primary)" stop-opacity=".5" />
      </linearGradient>
    </defs>
    <g stroke="var(--chart-selected)" stroke-width=".8">
      <circle r="113" stroke-dasharray="1 7" opacity=".6" />
      <ellipse rx="151" ry="52" transform="rotate(32)" stroke-dasharray="3 7" opacity=".5" />
      <path d="M-140-58h10m-5-5v10M125 55h10m-5-5v10M84-97h6m-3-3v6M-92 93h6m-3-3v6" />
    </g>
    <g transform="rotate(23)" :stroke="'url(#' + id + ')'">
      <path v-for="(path, i) in mesh" :key="i" :d="path" :stroke-width="1.2 + .56 * i" />
    </g>
    <g transform="rotate(-25)">
      <path d="M-157 0a157 44 0 0 1 314 0" stroke="var(--chart-selected)" opacity=".26" />
      <path d="M-157 0a157 44 0 0 0 314 0" stroke="var(--paper-secondary)" opacity=".8" />
      <g v-for="[x,y] in [[-125, 26.6], [148, 14.7]]" :key="x" :transform="'translate(' + x + ' ' + y + ')'">
        <circle r="12" fill="var(--chart-selected)" opacity=".16" />
        <circle r="7" fill="var(--chart-selected)" opacity=".36" />
        <circle r="3.5" fill="var(--on-paper)" />
      </g>
    </g>
  </svg>
</template>

<style scoped>
svg { pointer-events: none; max-width: 100% }
</style>
