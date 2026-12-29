<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { mode } from '../themes/mode'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import PublicAccess from './PublicAccess.vue'
import SecurityCenter from './SecurityCenter.vue'
import Users from '../admin/Users.vue'
import { api, message, refresh, roles, session } from './api'

const path = location.pathname
const error = ref('')
const busy = ref(false)
async function load() {
  error.value = ''
  try {
    await refresh()
    const title: Record<string, string> = {
      '/login': '登录', '/register': '注册', '/recover': '找回密码',
      '/home': '站点概览', '/account': '个人中心', '/admin': '管理后台',
    }
    document.title = title[path] + ' · ' + session.value!.site
  } catch (err) { error.value = message(err) }
}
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
  <main class="account stack" :class="{ narrow: !session?.account.id, wide: path === '/admin' }">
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
          <a v-if="session.account.permissions.includes('users.read')" href="/admin"
            :aria-current="path === '/admin' ? 'page' : undefined">管理后台</a>
        </div>
        <PillButton variant="secondary" icon="power" :loading="busy" @click="logout">退出登录</PillButton>
      </nav>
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
          <p class="secondary">当前无法收款或交付服务。</p>
        </Card>
        <Card :entrance="2">
          <template #title><Icon name="user" module />账号安全</template>
          <h3>{{ session.account.mfa ? '已绑定多因素认证' : '绑定多因素认证（MFA）' }}</h3>
          <p class="secondary">使用验证器保护登录，并离线保存一次性恢复码。</p>
          <p v-if="session.account.permissions.includes('users.read')">请单独离线备份站点根密钥，核对数据库备份与后台任务运行状态。</p>
          <a href="/account#security">前往安全中心</a>
        </Card>
      </template>
    </template>
    <p v-if="error" role="alert">{{ error }}</p>
  </main>
</template>

<style>
.account { width: min(100%, 720px); margin: clamp(16px, 4vh, 48px) auto 0 }
.account.wide { width: min(100%, 1040px) }
.account.narrow { max-width: 440px; margin-top: clamp(24px, 9vh, 108px) }
.account .spread { justify-content: space-between }
.account .paper h2 { font: var(--app-bar-title) }
.account [role=alert] { color: var(--danger) }
.account a { display: inline-flex; align-items: center; min-height: var(--touch); color: var(--link); font: var(--button) }
.account nav a { text-decoration: none; padding-inline: var(--space-sm) }
.account nav a[aria-current] { border-radius: var(--radius-pill); background: var(--brand-soft) }
.account .pair { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md); align-items: start }
.account .detail { border-top: var(--line) solid var(--divider); padding-top: var(--space-md) }
.account .small { font: var(--body-small) }
.account .mono { font: var(--code); overflow-wrap: anywhere }
.account select {
  color: inherit; font: var(--body); border: var(--line) solid var(--field-edge); min-height: 46px; width: 100%;
  background: var(--well); border-radius: var(--radius-control); padding: var(--space-md);
}
@media (min-width: 768px) { .account .pair { grid-template-columns: repeat(2, minmax(0, 1fr)) } }
</style>
