<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import { roles, type State } from './api'
import { groups as portalGroups, type NavGroup } from './navigation'
import { displaySiteName } from '../site/settings'

const props = defineProps<{ state: State; path: string; busy: boolean; groups?: NavGroup[] }>()
defineEmits<{ logout: [] }>()
const siteName = computed(() => displaySiteName(props.state.site))
const user = computed(() => props.state.account)
const role = computed(() => user.value.roles.find(role => role !== 'user') ?? 'user')
const sections = computed(() => (props.groups ?? portalGroups).map(group => ({
  label: group.label,
  items: group.items.filter(item => !item.permissions || item.permissions.some(p => user.value.permissions.includes(p))),
})).filter(group => group.items.length))
const nav = ref<HTMLElement>()
onMounted(() => {
  const current = nav.value?.querySelector<HTMLElement>('[aria-current]')
  if (current && nav.value && current.offsetTop + current.offsetHeight > nav.value.clientHeight) {
    nav.value.scrollTop = current.offsetTop - nav.value.clientHeight / 2
  }
})
</script>

<template>
  <div class="menu">
    <div class="site" :title="siteName">
      <Icon name="layers" :size="16" />
      <span>{{ siteName }}</span>
    </div>
    <nav ref="nav" aria-label="账号导航">
      <div v-for="group in sections" :key="group.label" class="group">
        <div class="section-label">{{ group.label }}</div>
        <a v-for="item in group.items" :key="item.path" :href="item.path"
          :aria-current="path === item.path || (item.path === '/services' && path.startsWith('/services/')) ? 'page' : undefined">
          <Icon :name="item.icon" :size="16" />
          {{ item.label }}
        </a>
      </div>
    </nav>
    <footer class="stack">
      <div class="profile">
        <span class="avatar" aria-hidden="true">{{ Array.from(user.name || user.email)[0]?.toUpperCase() }}</span>
        <div class="user">
          <strong :title="user.name || user.email">{{ user.name || user.email }}</strong>
          <span v-if="user.name" :title="user.email">{{ user.email }}</span>
          <span>{{ roles[role] }}</span>
        </div>
      </div>
      <PillButton variant="secondary" icon="logout" :loading="busy" @click="$emit('logout')">退出登录</PillButton>
    </footer>
  </div>
</template>

<style scoped>
.menu {
  --inset: 14px;
  display: grid;
  grid-template-rows: auto minmax(0, 1fr) auto;
  min-height: 0;
  grid-template-columns: minmax(0, 1fr);
  background: var(--surface);
}
.site {
  display: flex;
  align-items: center;
  gap: var(--space-sm);
  margin: 0 var(--inset) var(--space-sm);
  padding: 9px 12px;
  border: var(--line) solid var(--border);
  border-radius: var(--radius-module);
  font: var(--label);
  color: var(--text-secondary);
}
.site > :first-child { color: var(--brand-primary) }
.site > span:last-child, .user > * { overflow: hidden; white-space: nowrap; text-overflow: ellipsis }
nav {
  position: relative;
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  scrollbar-color: var(--border) transparent;
  padding: var(--space-xs) var(--inset) var(--space-lg);
}
.section-label { margin: var(--space-sm) var(--space-md) }
.group + .group { margin-top: var(--space-lg) }
a {
  display: flex;
  align-items: center;
  gap: var(--space-md);
  min-height: var(--touch);
  padding: 6px var(--space-md);
  position: relative;
  border-radius: var(--radius-module);
  text-decoration: none;
  color: var(--text-secondary);
  font-weight: 500;
  transition: background-color var(--selection) ease, color var(--selection) ease;
}
a[aria-current] { color: var(--text-primary); font-weight: 600; background: var(--brand-soft) }
a[aria-current] > span { color: var(--brand-primary) }
a[aria-current]::after {
  content: "";
  position: absolute;
  inset: 50% 0 auto auto;
  transform: translateY(-50%);
  height: 16px;
  width: 3px;
  border-radius: var(--radius-pill);
  background: var(--brand-primary);
}
footer {
  border-top: 1px solid var(--border);
  padding: var(--space-lg) var(--inset) max(var(--space-lg), var(--safe-bottom));
}
.profile { display: flex; gap: 10px; align-items: center; padding-inline: 4px }
.avatar {
  display: grid;
  place-items: center;
  flex: none;
  width: var(--avatar);
  height: var(--avatar);
  border-radius: 50%;
  background: var(--brand-soft);
  color: var(--link);
  font: var(--section-title);
}
.user { display: grid; gap: 2px; min-width: 0; font: var(--caption); color: var(--text-secondary) }
.user strong { color: var(--text-primary); font: var(--body-strong) }
@media (min-width: 768px) {
  a { min-height: var(--small-control-height) }
  nav {
    background:
      linear-gradient(var(--surface) 40%, transparent) top / 100% 32px local,
      linear-gradient(transparent, var(--surface) 60%) bottom / 100% 32px local,
      linear-gradient(var(--shadow), transparent) top / 100% 10px scroll,
      linear-gradient(transparent, var(--shadow)) bottom / 100% 10px scroll;
    background-repeat: no-repeat;
  }
}
@media (min-width: 1280px) {
  .menu { --inset: 18px }
}
@media (max-height: 540px) {
  .menu { display: block; overflow-y: auto }
  nav { overflow: visible }
}
@media (hover: hover) and (pointer: fine) {
  a:not([aria-current]):hover { background: var(--surface-subtle); color: var(--text-primary) }
}
</style>
