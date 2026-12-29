<script setup lang="ts">
import { siteTheme } from '../themes/appearance'
import Wordmark from './Wordmark.vue'
</script>

<template>
  <div class="site-brand">
    <svg v-if="siteTheme?.mark" width="24" height="24" viewBox="0 0 24 24" aria-hidden="true">
      <path :d="siteTheme.mark.path" :fill="siteTheme.mark.fill" :stroke="siteTheme.mark.stroke" />
    </svg>
    <Wordmark />
  </div>
</template>

<style scoped>
.site-brand { display: flex; align-items: center; gap: var(--space-sm); min-width: 0; max-width: 100% }
</style>
