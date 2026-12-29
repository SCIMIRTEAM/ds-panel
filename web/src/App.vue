<script setup lang="ts">
import { computed, nextTick, reactive, ref } from 'vue'
import InstallWizard from './install/InstallWizard.vue'
import AccountPage from './portal/AccountPage.vue'
import Overview from './demo/Overview.vue'
import FormDemo from './demo/FormDemo.vue'
import ControlDemo from './demo/ControlDemo.vue'
import PaletteDemo from './demo/PaletteDemo.vue'
import StateDemo from './demo/StateDemo.vue'
import { modes, samples } from './demo/samples'
import { siteTheme } from './themes/appearance'
import { mode } from './themes/mode'
import Card from './ui/Card.vue'
import Icon from './ui/Icon.vue'
import LoadState from './ui/LoadState.vue'
import Segments from './ui/Segments.vue'
import Sheet from './ui/Sheet.vue'
import StatusBadge from './ui/StatusBadge.vue'
import SpotlightNav, { tabs, type Tab } from './ui/SpotlightNav.vue'
import Wordmark from './ui/Wordmark.vue'

const diagnostic = document.documentElement.dataset.diagnostic
if (diagnostic) document.title = '站点维护 · DS-Panel'
const installing = ['/install', '/install/'].includes(location.pathname)
const account = ['/login', '/home', '/register', '/recover', '/account', '/admin', '/admin/overview', '/shop', '/orders', '/services', '/tickets', '/admin/orders', '/admin/products', '/admin/services', '/admin/upstreams', '/admin/plugins', '/admin/payments', '/admin/tickets', '/admin/announcements', '/wallet', '/admin/ledger'].includes(location.pathname) || location.pathname.startsWith('/checkout/demo/')
const tab = ref<Tab>('overview')
const title = computed(() => tabs.find(item => item.key === tab.value)!.label)
const scroll = new Map<Tab, number>()
const view = ref<'controls' | 'states' | 'palette'>('controls')
const previews = [
  { label: '基础控件', value: 'controls' },
  { label: '页面状态', value: 'states' },
  { label: '主题令牌', value: 'palette' },
] as const
const settings = ref(false)
const data = ref<'sample' | 'missing'>('sample')
const count = ref<'zero' | 'one' | 'overflow'>('one')
const counts = { zero: 0, one: 1, overflow: 120 }
const filters = reactive({ server: 'all', ticket: 'all' })
const lists = [
  { key: 'server', label: '实例', filter: '7 天内到期' },
  { key: 'ticket', label: '工单', filter: '已终止' },
] as const

async function navigate(key: Tab, expiring?: boolean) {
  if (key === tab.value) return
  scroll.set(tab.value, window.scrollY)
  tab.value = key
  if (expiring) filters.server = 'filtered'
  await nextTick()
  window.scrollTo(0, scroll.get(key) ?? 0)
}
function showTickets() {
  filters.ticket = 'all'
  navigate('ticket')
}
</script>

<template>
  <div class="screen">
    <header class="app-bar">
      <div class="identity row">
        <svg v-if="siteTheme?.mark" width="28" height="28" viewBox="0 0 24 24" aria-hidden="true">
          <path :d="siteTheme.mark.path" :fill="siteTheme.mark.fill" :stroke="siteTheme.mark.stroke" />
        </svg>
        <Wordmark />
        <span>{{ diagnostic ? '站点维护' : installing ? '站点安装' : account ? '站点管理' : '视觉基线' }}</span>
      </div>
      <Segments v-model="mode" class="themes" label="外观模式" :options="modes" />
    </header>
    <main v-if="diagnostic" class="maintenance stack">
      <h1>站点维护</h1>
      <Card>
        <template #title><Icon name="alert" module />安装状态需要核对</template>
        <p class="secondary">诊断编号 {{ diagnostic }}</p>
        <p v-if="diagnostic === 'DS-I305'">目标数据库已有数据，安装已停止。请由本机操作者核对目标及备份。</p>
        <p v-else>请由本机操作者核对站点密钥、数据库连接和安装标记。如安装中断，请先检查待完成批次。</p>
        <a href="/">重新检查站点</a>
      </Card>
    </main>
    <InstallWizard v-else-if="installing" />
    <AccountPage v-else-if="account" />
    <main v-else class="stack">
      <div class="page-heading row">
        <h1 aria-live="polite">{{ title }}</h1>
        <button class="settings row" type="button" aria-haspopup="dialog" @click="settings = true">
          <Icon name="sliders" :size="16" />演示设置
        </button>
      </div>
      <div v-show="tab === 'overview'" class="stack">
        <Overview :missing="data === 'missing'" @navigate="navigate" />
        <div class="preview-heading row">
          <h2>组件预览</h2>
          <Segments v-model="view" label="组件预览" :options="previews" />
        </div>
        <div v-show="view === 'controls'" class="grid">
          <FormDemo />
          <ControlDemo />
        </div>
        <div v-if="view === 'states'" class="grid triple">
          <StateDemo @tickets="showTickets" />
        </div>
        <div v-else-if="view === 'palette'" class="grid triple">
          <PaletteDemo />
        </div>
      </div>
      <div v-for="list in lists" v-show="tab === list.key" :key="list.key" class="stack">
        <Card>
          <template #title>
            <Icon :name="list.key" module />{{ list.label }}示例
          </template>
          <template #action>
            <Segments v-model="filters[list.key]" :label="list.label + '筛选'" :options="[
              { value: 'all', label: '全部' }, { value: 'filtered', label: list.filter },
            ]" />
          </template>
          <LoadState v-if="list.key === 'ticket' && filters.ticket === 'filtered'" state="empty" title="暂无工单"
            description="当前筛选条件下没有工单。" action="查看全部工单" @action="filters.ticket = 'all'" />
          <template v-else>
            <div v-for="row in samples[list.key].filter(r => filters[list.key] === 'all' || r.expiring)"
              :key="row.label" class="sample row">
              {{ row.label }}<StatusBadge :status="row.status" />
            </div>
          </template>
        </Card>
        <ControlDemo v-if="list.key === 'server'" />
      </div>
      <Card v-show="tab === 'shop'">
        <LoadState state="empty" title="暂无商品" description="演示环境尚未添加商品。"
          action="返回概览" @action="navigate('overview')" />
      </Card>
      <Card v-show="tab === 'user'">
        <template #title><Icon name="user" module />外观偏好</template>
        <p class="secondary">外观模式保存在当前浏览器中。选择系统后，页面会跟随设备切换深浅模式。</p>
        <Segments v-model="mode" label="偏好设置" :options="modes" />
      </Card>
    </main>
  </div>
  <SpotlightNav v-if="!diagnostic && !installing && !account" :model-value="tab" :unread="counts[count]" @update:model-value="navigate" />

  <Sheet v-if="!diagnostic && !installing && !account" v-model="settings" title="演示设置">
    <p class="secondary">概览使用本地示例数据。切换显示状态不会发起请求。</p>
    <h3>概览数据</h3>
    <Segments v-model="data" label="概览数据" :options="[
      { value: 'sample', label: '示例值' }, { value: 'missing', label: '缺失值' },
    ]" />
    <h3>工单未读角标</h3>
    <Segments v-model="count" label="工单未读角标" :options="[
      { value: 'zero', label: '无' }, { value: 'one', label: '1' }, { value: 'overflow', label: '120' },
    ]" />
  </Sheet>
</template>

<style scoped>
.maintenance { width: min(100%, 560px); margin: clamp(16px, 10vh, 120px) auto 0 }
.maintenance a { color: var(--link); display: flex; align-items: center; min-height: var(--touch) }
.screen {
  max-width: 1240px;
  margin-inline: auto;
  padding: var(--space-sm) var(--space-xl) calc(var(--space-xxl) + var(--nav-height) + var(--safe-bottom));
}
.app-bar, .page-heading, .preview-heading, .sample {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--space-sm);
}
.app-bar { min-height: var(--app-bar); margin-bottom: var(--space-md) }
.identity span {
  border-left: var(--line) solid var(--field-edge);
  margin-left: 8px;
  padding-left: 16px;
  font: var(--label);
  color: var(--text-secondary);
}
.settings { color: var(--text-secondary); font: var(--label); min-height: var(--touch) }
.preview-heading { margin-top: var(--space-md) }
.preview-heading h2 { font: var(--app-bar-title) }
.grid { display: grid; gap: var(--space-md); grid-template-columns: minmax(0, 1fr) }
.sample { padding-block: var(--space-md); border-top: var(--line) solid var(--divider) }
@media (max-width: 767px) {
  .identity span, .themes :deep(.option-label) { display: none }
  .identity { max-width: calc(100% - 148px) }
  .themes :deep(.option) { min-width: 44px; padding: 0 }
  .app-bar { margin: 0 }
  .preview-heading > .segments { width: 100% }
}
@media (min-width: 768px) {
  .grid { grid-template-columns: repeat(2, minmax(0, 1fr)) }
  .themes { min-width: 252px }
  .preview-heading > .segments { min-width: 304px }
}
@media (min-width: 1200px) {
  .grid { grid-template-columns: repeat(12, minmax(0, 1fr)) }
  .grid > * { grid-column: span 6 }
  .triple > * { grid-column: span 4 }
}
</style>
