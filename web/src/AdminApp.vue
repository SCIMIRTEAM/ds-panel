<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch, watchEffect } from 'vue'
import PluginSlots from './ui/PluginSlots.vue'
import { refreshAppearance, observeAppearance } from './themes/appearance'
import { mode } from './themes/mode'
import Card from './ui/Card.vue'
import Icon from './ui/Icon.vue'
import LoadState from './ui/LoadState.vue'
import Sheet from './ui/Sheet.vue'
import SiteBrand from './ui/SiteBrand.vue'
import ThemeSwitcher from './ui/ThemeSwitcher.vue'
import ConsoleMenu from './portal/ConsoleMenu.vue'
import Orders from './portal/Orders.vue'
import PublicAccess from './portal/PublicAccess.vue'
import SpotlightNav, { type Tab } from './ui/SpotlightNav.vue'
import AdminAnnouncements from './admin/Announcements.vue'
import AdminOverview from './admin/Overview.vue'
import AdminPathSettings from './admin/AdminPathSettings.vue'
import AdminTickets from './admin/Tickets.vue'
import Ledger from './admin/Ledger.vue'
import Payments from './admin/Payments.vue'
import Products from './admin/Products.vue'
import AdminServices from './admin/Services.vue'
import Upstreams from './admin/Upstreams.vue'
import Plugins from './admin/Plugins.vue'
import Domains from './admin/Domains.vue'
import SiteSettings from './admin/SiteSettings.vue'
import { siteTheme } from './themes/appearance'
import { resolveAdminTheme } from './themes/defaults'
import { siteDocumentTitle, syncSessionSite } from './site/settings'
import Upgrade from './admin/Upgrade.vue'
import Users from './admin/Users.vue'
import { adminGroups, adminPage, canAccessAdminSubpath, firstAdminHref } from './admin/navigation'
import { api, message, refresh, session } from './portal/api'
import { adminHref, adminSubpath, getAdminPath } from './shared/adminPath'

const adminPath = getAdminPath()
const adminTheme = computed(() => resolveAdminTheme(siteTheme.value))
const path = ref(location.pathname)
const sub = computed(() => adminSubpath(path.value, adminPath))
const page = computed(() => adminPage(path.value, adminPath))
const menuGroups = computed(() => adminGroups(adminPath))
const wideScreen = matchMedia('(min-width: 768px)')
const desktop = ref(wideScreen.matches)
const drawer = ref(false)
const forbiddenNotice = ref(false)

function resize() {
  desktop.value = wideScreen.matches
  drawer.value = false
}

function popstate() {
  drawer.value = false
  path.value = location.pathname
}

function navigate(tab: Tab) {
  const can = (p: string) => session.value?.account.permissions.includes(p)
  const dest = {
    overview: can('overview.read') ? adminHref('/overview', adminPath) : '',
    shop: can('order.summary') ? adminHref('/orders', adminPath) : '',
    server: can('delivery.read') ? adminHref('/services', adminPath) : can('catalog.manage') ? adminHref('/products', adminPath) : '',
    ticket: can('ticket.reply') || can('ticket.manage') ? adminHref('/tickets', adminPath) : '',
    user: can('users.read') ? adminHref('', adminPath) : can('site.manage') ? adminHref('/admin-path', adminPath) : '',
  }[tab]
  if (dest && path.value !== dest) location.assign(dest)
}

const error = ref('')
const busy = ref(false)
async function load() {
  error.value = ''
  try {
    void refreshAppearance()
    await refresh()
    if (session.value) syncSessionSite(session.value)
  } catch (err) {
    error.value = message(err)
  }
}

async function onAuthenticated() {
  forbiddenNotice.value = false
  await load()
  const account = session.value?.account
  if (!account?.id) return
  const first = firstAdminHref(account.permissions, adminPath)
  if (!first) {
    forbiddenNotice.value = true
    return
  }
  const currentSub = sub.value
  if (currentSub !== null && currentSub !== '/login' && currentSub !== '' && canAccessAdminSubpath(currentSub, account.permissions)) {
    location.reload()
    return
  }
  location.replace(first)
}

watchEffect(() => {
  if (!session.value) return
  const label = page.value?.title ?? page.value?.label ?? '管理后台'
  document.title = siteDocumentTitle(label)
})

async function logout() {
  if (busy.value) return
  busy.value = true
  try {
    await api('auth/logout', {})
    location.replace(adminPath)
  } catch (err) {
    drawer.value = false
    error.value = message(err)
  } finally {
    busy.value = false
  }
}

let accountId = ''
let saved = document.documentElement.dataset.accountMode
let saving = Promise.resolve()
watch(session, state => {
  const account = state?.account
  if (!account?.id || account.id === accountId) return
  accountId = account.id
  saved = account.theme ?? saved ?? 'system'
  if (saved === 'light' || saved === 'dark' || saved === 'system') {
    document.documentElement.dataset.accountMode = saved
    mode.value = saved
  }
})
watch(mode, theme => {
  if (!accountId) return
  saving = saving.then(async () => {
    if (theme === saved) return
    await api('auth/theme', { theme })
    saved = document.documentElement.dataset.accountMode = theme
  }).catch(() => { error.value = '外观偏好未能保存到账号。' })
})

onUnmounted(observeAppearance())

function pageshow(event: PageTransitionEvent) {
  if (event.persisted) location.reload()
}

onMounted(() => {
  wideScreen.addEventListener('change', resize)
  window.addEventListener('popstate', popstate)
  window.addEventListener('pageshow', pageshow)
  void load()
})
onUnmounted(() => {
  wideScreen.removeEventListener('change', resize)
  window.removeEventListener('popstate', popstate)
  window.removeEventListener('pageshow', pageshow)
})
</script>

<template>
  <main v-if="!session" class="page stack waiting">
    <Card>
      <LoadState :state="error ? 'error' : 'loading'" :title="error" @retry="load" />
    </Card>
  </main>
  <main v-else-if="forbiddenNotice" class="page stack waiting">
    <Card>
      <template #title><Icon name="shield" module />无权访问管理后台</template>
      <p class="secondary">当前账号没有管理权限，请返回用户中心或切换管理员账号。</p>
      <div class="row">
        <a href="/home">返回用户中心</a>
      </div>
    </Card>
  </main>
  <main v-else-if="!session.account.id || sub === '/login' || !page?.tab" class="page stack account access">
    <PublicAccess :state="session" admin @authenticated="onAuthenticated" />
    <p v-if="error" role="alert">{{ error }}</p>
  </main>
  <div v-else class="console backoffice" :class="[adminTheme ? 'admin-shell-' + adminTheme.shellVariant : '']">
    <aside v-if="desktop" class="sidebar">
      <SiteBrand />
      <ConsoleMenu :state="session" :path="path" :busy="busy" :groups="menuGroups" @logout="logout" />
    </aside>
    <Sheet v-else v-model="drawer" drawer title="账号导航">
      <template #title><SiteBrand /></template>
      <ConsoleMenu :state="session" :path="path" :busy="busy" :groups="menuGroups" @logout="logout" />
    </Sheet>
    <div class="column">
      <header class="console-bar">
        <div v-if="desktop" class="breadcrumb row">
          <Icon name="shield" :size="16" />
          <span>管理后台</span>
          <Icon name="right" :size="16" />
          <strong>{{ sub === '' ? '用户管理' : page.label }}</strong>
          <span v-if="adminTheme?.headerBadge" class="chip shell-badge">{{ adminTheme.headerBadge }}</span>
        </div>
        <div v-else class="mobile-brand">
          <button class="icon-action" type="button" aria-label="打开菜单" aria-haspopup="dialog"
            :aria-expanded="drawer" @click="drawer = true"><Icon name="menu" :size="24" /></button>
          <SiteBrand />
        </div>
        <ThemeSwitcher />
      </header>
      <div v-if="!desktop && adminTheme?.headerBadge" class="mobile-shell-strip row">
        <Icon name="shield" :size="16" />
        <span>管理后台</span>
        <span class="chip shell-badge">{{ adminTheme.headerBadge }}</span>
      </div>
      <main class="account workspace page stack">
        <p v-if="error" role="alert">{{ error }}</p>
        <AdminOverview v-if="sub === '/overview'" />
        <AdminTickets v-if="sub === '/tickets'" />
        <AdminAnnouncements v-if="sub === '/announcements'" />
        <Ledger v-if="sub === '/ledger'" />
        <Payments v-if="sub === '/payments'" />
        <Products v-if="sub === '/products'" />
        <Upstreams v-if="sub === '/upstreams'" />
        <Plugins v-if="sub === '/plugins'" />
        <Domains v-if="sub === '/domains'" />
        <SiteSettings v-if="sub === '/settings'" />
        <Upgrade v-if="sub === '/upgrade'" />
        <AdminPathSettings v-if="sub === '/admin-path'" />
        <AdminServices v-if="sub === '/services'" />
        <div v-if="sub === '/orders'" class="order-layout">
          <Orders admin />
          <PluginSlots name="admin.order.sidebar" />
        </div>
        <Users v-if="sub === ''" />
      </main>
    </div>
    <SpotlightNav v-if="!desktop" class="portal-nav" backoffice :model-value="page.tab" @update:model-value="navigate" />
  </div>
</template>

<style scoped>
.waiting, .access {
  display: grid;
  align-content: center;
  justify-items: center;
  min-height: 100dvh;
  padding: var(--gutter);
  grid-template-columns: minmax(0, 1fr);
}
.waiting > * { width: min(100%, 440px) }
.console { min-height: 100dvh }
.column { min-width: 0 }
.console-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-sm);
  min-height: var(--app-bar);
  padding-inline: var(--gutter);
  background: var(--bar-surface);
  backdrop-filter: blur(18px);
  border-bottom: var(--line) solid var(--border);
  position: sticky;
  top: 0;
  z-index: 5;
}
.breadcrumb { font: var(--label); color: var(--text-secondary) }
.breadcrumb strong { font: var(--body-strong); color: var(--text-primary) }
.mobile-brand { display: flex; align-items: center; min-width: 0; margin-left: -10px; gap: 2px }
.mobile-brand .site-brand { width: 152px }
.workspace {
  width: min(100%, 1280px);
  margin-inline: auto;
  padding: var(--gutter);
  container-type: inline-size;
}
@media (max-width: 767px) {
  .workspace { padding-bottom: calc(var(--nav-height) + var(--safe-bottom) + var(--space-xxl)) }
}
@media (min-width: 768px) {
  .console {
    --sidebar-width: 224px;
    display: grid;
    grid-template-columns: var(--sidebar-width) minmax(0, 1fr);
  }
  .sidebar {
    position: sticky;
    top: 0;
    height: 100dvh;
    display: grid;
    grid-template-rows: auto minmax(0, 1fr);
    grid-template-columns: minmax(0, 1fr);
    background: var(--surface);
    border-right: var(--line) solid var(--border);
  }
  .sidebar > .site-brand { padding: var(--space-xl) var(--space-xxl) }
}
@media (min-width: 1280px) {
  .console { --sidebar-width: 252px }
}
</style>

<style>
.trade .spread, .account .spread { justify-content: space-between }
.trade [role=alert], .account [role=alert] { color: var(--danger) }
.account a { display: inline-flex; align-items: center; min-height: var(--control-height); color: var(--link); font: var(--button) }
.order-layout { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--grid-gap); align-items: start }
.account .detail { border-top: var(--line) solid var(--divider); padding-top: var(--space-md) }
.trade .small:not(.pill), .account .small:not(.pill) { font: var(--body-small) }
.trade .mono, .account .mono { font: var(--code); overflow-wrap: anywhere }
.account .plain-text { white-space: pre-wrap; overflow-wrap: anywhere; margin: 0 }
.trade label { font: var(--label) }
:is(.detail-sheet, .ticket-form, .wallet-form, .order-detail) > label.stack:has(select) { gap: var(--field-gap) }
@media (min-width: 640px) {
  @container (42rem <= width < 46rem) {
    .workspace :is(.ticket-filters, .audit-filters) { grid-template-columns: repeat(2, minmax(0, 1fr)) }
    .workspace :is(.ticket-filters, .audit-filters) > :first-child { grid-column: 1 / -1 }
  }
}
@container (width < 580px) {
  .workspace .portal-grid { grid-template-columns: minmax(0, 1fr) }
}
@container (min-width: 880px) {
  .order-layout:has(> aside) { grid-template-columns: minmax(0, 1fr) 216px }
}
</style>
