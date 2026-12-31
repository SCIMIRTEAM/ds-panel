<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { siteTheme } from '../themes/appearance'
import { resolveHomeTheme } from '../themes/defaults'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import PluginSlots from '../ui/PluginSlots.vue'
import DotGlobe from '../ui/DotGlobe.vue'
import SiteBrand from '../ui/SiteBrand.vue'
import ThemeSwitcher from '../ui/ThemeSwitcher.vue'
import SiteFooter from '../site/SiteFooter.vue'
import { displaySiteName, siteInfo } from '../site/settings'
import AnnouncementList from './AnnouncementList.vue'
import { api, message, type State } from './api'
import type { Announcement } from './support'

const props = defineProps<{ state: State; admin?: boolean }>()
const emit = defineEmits<{ authenticated: [] }>()
const announcements = ref<Announcement[]>([])
onMounted(async () => {
  try {
    announcements.value = (await api<{ announcements: Announcement[] }>('announcements')).announcements
  } catch { /* non-blocking public announcements */ }
})
const home = computed(() => resolveHomeTheme(siteTheme.value))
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
const brandName = computed(() => displaySiteName(props.state.site))
const isLoginView = computed(() => !register && !recover && !challenge.value)
const title = computed(() => register ? '创建账号' : recover ? '重设密码' : challenge.value ? '二步验证' : props.admin ? '管理后台登录' : (home.value.formTitle || '登录'))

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
    if (props.admin) emit('authenticated')
    else location.replace('/home')
  } catch (e) {
    error.value = e instanceof Error && e.message === 'invalid_credentials' && isLoginView.value
      ? '邮箱或密码不正确。' : message(e)
  } finally {
    code.value = password.value = confirm.value = ''
    busy.value = false
  }
}
</script>

<template>
  <template v-for="section in home.sections" :key="section">
    <div v-if="section === 'notice' && home.notice" class="public-notice row" :class="'variant-' + home.variant">
      <Icon name="megaphone" :size="16" />
      <span>{{ home.notice }}</span>
    </div>

    <div v-else-if="section === 'access'" class="access-panel" :class="'variant-' + home.variant">
      <div class="showcase hero-banner">
        <div class="showcase-brand row">
          <SiteBrand />
          <span class="chip mode-chip">{{ state.mode === 'demo' ? '演示环境' : '正式环境' }}</span>
        </div>
        <div class="stack site-block">
          <strong>{{ home.headline || brandName }}</strong>
          <p class="showcase-desc">{{ (home.subtitle && home.subtitle !== '云服务控制台') ? home.subtitle : (siteInfo.subtitle || home.subtitle || '云服务控制台') }}</p>
        </div>
        <DotGlobe v-if="home.showGlobe" class="globe" />
        <div v-if="home.showStatus" class="showcase-status">
          <div class="status-item"><span>服务门户</span><strong>在线运行</strong></div>
          <div class="status-item"><span>自助注册</span><strong>{{ state.registration ? '已开放' : '已关闭' }}</strong></div>
          <div class="status-item"><span>服务动态</span><strong>{{ announcements.length }} 条</strong></div>
        </div>
      </div>
      <div class="page stack form-panel">
        <div class="tools">
          <SiteBrand />
          <ThemeSwitcher />
        </div>
        <div v-if="home.variant === 'centered' && (home.headline || home.subtitle !== '云服务控制台')" class="centered-banner hero-banner">
          <div class="row spread">
            <strong>{{ home.headline || state.site }}</strong>
            <span class="chip mode-chip">{{ state.mode === 'demo' ? '演示环境' : '正式环境' }}</span>
          </div>
          <p class="showcase-desc">{{ home.subtitle }}</p>
        </div>
        <PageHeader :title="title">
          <template #meta><span class="site-name">{{ brandName }}</span></template>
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
        <div class="row spread">
          <a v-if="register || recover" href="/login">返回登录</a>
          <PillButton v-else-if="challenge" variant="ghost" @click="challenge = false; error = ''">重新输入密码</PillButton>
          <template v-else>
            <a v-if="!admin && state.registration" href="/register">注册账号</a>
            <a v-if="!admin" href="/recover">找回密码</a>
          </template>
        </div>
      </div>
    </div>

    <div v-else-if="section === 'highlights' && home.highlights.length" class="public-highlights" :class="'variant-' + home.variant">
      <Card v-for="(item, idx) in home.highlights" :key="item.title + idx" class="highlight-card">
        <template #title><Icon :name="item.icon || 'layers'" module />{{ item.title }}</template>
        <p class="secondary small">{{ item.description }}</p>
      </Card>
    </div>

    <Card v-else-if="section === 'announcements' && home.showAnnouncements && announcements.length" class="public-news" :class="'variant-' + home.variant">
      <template #title><Icon name="megaphone" module />公开公告</template>
      <AnnouncementList :items="announcements" />
    </Card>
  </template>

  <PluginSlots class="public-slots" :class="'variant-' + home.variant" name="home.access.footer" />
  <SiteFooter v-if="!admin" />
</template>

<style scoped>
.access-panel, .public-news, .public-notice, .public-highlights, .public-slots { width: min(100%, 500px) }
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
.public-notice {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--brand-soft);
  border: var(--line) solid var(--border);
  color: var(--link);
  font: var(--label);
  flex-wrap: nowrap;
}
.public-notice > span { min-width: 0 }
.public-highlights {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-md);
}
.centered-banner {
  padding: var(--space-lg);
  gap: var(--space-sm);
  border-radius: var(--radius-control);
}
.centered-banner strong { font: var(--section-title); color: var(--on-paper) }
.centered-banner .showcase-desc { color: var(--paper-secondary); font: var(--body-small) }

/* Stacked variant: showcase banner visible on both mobile and desktop */
.access-panel.variant-stacked .showcase {
  --mark-accent: var(--chart-selected);
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  align-content: space-between;
  gap: var(--space-md);
  padding: var(--card-padding);
  border-radius: 0;
  margin: 0;
  min-height: 0;
}
.access-panel.variant-stacked .showcase-brand { justify-content: space-between; gap: var(--space-md) }
.access-panel.variant-stacked .showcase-brand .site-brand { color-scheme: dark }
.access-panel.variant-stacked .tools { justify-content: end }
.access-panel.variant-stacked .tools .site-brand,
.access-panel.variant-stacked .site-name { display: none }
.access-panel.variant-stacked .site-block { position: relative; z-index: 1; gap: var(--space-xs) }
.access-panel.variant-stacked .site-block strong { font: 600 clamp(1.35rem, 2.2vw, 1.95rem)/1.25 var(--sans); color: var(--on-paper) }
.access-panel.variant-stacked .showcase-desc { color: var(--paper-secondary); font: var(--body-small) }
.access-panel.variant-stacked .globe {
  position: absolute;
  right: -24px;
  top: 50%;
  transform: translateY(-50%);
  width: min(46%, 220px);
  opacity: .42;
  pointer-events: none;
}
.access-panel.variant-stacked .showcase-status {
  position: relative;
  z-index: 1;
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--space-sm);
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-control);
  background: color-mix(in srgb, var(--paper) 78%, transparent);
  border: var(--line) solid var(--paper-line);
}
.access-panel.variant-stacked .status-item { display: grid; gap: 2px; min-width: 0 }
.access-panel.variant-stacked .status-item span { color: var(--paper-secondary); font: var(--caption) }
.access-panel.variant-stacked .status-item strong { color: var(--on-paper); font: var(--label) }

@media (hover: hover) and (pointer: fine) {
  .form-panel a:hover { text-decoration: underline }
}
@media (max-width: 767px) {
  .tools .site-brand { max-width: 136px }
}
@media (min-width: 768px) {
  .public-highlights.variant-stacked,
  .public-highlights.variant-split,
  .public-highlights.variant-split-reverse {
    grid-template-columns: repeat(auto-fit, minmax(min(220px, 100%), 1fr));
  }
}
@media (min-width: 1024px) {
  .access-panel:not(.variant-centered),
  .public-news:not(.variant-centered),
  .public-notice:not(.variant-centered),
  .public-highlights:not(.variant-centered),
  .public-slots:not(.variant-centered) { width: min(100%, 980px) }

  .access-panel.variant-centered,
  .public-news.variant-centered,
  .public-notice.variant-centered,
  .public-highlights.variant-centered,
  .public-slots.variant-centered { width: min(100%, 560px) }

  .access-panel.variant-split,
  .access-panel.variant-split-reverse { grid-template-columns: minmax(0, 1.05fr) minmax(0, 1fr) }
  .access-panel.variant-split-reverse .showcase { order: 2 }
  .access-panel.variant-split-reverse .form-panel { order: 1 }

  .access-panel.variant-split .tools,
  .access-panel.variant-split-reverse .tools { justify-content: end }
  .access-panel.variant-split .tools .site-brand,
  .access-panel.variant-split .site-name,
  .access-panel.variant-split-reverse .tools .site-brand,
  .access-panel.variant-split-reverse .site-name { display: none }

  .access-panel.variant-split .showcase,
  .access-panel.variant-split-reverse .showcase {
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
  .access-panel.variant-split .globe,
  .access-panel.variant-split-reverse .globe {
    justify-self: end;
    align-self: end;
    width: min(76%, 340px);
    margin-right: calc(-1 * var(--card-padding) - 6%);
    opacity: .72;
  }
  .access-panel.variant-stacked .showcase {
    padding: clamp(24px, 3vw, 36px);
    gap: var(--space-lg);
  }
  .access-panel.variant-stacked .globe { width: 280px; right: 12px; opacity: .62 }
  .access-panel.variant-stacked .form-panel {
    width: min(100%, 540px);
    margin-inline: auto;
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
