<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { mode } from '../themes/mode'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'

type Session = { email: string; site: string; mode: string; csrf: string }
const session = ref<Session>()
const email = ref('')
const password = ref('')
const busy = ref(false)
const error = ref('')
const api = '/api/v1/auth/'
const options = { cache: 'no-store', mode: 'same-origin', redirect: 'error' } as const
async function load() {
  error.value = ''
  try {
    const response = await fetch(api + 'session', options)
    if (!response.ok) throw new Error()
    const state: Session = await response.json()
    const path = state.email ? '/home' : '/login'
    if (path !== location.pathname) return location.replace(path)
    session.value = state
    document.title = (state.email ? '站点概览' : '登录') + ' · ' + state.site
  } catch {
    error.value = '无法读取会话，请检查站点连接。'
  }
}
async function submit() {
  if (busy.value || !session.value) return
  busy.value = true
  error.value = ''
  const logout = !!session.value.email
  try {
    const response = await fetch(api + (logout ? 'logout' : 'login'), {
      ...options, method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': session.value.csrf },
      body: logout ? undefined : JSON.stringify({ email: email.value, password: password.value }),
    })
    if (response.ok) return location.replace(logout ? '/login' : '/home')
    if (response.status === 403) return location.reload()
    error.value = response.status === 429 ? '尝试次数过多，请稍后再试。'
      : response.status === 401 ? '邮箱或密码不正确。' : '请求未完成，请重新加载页面。'
  } catch {
    error.value = '连接中断，请重新加载页面。'
  } finally {
    password.value = ''
    busy.value = false
  }
}
// Preserve selection order when switching several times in quick succession.
let saved = document.documentElement.dataset.accountMode
let saving = Promise.resolve()
watch([session, mode], ([account, theme]) => {
  if (!account?.email) return
  saving = saving.then(async () => {
    if (theme === saved) return
    const response = await fetch(api + 'theme', {
      ...options, method: 'POST', keepalive: true,
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': account.csrf },
      body: JSON.stringify({ theme }),
    })
    if (!response.ok) throw new Error()
    saved = theme
  }).catch(() => { error.value = '外观偏好未能保存到账号，请检查连接后重试。' })
})
onMounted(load)
</script>

<template>
  <main class="account stack" :class="{ narrow: !session?.email }">
    <Card v-if="!session">
      <LoadState v-if="!error" state="loading" />
      <PillButton v-else icon="refresh" @click="load">重新加载</PillButton>
    </Card>
    <template v-else-if="!session.email">
      <Card paper :entrance="0">
        <div class="row spread">
          <div class="stack"><p>{{ session.site }}</p><h1>登录</h1></div>
          <svg viewBox="0 0 92 76" width="92" aria-hidden="true" fill="none" stroke="var(--chart-selected)"
            stroke-width="3.2" stroke-linecap="round" stroke-dasharray="0.01 6">
            <circle cx="46" cy="38" r="34" /><circle cx="46" cy="38" r="28" />
            <path d="M46 49V38a8 8 0 1 1 .1 0" />
          </svg>
        </div>
      </Card>
      <Card :entrance="1">
        <form class="stack" method="post" @submit.prevent="submit">
          <Field v-model.trim="email" label="邮箱" autocomplete="username" inputmode="email" required />
          <Field v-model="password" label="密码" type="password" autocomplete="current-password" required />
          <PillButton icon="arrow" size="large" type="submit" :disabled="!email || !password" :loading="busy">登录</PillButton>
        </form>
      </Card>
    </template>
    <template v-else>
      <div class="row spread">
        <h1>站点概览</h1>
        <PillButton variant="secondary" icon="power" :loading="busy" @click="submit">退出登录</PillButton>
      </div>
      <Card paper :entrance="0">
        <div class="row spread">
          <h2>{{ session.site }}</h2>
          <span>{{ session.mode === 'demo' ? '演示环境' : '正式环境' }}</span>
        </div>
        <p>{{ session.email }}</p>
      </Card>
      <Card :entrance="1">
        <template #title><Icon name="monitor" module />可用性检查</template>
        <div class="row">
          <StatusBadge status="normal" label="已安装" />
          <StatusBadge status="unpaid" label="支付未配置" />
          <StatusBadge status="unpaid" label="上游未配置" />
        </div>
        <p class="secondary">当前无法收款或交付服务。</p>
      </Card>
      <Card :entrance="2">
        <template #title><Icon name="user" module />首次登录建议</template>
        <h3>绑定多因素认证（MFA）</h3>
        <p class="secondary">启用收款、扩展或敏感配置前，请先为管理员账号绑定多因素认证。</p>
        <hr />
        <p>单独离线备份站点根密钥，核对数据库备份与后台任务运行状态。</p>
      </Card>
    </template>
    <p v-if="error" role="alert">{{ error }}</p>
  </main>
</template>

<style scoped>
.account { width: min(100%, 640px); margin: clamp(16px, 5vh, 64px) auto 0 }
.narrow { max-width: 440px; margin-top: clamp(24px, 10vh, 120px) }
.spread { justify-content: space-between }
.paper h2 { font: var(--app-bar-title) }
[role=alert] { color: var(--danger) }
</style>
