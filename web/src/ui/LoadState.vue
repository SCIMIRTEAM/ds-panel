<script setup lang="ts">
import { ref } from 'vue'
import Icon from './Icon.vue'
import PillButton from './PillButton.vue'
import { useVisibleMotion } from './motion'

defineProps<{
  state: 'empty' | 'loading' | 'error'
  title?: string
  description?: string
  action?: string
}>()
defineEmits<{ retry: []; action: [] }>()
const root = ref<HTMLElement | null>(null)
const running = useVisibleMotion(root)
</script>

<template>
  <div ref="root" class="state" role="status">
    <div v-if="state === 'loading'" class="skeleton stack" :class="{ running }" aria-busy="true" aria-label="加载中">
      <i /><i /><i />
    </div>
    <template v-else>
      <Icon module :class="{ error: state === 'error' }" :name="state === 'empty' ? 'inbox' : 'alert'" />
      <h3 v-if="title">{{ title }}</h3>
      <p v-if="description" class="secondary">{{ description }}</p>
      <PillButton v-if="state === 'error'" variant="secondary" icon="refresh" @click="$emit('retry')">
        重新加载
      </PillButton>
      <PillButton v-else-if="action" variant="secondary" icon="arrow" @click="$emit('action')">
        {{ action }}
      </PillButton>
    </template>
  </div>
</template>

<style scoped>
.state {
  display: grid;
  justify-items: center;
  align-content: center;
  gap: var(--space-sm);
  min-height: 180px;
  padding-block: var(--space-xl);
  text-align: center;
}
.state .module { width: 48px; height: 48px; border-radius: 50%; margin-bottom: var(--space-xs) }
.state .error { color: var(--danger); background: var(--danger-soft) }
.state p { max-width: 32em; line-height: 1.6 }
.state button { margin-top: var(--space-xs) }
.skeleton { width: 100%; container-type: inline-size }
i {
  position: relative;
  height: 1.25rem;
  border-radius: var(--radius-pill);
  overflow: hidden;
  background: var(--surface-subtle);
}
i:first-child { width: 42%; height: 2rem }
i:last-child { width: 76% }
.running i::after {
  content: "";
  position: absolute;
  inset: 0 auto 0 0;
  width: 96px;
  background: linear-gradient(90deg, transparent, var(--shimmer), transparent);
  animation: sweep 1250ms linear infinite;
}
@keyframes sweep {
  from { transform: translateX(-150px) }
  to { transform: translateX(calc(100cqw + 60px)) }
}
</style>
