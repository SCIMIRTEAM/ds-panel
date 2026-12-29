<script setup lang="ts">
import Card from '../ui/Card.vue'

const groups = [
  ['基础色', 'background', 'surface', 'surface-subtle', 'border'],
  ['品牌色', 'brand-primary', 'brand-secondary', 'brand-navy', 'brand-soft'],
  ['语义色', 'success', 'warning', 'danger', 'info'],
]
</script>

<template>
  <Card v-for="[title, ...tokens] of groups" :key="title">
    <template #title>{{ title }}</template>
    <div v-for="token of tokens" :key="token" class="row">
      <span :style="{ backgroundColor: 'var(--' + token + ')' }" />
      <code>{{ token }}</code>
    </div>
  </Card>
</template>

<style scoped>
span { width: 36px; height: 36px; border-radius: 50%; border: 1px solid var(--border) }
code { font: var(--code) }
</style>
