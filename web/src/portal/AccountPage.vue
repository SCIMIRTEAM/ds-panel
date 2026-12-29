<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch, watchEffect } from 'vue'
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
import SpotlightNav, { type Tab } from '../ui/SpotlightNav.vue'
import Sheet from '../ui/Sheet.vue'
import Ledger from '../admin/Ledger.vue'
import Products from '../admin/Products.vue'
import Users from '../admin/Users.vue'
import { api, message, refresh, roles, session } from './api'

const path = ref(location.pathname)
const admin = location.pathname.startsWith('/admin')
const placeholder = ref(false)
const moduleName = ref('')
const active = computed<Tab>(() => {
  switch (path.value) {
    case '/admin/products': return 'server'
    case '/orders': case '/shop': case '/admin/orders': return 'shop'
    case '/wallet': case '/account': case '/admin': return 'user'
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
      overview: '/home', shop: '/admin/orders', server: can('catalog.manage') ? '/admin/products' : '',
      ticket: '', user: can('users.read') ? '/admin' : '/account',
    }[tab]
    if (dest) {
      if (path.value !== dest) location.assign(dest)
      return
    }
  }
  if (tab === 'server' || tab === 'ticket') {
    moduleName.value = tab === 'server' ? '服务器' : '工单'
    placeholder.value = true
    return
  }
  const url = { overview: '/home', user: '/account', shop: '/shop' }[tab]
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
    await refresh()
  } catch (err) { error.value = message(err) }
}
watchEffect(() => {
  if (!session.value) return
  const title: Record<string, string> = {
    '/login': '登录', '/register': '注册', '/recover': '找回密码',
    '/admin/ledger': '账本与对账', '/admin/products': '商品管理', '/shop': '商城', '/wallet': '我的钱包', '/orders': '我的订单', '/admin/orders': '订单管理',
    '/home': '站点概览', '/account': '个人中心', '/admin': '管理后台',
  }
  document.title = title[path.value] + ' · ' + session.value.site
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
let saved = document.documentElement.dataset.accountMode
let saving = Promise.resolve()
watch([session, mode], ([state, theme]) => {
  if (!state?.account.id) return
  saving = saving.then(async () => {
    if (theme === saved) return
    await api('auth/theme', { theme })
    saved = theme
  }).catch(() => { error.value = '外观偏好未能保存到账号。' })
})
// Never restore a privileged or one-time disclosure view from the back/forward cache.
window.addEventListener('pageshow', event => {
  if (event.persisted) location.reload()
})
onMounted(load)
</script>

<template>
  <main class="account stack" :class="{ narrow: !session?.account.id, backoffice: admin && !!session?.account.id, wide: admin || active === 'shop' }">
    <Card v-if="!session">
      <LoadState v-if="!error" state="loading" />
      <PillButton v-else icon="refresh" @click="load">重新加载</PillButton>
    </Card>
    <PublicAccess v-else-if="!session.account.id" :state="session" />
    <template v-else>
      <nav class="row spread" aria-label="账号导航">
        <div class="row">
          <a href="/home" :aria-current="path === '/home' ? 'page' : undefined">概览</a>
          <a href="/account" :aria-current="path === '/account' ? 'page' : undefined">个人中心</a>
          <a href="/shop" :aria-current="path === '/shop' ? 'page' : undefined">商城</a>
          <a href="/wallet" :aria-current="path === '/wallet' ? 'page' : undefined">我的钱包</a>
          <a href="/orders" :aria-current="path === '/orders' ? 'page' : undefined">我的订单</a>
          <a v-if="session.account.permissions.includes('catalog.manage')" href="/admin/products"
            :aria-current="path === '/admin/products' ? 'page' : undefined">商品管理</a>
          <a v-if="session.account.permissions.includes('order.summary')" href="/admin/orders"
            :aria-current="path === '/admin/orders' ? 'page' : undefined">订单管理</a>
          <a v-if="session.account.permissions.includes('ledger.reconcile')" href="/admin/ledger"
            :aria-current="path === '/admin/ledger' ? 'page' : undefined">账本与对账</a>
          <a v-if="session.account.permissions.includes('users.read')" href="/admin"
            :aria-current="path === '/admin' ? 'page' : undefined">管理后台</a>
        </div>
        <PillButton variant="secondary" icon="power" :loading="busy" @click="logout">退出登录</PillButton>
      </nav>
      <div class="workspace stack">
        <Ledger v-if="path === '/admin/ledger'" />
        <Products v-if="path === '/admin/products'" />
        <Wallet v-if="path === '/wallet'" />
        <Shop v-if="path === '/shop'" />
        <Orders v-if="path === '/orders' || path === '/admin/orders'" :admin="admin" />
        <SpotlightNav class="portal-nav" :backoffice="admin" :model-value="active" @update:model-value="navigate" />
        <Sheet v-model="placeholder" :title="moduleName">
          <LoadState state="empty" :title="moduleName + '暂未开放'" description="当前可在商城选择商品，或在我的订单中核对未付订单。" />
        </Sheet>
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
          <Card v-if="session.account.permissions.includes('users.read')" :entrance="1">
            <template #title><Icon name="monitor" module />可用性检查</template>
            <div class="row">
              <StatusBadge status="normal" label="已安装" />
              <StatusBadge status="unpaid" label="支付未配置" />
              <StatusBadge status="unpaid" label="上游未配置" />
            </div>
            <p class="secondary">尚未接入外部收款或交付服务。</p>
          </Card>
          <Card :entrance="2">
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
.account .pair { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md); align-items: start }
.account .detail { border-top: var(--line) solid var(--divider); padding-top: var(--space-md) }
.trade .small, .account .small { font: var(--body-small) }
.trade .mono, .account .mono { font: var(--code); overflow-wrap: anywhere }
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
