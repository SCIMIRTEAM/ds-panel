<script setup lang="ts">
import BrandMark from './BrandMark.vue'
import Wordmark from './Wordmark.vue'
</script>

<template>
  <div class="site-brand">
    <BrandMark />
    <Wordmark />
  </div>
</template>

<style scoped>
.site-brand { display: flex; align-items: center; gap: var(--space-sm); min-width: 0; max-width: 100% }
</style>
