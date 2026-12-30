<script setup lang="ts">
defineProps<{ password: string }>()
const rules = [
  { label: '7 位以上', met: (s: string) => Array.from(s).length >= 7 },
  { label: '大写', met: (s: string) => /\p{Lu}/u.test(s) },
  { label: '小写', met: (s: string) => /\p{Ll}/u.test(s) },
  { label: '符号', met: (s: string) => /[^\p{L}\p{N}\p{White_Space}\p{Cc}]/u.test(s) },
]
</script>

<template>
  <p class="password-rules" aria-live="polite">
    <span v-for="rule in rules" :key="rule.label" :class="{ met: rule.met(password) }">
      <template v-if="rule.met(password)">✓</template>{{ rule.label }}
    </span>
  </p>
</template>

<style scoped>
.password-rules { display: flex; flex-wrap: wrap; gap: var(--space-sm); color: var(--text-secondary); font: var(--body-small) }
span { white-space: nowrap }
span + span::before { content: '·'; margin-right: var(--space-sm); color: var(--text-secondary) }
.met { color: var(--success) }
</style>
