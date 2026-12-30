<script setup lang="ts">
import { date } from './api'
import type { Announcement } from './support'
import Icon from '../ui/Icon.vue'
import StatusBadge from '../ui/StatusBadge.vue'

defineProps<{ items: Announcement[]; audience?: boolean }>()
</script>

<template>
  <div class="announcements">
    <article v-for="a in items" :key="a.id" class="stack">
      <div class="row">
        <strong>{{ a.title }}</strong>
        <StatusBadge v-if="a.pinned" status="checking" icon="pin" label="置顶" />
        <span v-if="audience" class="audience">{{ a.audience === 'public' ? '公开' : '登录用户' }}</span>
      </div>
      <p class="plain-text small secondary">{{ a.body }}</p>
      <time v-if="a.publishAt" class="row secondary" :datetime="a.publishAt">
        <Icon name="calendar" :size="16" />{{ date(a.publishAt) }}
      </time>
    </article>
  </div>
</template>

<style scoped>
article { padding-block: var(--space-lg); gap: var(--space-sm) }
article + article { border-top: var(--line) solid var(--divider) }
article:first-child { padding-top: 0 }
article:last-child { padding-bottom: 0 }
strong { font: var(--section-title) }
article p.small { line-height: 1.7 }
.audience { color: var(--text-secondary); font: var(--caption) }
time { font: var(--caption) }
</style>
