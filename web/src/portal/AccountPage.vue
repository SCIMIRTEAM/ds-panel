<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch, watchEffect } from 'vue'
import PluginSlots from '../ui/PluginSlots.vue'
import { refreshAppearance, observeAppearance, siteTheme } from '../themes/appearance'
import { resolveAdminTheme, resolvePortalTheme } from '../themes/defaults'
import { mode } from '../themes/mode'
import { currentThemeArea, isAdminPath } from './adminPath'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import Sheet from '../ui/Sheet.vue'
import SiteBrand from '../ui/SiteBrand.vue'
import ThemeSwitcher from '../ui/ThemeSwitcher.vue'
import ConsoleMenu from './ConsoleMenu.vue'
import Dashboard from './Dashboard.vue'
import { accountPage } from './navigation'
import PublicAccess from './PublicAccess.vue'
import SecurityCenter from './SecurityCenter.vue'
import Shop from './Shop.vue'
import Wallet from './Wallet.vue'
import Orders from './Orders.vue'
import DemoCheckout from './DemoCheckout.vue'
import PortalServices from './Services.vue'
import PortalServiceDetail from './ServiceDetailPage.vue'
import PortalTickets from './Tickets.vue'
import SpotlightNav, { type Tab } from '../ui/SpotlightNav.vue'
import AdminAnnouncements from '../admin/Announcements.vue'
import AdminOverview from '../admin/Overview.vue'
import AdminTickets from '../admin/Tickets.vue'
import Ledger from '../admin/Ledger.vue'
import Payments from '../admin/Payments.vue'
import Products from '../admin/Products.vue'
import AdminServices from '../admin/Services.vue'
import Upstreams from '../admin/Upstreams.vue'
import Plugins from '../admin/Plugins.vue'
import Domains from '../admin/Domains.vue'
import SiteSettings from '../admin/SiteSettings.vue'
import SiteFooter from '../site/SiteFooter.vue'
import { adminPath, siteDocumentTitle, syncSessionSite } from '../site/settings'
import Upgrade from '../admin/Upgrade.vue'
import Users from '../admin/Users.vue'
import { api, message, refresh, session } from './api'
import type { Announcement } from './support'

const siteSettingsPath = adminPath('settings')
const path = ref(location.pathname)
const page = computed(() => accountPage(path.value))
const serviceDetailID = computed(() => {
  const m = path.value.match(/^\/services\/([a-f0-9-]{36})$/)
  return m ? m[1] : ''
})
const admin = computed(() => isAdminPath(path.value))
const portalTheme = computed(() => !admin.value ? resolvePortalTheme(siteTheme.value) : undefined)
const adminTheme = computed(() => admin.value ? resolveAdminTheme(siteTheme.value) : undefined)
const announcements = ref<Announcement[]>([])
const wideScreen = matchMedia('(min-width: 768px)')
const desktop = ref(wideScreen.matches)
const drawer = ref(false)
function resize() {
  desktop.value = wideScreen.matches
  drawer.value = false
}
const scroll = new Map<string, number>()
function show(url: string) {
  scroll.set(path.value, window.scrollY)
  path.value = url
  nextTick(() => window.scrollTo(0, scroll.get(url) ?? 0))
}
function popstate() {
  drawer.value = false
  show(location.pathname)
  void refreshAppearance(currentThemeArea(path.value))
}
function navigate(tab: Tab) {
  if (admin.value) {
    const can = (p: string) => session.value?.account.permissions.includes(p)
    const dest = {
      overview: can('overview.read') ? '/admin/overview' : '/home',
      shop: '/admin/orders',
      server: can('delivery.read') ? '/admin/services' : can('catalog.manage') ? '/admin/products' : '',
      ticket: can('ticket.reply') || can('ticket.manage') ? '/admin/tickets' : '',
      user: can('users.read') ? '/admin' : '/account',
    }[tab]
    if (dest) {
      if (path.value !== dest) location.assign(dest)
      return
    }
  }
  const url = { overview: '/home', server: '/services', user: '/account', shop: '/shop', ticket: '/tickets' }[tab]
  if (path.value !== url) {
    history.pushState(null, '', url)
    show(url)
    load()
  }
}
const error = ref('')
const busy = ref(false)
async function load() {
  error.value = ''
  try {
    void refreshAppearance(currentThemeArea(path.value))
    await refresh()
    if (session.value) syncSessionSite(session.value)
    if (session.value?.account.id && path.value === '/home') {
      announcements.value = (await api<{ announcements: Announcement[] }>('announcements')).announcements
    }
  } catch (err) { error.value = message(err) }
}
watchEffect(() => {
  if (!session.value) return
  document.title = siteDocumentTitle(page.value?.title ?? page.value?.label ?? '', session.value.site)
})
async function logout() {
  if (busy.value) return
  busy.value = true
  try {
    await api('auth/logout', {})
    location.replace('/login')
  } catch (err) {
    drawer.value = false
    error.value = message(err)
  } finally { busy.value = false }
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
// Never restore a privileged or one-time disclosure view from the back/forward cache.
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
  <main v-else-if="!session.account.id || !page?.tab" class="page stack account access">
    <PublicAccess :state="session" />
    <p v-if="error" role="alert">{{ error }}</p>
  </main>
  <div v-else class="console" :class="[
    { backoffice: admin },
    !admin && portalTheme ? 'portal-nav-' + portalTheme.navStyle : '',
    admin && adminTheme ? 'admin-shell-' + adminTheme.shellVariant : '',
  ]">
    <aside v-if="desktop" class="sidebar">
      <SiteBrand />
      <ConsoleMenu :state="session" :path="path" :busy="busy" @logout="logout" />
    </aside>
    <Sheet v-else v-model="drawer" drawer title="账号导航">
      <template #title><SiteBrand /></template>
      <ConsoleMenu :state="session" :path="path" :busy="busy" @logout="logout" />
    </Sheet>
    <div class="column">
      <header class="console-bar">
        <div v-if="desktop" class="breadcrumb row">
          <Icon :name="admin ? 'shield' : 'layers'" :size="16" />
          <span>{{ admin ? '管理后台' : '用户中心' }}</span>
          <Icon name="right" :size="16" />
          <strong>{{ path === '/admin' ? '用户管理' : page.label }}</strong>
          <span v-if="admin && adminTheme?.headerBadge" class="chip shell-badge">{{ adminTheme.headerBadge }}</span>
        </div>
        <div v-else class="mobile-brand">
          <button class="icon-action" type="button" aria-label="打开菜单" aria-haspopup="dialog"
            :aria-expanded="drawer" @click="drawer = true"><Icon name="menu" :size="24" /></button>
          <SiteBrand />
        </div>
        <ThemeSwitcher />
      </header>
      <div v-if="!desktop && admin && adminTheme?.headerBadge" class="mobile-shell-strip row">
        <Icon name="shield" :size="16" />
        <span>管理后台</span>
        <span class="chip shell-badge">{{ adminTheme.headerBadge }}</span>
      </div>
      <main class="account workspace page stack">
        <p v-if="error" role="alert">{{ error }}</p>
        <Dashboard v-if="path === '/home'" :state="session" :announcements="announcements" @navigate="navigate" />
        <AdminOverview v-if="path === '/admin/overview'" />
        <AdminTickets v-if="path === '/admin/tickets'" />
        <AdminAnnouncements v-if="path === '/admin/announcements'" />
        <Ledger v-if="path === '/admin/ledger'" />
        <Payments v-if="path === '/admin/payments'" />
        <Products v-if="path === '/admin/products'" />
        <Upstreams v-if="path === '/admin/upstreams'" />
        <Plugins v-if="path === '/admin/plugins'" />
        <Domains v-if="path === '/admin/domains'" />
        <SiteSettings v-if="path === siteSettingsPath" />
        <SiteFooter v-if="path === '/home'" />
        <Upgrade v-if="path === '/admin/upgrade'" />
        <AdminServices v-if="path === '/admin/services'" />
        <PortalServices v-if="path === '/services'" />
        <PortalServiceDetail v-if="serviceDetailID" :id="serviceDetailID" :key="serviceDetailID" />
        <PortalTickets v-if="path === '/tickets'" />
        <Wallet v-if="path === '/wallet'" @shop="navigate('shop')" />
        <Shop v-if="path === '/shop'" />
        <DemoCheckout v-if="path.startsWith('/checkout/demo/')" />
        <div v-if="path === '/orders' || path === '/admin/orders'" class="order-layout">
          <Orders :admin="admin" />
          <PluginSlots v-if="admin" name="admin.order.sidebar" />
        </div>
        <SecurityCenter v-if="path === '/account'" />
        <Users v-if="path === '/admin'" />
      </main>
    </div>
    <SpotlightNav v-if="!desktop" class="portal-nav" :backoffice="admin" :model-value="page.tab" @update:model-value="navigate" />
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
.shell-badge { padding: 2px 9px }
.mobile-shell-strip {
  padding: var(--space-xs) var(--gutter);
  background: var(--surface-subtle);
  border-bottom: var(--line) solid var(--border);
  font: var(--caption);
  color: var(--text-secondary);
}
.admin-shell-tinted .console-bar {
  border-top: 3px solid var(--brand-primary);
}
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
  .console.portal-nav-sidebar-right {
    grid-template-columns: minmax(0, 1fr) var(--sidebar-width);
  }
  .console.portal-nav-sidebar-right .sidebar {
    order: 2;
    border-right: 0;
    border-left: var(--line) solid var(--border);
  }
  .console.portal-nav-compact-sidebar {
    --sidebar-width: 204px;
  }
  .console.portal-nav-compact-sidebar .sidebar,
  .console.admin-shell-tinted .sidebar {
    background: var(--surface-subtle);
  }
  .console.portal-nav-compact-sidebar .sidebar :deep(.menu),
  .console.admin-shell-tinted .sidebar :deep(.menu) {
    background: var(--surface-subtle);
  }
  .console.admin-shell-compact {
    --sidebar-width: 208px;
  }
  .console.admin-shell-compact .workspace {
    --gutter: 20px;
    --section-gap: 16px;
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
  .console.portal-nav-compact-sidebar { --sidebar-width: 212px }
  .console.admin-shell-compact { --sidebar-width: 216px }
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
.workspace :is(.services-page, .tickets-page, .orders-page, .wallet-page, .checkout-page, .security-page) .notice { font: var(--body-strong); color: var(--success) }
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
