<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import DotGlobe from '../ui/DotGlobe.vue'
import SiteBrand from '../ui/SiteBrand.vue'
import ThemeSwitcher from '../ui/ThemeSwitcher.vue'
import AnnouncementList from './AnnouncementList.vue'
import { api, message, type State } from './api'
import type { Announcement } from './support'

const props = defineProps<{ state: State; admin?: boolean }>()
const emit = defineEmits<{ authenticated: [] }>()
const announcements = ref<Announcement[]>([])
onMounted(async () => {
  if (props.admin) return
  try {
    announcements.value = (await api<{ announcements: Announcement[] }>('announcements')).announcements
  } catch { /* non-blocking public announcements */ }
})
const register = !props.admin && location.pathname === '/register'
const recover = !props.admin && location.pathname === '/recover'
const challenge = ref(!register && !recover && props.state.challenge)
const email = ref('')
const password = ref('')
const confirm = ref('')
const code = ref('')
const busy = ref(false)
const error = ref('')
const result = ref('')
const title = computed(() =>
  register ? '创建账号' : recover ? '重设密码' : challenge.value ? '二步验证' : props.admin ? '管理后台登录' : '登录',
)

async function submit() {
  if (busy.value) return
  error.value = ''
  busy.value = true
  try {
    if (challenge.value) {
      await api('auth/challenge', { code: code.value.trim() })
    } else if (register || recover) {
      await api(register ? 'auth/register' : 'auth/recover', {
        email: email.value, password: password.value, confirm: confirm.value, code: code.value.trim(),
      })
      result.value = register ? '注册请求已处理，请用邮箱登录。' : '密码已更新，请重新登录。'
      return
    } else {
      const response = await api<{ challenge?: boolean }>('auth/login', { email: email.value, password: password.value })
      if (response.challenge) {
        challenge.value = true
        return
      }
    }
    if (props.admin) {
      emit('authenticated')
      return
    }
    location.replace('/home')
  } catch (e) {
    error.value = e instanceof Error && e.message === 'invalid_credentials' && !register && !recover && !challenge.value
      ? '邮箱或密码不正确。' : message(e)
  } finally {
    code.value = password.value = confirm.value = ''
    busy.value = false
  }
}
</script>

<template>
  <div class="access-panel">
    <div class="showcase hero-banner">
      <div class="showcase-brand row">
        <SiteBrand />
        <span class="chip mode-chip">{{ state.mode === 'demo' ? '演示环境' : '正式环境' }}</span>
      </div>
      <div class="stack site-block">
        <strong>{{ state.site }}</strong>
        <p class="showcase-desc">{{ admin ? '管理后台' : '云服务控制台' }}</p>
      </div>
      <DotGlobe class="globe" />
      <div class="showcase-status">
        <div class="status-item"><span>{{ admin ? '管理入口' : '服务门户' }}</span><strong>在线运行</strong></div>
        <div v-if="!admin" class="status-item"><span>自助注册</span><strong>{{ state.registration ? '已开放' : '已关闭' }}</strong></div>
        <div v-else class="status-item"><span>访问隔离</span><strong>已启用</strong></div>
        <div v-if="!admin" class="status-item"><span>服务动态</span><strong>{{ announcements.length }} 条</strong></div>
        <div v-else class="status-item"><span>身份复核</span><strong>按操作校验</strong></div>
      </div>
    </div>
    <div class="page stack form-panel">
      <div class="tools">
        <SiteBrand />
        <ThemeSwitcher />
      </div>
      <PageHeader :title="title">
        <template #meta><span class="site-name">{{ state.site }}</span></template>
      </PageHeader>
      <p v-if="result" role="status">{{ result }}</p>
      <p v-else-if="register && !state.registration">站点已关闭注册。</p>
      <form v-else class="stack" method="post" @submit.prevent="submit">
        <template v-if="challenge">
          <p class="form-help">请在 5 分钟内输入 6 位动态码或恢复码。</p>
          <Field v-model="code" icon="key" label="动态码或恢复码" type="password" autocomplete="one-time-code" required />
        </template>
        <template v-else>
          <p v-if="recover" class="form-help">请向管理员获取一次性恢复令牌，15 分钟内有效。</p>
          <Field v-model.trim="email" icon="mail" label="邮箱" autocomplete="username" inputmode="email" required />
          <Field v-if="recover" v-model="code" icon="key" label="恢复令牌" type="password" autocomplete="off" required />
          <Field v-model="password" :password-rules="register || recover" icon="lock" :label="recover ? '新密码' : '密码'" type="password"
            :autocomplete="register || recover ? 'new-password' : 'current-password'" required />
          <Field v-if="register || recover" v-model="confirm" icon="lock" label="确认密码" type="password" autocomplete="new-password" required />
        </template>
        <p v-if="error" role="alert">{{ error }}</p>
        <div class="form-actions">
          <PillButton icon="arrow" type="submit" :disabled="challenge ? !code : !email || !password" :loading="busy">
            {{ challenge ? '验证并登录' : title }}
          </PillButton>
        </div>
      </form>
      <div v-if="!admin || challenge" class="row spread">
        <a v-if="register || recover" href="/login">返回登录</a>
        <PillButton v-else-if="challenge" variant="ghost" @click="challenge = false; error = ''">重新输入密码</PillButton>
        <template v-else-if="!admin">
          <a v-if="state.registration" href="/register">注册账号</a>
          <a href="/recover">找回密码</a>
        </template>
      </div>
    </div>
  </div>
  <Card v-if="announcements.length" class="public-news">
    <template #title><Icon name="megaphone" module />公开公告</template>
    <AnnouncementList :items="announcements" />
  </Card>
</template>

<style scoped>
.access-panel, .public-news { width: min(100%, 500px) }
.access-panel {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  background: var(--surface);
  border-radius: var(--radius-card);
  border: var(--line) solid var(--border);
  box-shadow: var(--raised);
  overflow: hidden;
}
.showcase { display: none }
.form-panel { padding: var(--card-padding) }
.tools { display: flex; justify-content: space-between; align-items: center; gap: var(--space-sm) }
.site-name { color: var(--text-secondary); font: var(--label) }
.form-actions .pill { width: 100% }
.form-panel a { text-decoration: none }
.form-panel [role=status] {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--success-soft);
  color: var(--success) !important;
  font: var(--body-strong);
  line-height: 1.5;
}
@media (hover: hover) and (pointer: fine) {
  .form-panel a:hover { text-decoration: underline }
}
@media (max-width: 767px) {
  .tools .site-brand { max-width: 136px }
}
@media (min-width: 1024px) {
  .access-panel, .public-news { width: min(100%, 980px) }
  .access-panel { grid-template-columns: minmax(0, 1.05fr) minmax(0, 1fr) }
  .tools { justify-content: end }
  .tools .site-brand, .site-name { display: none }
  .showcase {
    --mark-accent: var(--chart-selected);
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    align-content: space-between;
    padding: var(--card-padding);
    border-radius: 0;
    margin: 0;
    min-height: 540px;
  }
  .showcase-brand { justify-content: space-between; gap: var(--space-md) }
  .showcase-brand .site-brand { color-scheme: dark }
  .mode-chip { flex: none }
  .site-block { position: relative; z-index: 1; gap: var(--space-sm); max-width: 90% }
  .site-block strong { font: 600 clamp(1.5rem, 2.4vw, 2.1rem)/1.25 var(--sans); color: var(--on-paper) }
  .showcase-desc { color: var(--paper-secondary); font: var(--body-small); letter-spacing: .04em }
  .globe {
    justify-self: end;
    align-self: end;
    width: min(76%, 340px);
    margin-right: calc(-1 * var(--card-padding) - 6%);
    opacity: .72;
  }
  .showcase-status {
    position: relative;
    z-index: 1;
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: var(--space-md);
    padding: var(--space-md) var(--space-lg);
    border-radius: var(--radius-control);
    background: color-mix(in srgb, var(--paper) 78%, transparent);
    border: var(--line) solid var(--paper-line);
  }
  .status-item { display: grid; gap: 4px; min-width: 0 }
  .status-item span { color: var(--paper-secondary); font: var(--caption) }
  .status-item strong { color: var(--on-paper); font: var(--body-strong) }
  .form-panel { justify-content: center }
}
</style>
