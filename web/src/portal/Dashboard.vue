<script setup lang="ts">
import { computed } from 'vue'
import Card from '../ui/Card.vue'
import DotGlobe from '../ui/DotGlobe.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import PluginSlots from '../ui/PluginSlots.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { roles, type State } from './api'
import type { Announcement } from './support'
import AnnouncementList from './AnnouncementList.vue'
import { currencySymbol, displaySiteName, siteInfo, siteLocale } from '../site/settings'

const props = defineProps<{ state: State; announcements: Announcement[] }>()
defineEmits<{ navigate: [tab: 'shop' | 'server'] }>()
const user = computed(() => props.state.account)
const displayName = computed(() => user.value.name || user.value.email.split('@')[0])
const admin = computed(() => user.value.permissions.includes('overview.read'))
const siteName = computed(() => displaySiteName(props.state.site))
const today = computed(() => new Date().toLocaleDateString(siteLocale(), {
  timeZone: siteInfo.value.timezone, year: 'numeric', month: 'long', day: 'numeric', weekday: 'long',
}))
function overview() { location.assign('/admin/overview') }
</script>

<template>
  <PageHeader title="站点概览">
    <template #meta><Icon name="calendar" :size="16" />{{ today }}</template>
  </PageHeader>

  <div class="bento-grid dashboard">
    <section class="hero-banner span-8">
      <DotGlobe class="globe" />
      <div class="site row">
        <Icon name="cloud" :size="20" />
        <strong>{{ siteName }}</strong>
        <span class="chip">{{ state.mode === 'demo' ? '演示环境' : '正式环境' }}</span>
      </div>
      <div class="greeting stack">
        <h2>你好，{{ displayName }}</h2>
        <div class="row">
          <span v-for="role in user.roles" :key="role" class="role">
            <Icon :name="role === 'user' ? 'user' : 'shield'" :size="16" />{{ roles[role] }}
          </span>
        </div>
      </div>
      <div class="action-row">
        <PillButton icon="shop" @click="$emit('navigate', 'shop')">前往商城</PillButton>
        <PillButton icon="server" variant="secondary" @click="$emit('navigate', 'server')">我的服务器</PillButton>
        <PillButton v-if="admin" icon="chart" variant="secondary" @click="overview">管理概览</PillButton>
      </div>
    </section>

    <Card class="span-4 status">
      <template #title><Icon name="activity" module />{{ admin ? '可用性检查' : '账号状态' }}</template>
      <template v-if="admin" #action>
        <a class="icon-action" href="/admin/overview" aria-label="进入管理概览" title="进入管理概览"><Icon name="arrow" /></a>
      </template>
      <div v-if="admin" class="checks">
        <div class="row spread">
          <span><Icon name="monitor" :size="16" />站点</span>
          <StatusBadge status="normal" label="已安装" />
        </div>
        <div class="row spread">
          <span><Icon name="payment" :size="16" />收款渠道</span>
          <StatusBadge :status="state.paymentConfigured ? 'normal' : 'unpaid'"
            :label="state.paymentConfigured ? '支付已配置' : '支付未配置'" />
        </div>
        <div class="row spread">
          <span><Icon name="cloud" :size="16" />资源交付</span>
          <StatusBadge :status="state.upstreamConfigured ? 'normal' : 'unpaid'"
            :label="state.upstreamConfigured ? '上游已配置' : '上游未配置'" />
        </div>
      </div>
      <div v-else class="checks">
        <div class="row spread">
          <span><Icon name="user" :size="16" />当前会话</span><StatusBadge status="normal" label="已登录" />
        </div>
        <div class="row spread">
          <span><Icon name="lock" :size="16" />多因素认证</span>
          <StatusBadge :status="user.mfa ? 'normal' : 'unpaid'" :label="user.mfa ? '已开启' : '未开启'" />
        </div>
        <div class="row spread">
          <span><Icon name="wallet" :size="16" />结算币种</span><strong>{{ currencySymbol(state.currency) }} {{ state.currency }}</strong>
        </div>
      </div>
    </Card>

    <PluginSlots class="span-12" name="portal.dashboard.cards" />

    <Card class="span-8 news">
      <template #title><Icon name="megaphone" module />最新公告</template>
      <template #action><span class="chip total">{{ announcements.length }} 条</span></template>
      <AnnouncementList v-if="announcements.length" :items="announcements" audience />
      <LoadState v-else state="empty" title="暂无公告" />
    </Card>

    <Card class="span-4 security">
      <template #title><Icon name="shield" module />账号安全</template>
      <template v-if="user.permissions.includes('users.read')" #action>
        <HintIcon label="站点安全说明" text="单独离线备份站点根密钥，定期检查数据库备份和后台任务。" />
      </template>
      <div class="stack">
        <h3>{{ user.mfa ? '已绑定多因素认证' : '绑定多因素认证' }}</h3>
        <p>使用验证器登录，离线保存一次性恢复码。</p>
      </div>
      <a href="/account#security">前往安全中心<Icon name="arrow" :size="16" /></a>
    </Card>
  </div>
</template>

<style scoped>
.hero-banner { min-height: 256px; container-type: inline-size }
.globe {
  position: absolute;
  z-index: -1;
  width: min(47%, 350px);
  right: 0;
  top: 49%;
  transform: translateY(-50%);
}
.site { color: var(--paper-secondary); width: fit-content; max-width: 70% }
.site strong { color: var(--on-paper); font: var(--body-strong) }
.site .chip { padding: 2px 9px }
.greeting { max-width: 62% }
.greeting h2 { text-wrap: balance }
.role {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--paper-secondary);
  font: var(--caption);
  background: var(--ripple);
  border-radius: var(--radius-pill);
  padding: 4px 8px;
}
.action-row .primary { --fill: var(--on-paper); --primary-hover: var(--paper-secondary); color: var(--paper) }
.action-row .secondary {
  --fill: var(--ripple);
  --border: transparent;
  --brand-soft: var(--paper-line);
  background: var(--paper);
  color: var(--on-paper);
  border: 1px solid var(--paper-line);
}
.dashboard .status, .dashboard .news { grid-template-rows: auto 1fr }
.status a.icon-action { justify-content: center; color: var(--text-secondary) }
.checks { display: grid; grid-template-rows: repeat(3, 1fr) }
.checks .row { padding-block: var(--space-md) }
.checks .row + .row { border-top: 1px solid var(--border) }
.checks .row > span:first-child { display: inline-flex; align-items: center; gap: var(--space-sm); color: var(--text-secondary) }
.news .total { color: var(--text-secondary); background: var(--surface-subtle) }
.dashboard .security { gap: var(--space-lg); grid-template-rows: auto 1fr auto; max-height: 24rem; min-height: min-content }
.security .stack { gap: 6px; font: var(--body-small); color: var(--text-secondary); line-height: 1.65 }
.security h3 { font: var(--body-strong) }
.security a { gap: var(--space-sm); text-decoration: none; width: fit-content }
@media (hover: hover) and (pointer: fine) {
  .security a:hover { text-decoration: underline }
}
@container (max-width: 680px) {
  .dashboard { grid-template-columns: minmax(0, 1fr) }
}
@media (min-width: 1200px) and (max-width: 1350px) {
  .globe { top: 43% }
}
@media (max-width: 1199px) {
  .hero-banner { gap: var(--space-lg) }
  .globe { width: min(48%, 255px); top: 38%; opacity: .85 }
  .action-row .pill { padding-inline: 13px }
}
@container (max-width: 420px) {
  .role { gap: 4px; padding-inline: 6px }
  .action-row { gap: 6px }
  .action-row .pill { flex: 1 1 auto; padding-inline: 7px }
  .action-row .pill :deep(.content) { gap: 4px }
}
@container (max-width: 310px) {
  .action-row .pill { padding-inline: 5px }
}
</style>
