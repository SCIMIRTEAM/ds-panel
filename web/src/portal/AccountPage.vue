<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch, watchEffect } from 'vue'
import PluginSlots from '../ui/PluginSlots.vue'
import { refreshAppearance, observeAppearance } from '../themes/appearance'
import { mode } from '../themes/mode'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import PublicAccess from './PublicAccess.vue'
import SecurityCenter from './SecurityCenter.vue'
import Shop from './Shop.vue'
import Wallet from './Wallet.vue'
import Orders from './Orders.vue'
import DemoCheckout from './DemoCheckout.vue'
import PortalServices from './Services.vue'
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
import Users from '../admin/Users.vue'
import { api, date, message, refresh, roles, session } from './api'
import type { Announcement } from './support'

const path = ref(location.pathname)
const admin = location.pathname.startsWith('/admin')
const announcements = ref<Announcement[]>([])
const active = computed<Tab>(() => {
  if (path.value.startsWith('/checkout/demo/')) return 'shop'
  switch (path.value) {
    case '/services': case '/admin/products': case '/admin/services': case '/admin/upstreams': return 'server'
    case '/orders': case '/shop': case '/admin/orders': case '/admin/payments': return 'shop'
    case '/tickets': case '/admin/tickets': return 'ticket'
    case '/wallet': case '/account': case '/admin': case '/admin/plugins': case '/admin/announcements': case '/admin/ledger': return 'user'
    case '/admin/overview': return 'overview'
    default: return 'overview'
  }
})
const scroll = new Map<string, number>()
function show(url: string) {
  scroll.set(path.value, window.scrollY)
  path.value = url
  nextTick(() => window.scrollTo(0, scroll.get(url) ?? 0))
}
window.addEventListener('popstate', () => show(location.pathname))
function navigate(tab: Tab) {
  if (admin) {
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
    void refreshAppearance()
    await refresh()
    if (session.value?.account.id && path.value === '/home') {
      announcements.value = (await api<{ announcements: Announcement[] }>('announcements')).announcements
    }
  } catch (err) { error.value = message(err) }
}
watchEffect(() => {
  if (!session.value) return
  const title: Record<string, string> = {
    '/login': '登录', '/register': '注册', '/recover': '找回密码',
    '/admin/overview': '管理概览', '/admin/ledger': '账本与对账', '/admin/payments': '支付与退款查账', '/admin/products': '商品管理', '/admin/upstreams': '上游账号管理', '/admin/services': '实例与上游处置', '/admin/plugins': '插件宿主管理', '/admin/tickets': '客服工单队列', '/admin/announcements': '公告管理',
    '/shop': '商城', '/wallet': '我的钱包', '/orders': '我的订单', '/services': '我的服务器', '/tickets': '我的工单', '/admin/orders': '订单管理',
    '/home': '站点概览', '/account': '个人中心', '/admin': '管理后台',
  }
  document.title = (path.value.startsWith('/checkout/demo/') ? '演示收银台' : title[path.value]) + ' · ' + session.value.site
})
async function logout() {
  if (busy.value) return
  busy.value = true
  try {
    await api('auth/logout', {})
    location.replace('/login')
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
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
window.addEventListener('pageshow', event => {
  if (event.persisted) location.reload()
})
onMounted(load)
</script>

<template>
  <main class="account stack" :class="{ narrow: !session?.account.id, backoffice: admin && !!session?.account.id, wide: admin || active === 'shop' || active === 'server' || active === 'ticket' }">
    <Card v-if="!session">
      <LoadState v-if="!error" state="loading" />
      <PillButton v-else icon="refresh" @click="load">重新加载</PillButton>
    </Card>
    <PublicAccess v-else-if="!session.account.id" :state="session" />
    <template v-else>
      <nav class="row spread" aria-label="账号导航">
        <div class="row">
          <a href="/home" :aria-current="path === '/home' ? 'page' : undefined">概览</a>
          <a href="/services" :aria-current="path === '/services' ? 'page' : undefined">我的服务器</a>
          <a href="/shop" :aria-current="path === '/shop' ? 'page' : undefined">商城</a>
          <a href="/wallet" :aria-current="path === '/wallet' ? 'page' : undefined">我的钱包</a>
          <a href="/orders" :aria-current="path === '/orders' ? 'page' : undefined">我的订单</a>
          <a href="/tickets" :aria-current="path === '/tickets' ? 'page' : undefined">我的工单</a>
          <a href="/account" :aria-current="path === '/account' ? 'page' : undefined">个人中心</a>
          <a v-if="session.account.permissions.includes('overview.read')" href="/admin/overview"
            :aria-current="path === '/admin/overview' ? 'page' : undefined">管理概览</a>
          <a v-if="session.account.permissions.includes('ticket.reply') || session.account.permissions.includes('ticket.manage')" href="/admin/tickets"
            :aria-current="path === '/admin/tickets' ? 'page' : undefined">客服工单</a>
          <a v-if="session.account.permissions.includes('content.manage')" href="/admin/announcements"
            :aria-current="path === '/admin/announcements' ? 'page' : undefined">公告管理</a>
          <a v-if="session.account.permissions.includes('catalog.manage')" href="/admin/products"
            :aria-current="path === '/admin/products' ? 'page' : undefined">商品管理</a>
          <a v-if="session.account.permissions.includes('catalog.manage')" href="/admin/upstreams"
            :aria-current="path === '/admin/upstreams' ? 'page' : undefined">上游账号</a>
          <a v-if="session.account.permissions.includes('delivery.read') || session.account.permissions.includes('refund.review')" href="/admin/services"
            :aria-current="path === '/admin/services' ? 'page' : undefined">实例与处置</a>
          <a v-if="session.account.permissions.includes('order.summary')" href="/admin/orders"
            :aria-current="path === '/admin/orders' ? 'page' : undefined">订单管理</a>
          <a v-if="session.account.permissions.includes('ledger.reconcile')" href="/admin/ledger"
            :aria-current="path === '/admin/ledger' ? 'page' : undefined">账本与对账</a>
          <a v-if="session.account.permissions.includes('refund.review')" href="/admin/payments"
            :aria-current="path === '/admin/payments' ? 'page' : undefined">支付与退款</a>
          <a v-if="session.account.permissions.includes('extensions.manage')" href="/admin/plugins"
            :aria-current="path === '/admin/plugins' ? 'page' : undefined">插件宿主</a>
          <a v-if="session.account.permissions.includes('users.read')" href="/admin"
            :aria-current="path === '/admin' ? 'page' : undefined">管理后台</a>
        </div>
        <PillButton variant="secondary" icon="power" :loading="busy" @click="logout">退出登录</PillButton>
      </nav>
      <div class="workspace stack">
        <AdminOverview v-if="path === '/admin/overview'" />
        <AdminTickets v-if="path === '/admin/tickets'" />
        <AdminAnnouncements v-if="path === '/admin/announcements'" />
        <Ledger v-if="path === '/admin/ledger'" />
        <Payments v-if="path === '/admin/payments'" />
        <Products v-if="path === '/admin/products'" />
        <Upstreams v-if="path === '/admin/upstreams'" />
        <Plugins v-if="path === '/admin/plugins'" />
        <AdminServices v-if="path === '/admin/services'" />
        <PluginSlots v-if="path === '/services'" name="portal.service.summary" />
        <PortalServices v-if="path === '/services'" />
        <PortalTickets v-if="path === '/tickets'" />
        <Wallet v-if="path === '/wallet'" />
        <Shop v-if="path === '/shop'" />
        <DemoCheckout v-if="path.startsWith('/checkout/demo/')" />
        <div v-if="path === '/orders' || path === '/admin/orders'" class="order-layout">
          <div class="stack"><Orders :admin="admin" /></div>
          <PluginSlots v-if="admin" name="admin.order.sidebar" />
        </div>
        <SpotlightNav class="portal-nav" :backoffice="admin" :model-value="active" @update:model-value="navigate" />
        <SecurityCenter v-if="path === '/account'" />
        <Users v-if="path === '/admin'" />
        <template v-if="path === '/home'">
          <h1>站点概览</h1>
          <Card paper :entrance="0">
            <div class="row spread">
              <h2>{{ session.site }}</h2>
              <span>{{ session.mode === 'demo' ? '演示环境' : '正式环境' }}</span>
            </div>
            <p>{{ session.account.name || session.account.email }}</p>
            <span>{{ session.account.roles.map(role => roles[role]).join(' · ') }}</span>
          </Card>
          <PluginSlots name="portal.dashboard.cards" />
          <Card v-if="announcements.length" :entrance="1">
            <template #title><Icon name="inbox" module />最新公告</template>
            <div class="stack">
              <article v-for="a in announcements" :key="a.id" class="stack detail">
                <div class="row spread">
                  <strong>{{ a.title }}</strong>
                  <div class="row">
                    <StatusBadge v-if="a.pinned" status="checking" label="置顶" />
                    <StatusBadge status="suspended" :label="a.audience === 'public' ? '公开' : '登录用户'" />
                  </div>
                </div>
                <p class="plain-text small secondary">{{ a.body }}</p>
                <span v-if="a.publishAt" class="small secondary">{{ date(a.publishAt) }}</span>
              </article>
            </div>
          </Card>
          <Card v-if="session.account.permissions.includes('overview.read')" :entrance="2">
            <template #title><Icon name="monitor" module />可用性检查</template>
            <div class="row wrap">
              <StatusBadge status="normal" label="已安装" />
              <StatusBadge :status="session.paymentConfigured ? 'normal' : 'unpaid'"
                :label="session.paymentConfigured ? '支付已配置' : '支付未配置'" />
              <StatusBadge :status="session.upstreamConfigured ? 'normal' : 'unpaid'"
                :label="session.upstreamConfigured ? '上游已配置' : '上游未配置'" />
            </div>
            <p class="secondary">{{ session.upstreamConfigured ? '已启用上游适配器，可在管理概览与实例管理中查看交付与同步状态。' : '尚未接入外部收款或交付服务。' }}</p>
            <a href="/admin/overview">进入管理概览</a>
          </Card>
          <Card :entrance="3">
            <template #title><Icon name="user" module />账号安全</template>
            <h3>{{ session.account.mfa ? '已绑定多因素认证' : '绑定多因素认证（MFA）' }}</h3>
            <p class="secondary">使用验证器保护登录，并离线保存一次性恢复码。</p>
            <p v-if="session.account.permissions.includes('users.read')">请单独离线备份站点根密钥，核对数据库备份与后台任务运行状态。</p>
            <a href="/account#security">前往安全中心</a>
          </Card>
        </template>
      </div>
    </template>
    <p v-if="error" role="alert">{{ error }}</p>
  </main>
</template>

<style>
.account { width: min(100%, 720px); margin: clamp(16px, 4vh, 48px) auto 0 }
.account.wide { width: min(100%, 1200px) }
.account.narrow { max-width: 440px; margin-top: clamp(24px, 9vh, 108px) }
.trade .spread, .account .spread { justify-content: space-between }
.account .paper h2 { font: var(--app-bar-title) }
.trade [role=alert], .account [role=alert] { color: var(--danger) }
.account a { display: inline-flex; align-items: center; min-height: var(--touch); color: var(--link); font: var(--button) }
.account nav a { text-decoration: none; padding-inline: var(--space-sm) }
.account nav a[aria-current] { border-radius: var(--radius-pill); background: var(--brand-soft) }
.order-layout, .account .pair { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md); align-items: start }
.account .detail { border-top: var(--line) solid var(--divider); padding-top: var(--space-md) }
.trade .small, .account .small { font: var(--body-small) }
.trade .mono, .account .mono { font: var(--code); overflow-wrap: anywhere }
.account .plain-text { white-space: pre-wrap; overflow-wrap: anywhere; margin: 0 }
.commerce-grid { display: grid; gap: var(--space-md); grid-template-columns: minmax(0, 1fr) }
.commerce-grid .row > *, .trade .row > * { min-width: 0; max-width: 100% }
.trade label { font: var(--label) }
.trade select, .account select {
  min-width: 0; max-width: 100%;
  color: inherit; font: var(--body); border: var(--line) solid var(--field-edge); min-height: 46px; width: 100%;
  background: var(--well); border-radius: var(--radius-control); padding: var(--space-md);
}
@media (min-width: 1200px) { .account .commerce-grid { grid-template-columns: repeat(3, minmax(0, 1fr)) } }
@media (min-width: 768px) { .commerce-grid, .account .pair { grid-template-columns: repeat(2, minmax(0, 1fr)) } }
@media (min-width: 1200px) {
  .order-layout:has(> aside) { grid-template-columns: minmax(0, 1fr) 216px }
  .account.backoffice { display: grid; grid-template-columns: 172px minmax(0, 1fr); align-items: start; gap: var(--space-xl) }
  .backoffice .portal-nav { display: none }
  .backoffice > nav {
    position: sticky; top: var(--space-lg); max-height: calc(100dvh - var(--space-xxxl)); overflow-y: auto;
    background: var(--surface); border: var(--line) solid var(--border); border-radius: var(--radius-card);
    padding: var(--space-md);
  }
  .backoffice > nav, .backoffice > nav > div { flex-direction: column; align-items: stretch; flex-wrap: nowrap }
  .backoffice > nav a { padding-inline: var(--space-lg) }
  .backoffice > nav a[aria-current] { box-shadow: inset 3px 0 var(--brand-primary) }
  .backoffice .commerce-grid { grid-template-columns: repeat(2, minmax(0, 1fr)) }
}
</style>
