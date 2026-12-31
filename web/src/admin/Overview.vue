<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { siteTheme } from '../themes/appearance'
import { resolveAdminTheme } from '../themes/defaults'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { adminPath } from '../portal/adminPath'
import { api, message, session } from '../portal/api'
import { money } from '../portal/commerce'
import type { AdminOverview } from '../portal/support'

const adminTheme = computed(() => resolveAdminTheme(siteTheme.value))
const has = (perm: string) => session.value?.account.permissions.includes(perm)
const overview = ref<AdminOverview>()
const busy = ref(false)
const failure = ref('')

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    overview.value = (await api<{ overview: AdminOverview }>('admin/overview')).overview
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page stack">
    <PageHeader title="管理概览">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      </template>
    </PageHeader>

    <Card v-if="failure || !overview">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>

    <template v-else>
      <section v-if="adminTheme.showHero" class="hero-banner" aria-label="站点运营状态">
        <div class="stack hero-title-block">
          <div class="row">
            <h2>{{ adminTheme.bannerTitle || session?.site }}</h2>
            <span v-if="adminTheme.bannerTitle && session?.site" class="chip">{{ session.site }}</span>
          </div>
          <p v-if="adminTheme.bannerSubtitle" class="secondary">{{ adminTheme.bannerSubtitle }}</p>
        </div>
        <div class="hero-stats">
          <div>
            <span class="secondary">运行环境</span>
            <strong class="hero-stat">{{ overview.mode === 'demo' ? '演示环境' : '正式环境' }}</strong>
          </div>
          <div>
            <span class="secondary">结算币种</span>
            <strong class="hero-stat">{{ overview.currency }}</strong>
          </div>
          <div>
            <span class="secondary">运行中实例</span>
            <strong class="hero-stat">{{ overview.activeServices }}</strong>
          </div>
          <div v-if="overview.version">
            <span class="secondary">当前版本</span>
            <strong class="hero-version mono">{{ overview.version }}</strong>
          </div>
        </div>
        <div v-if="adminTheme.showBadges" class="row">
          <StatusBadge status="normal" label="已安装" />
          <StatusBadge :status="overview.paymentConfigured ? 'normal' : 'unpaid'"
            :label="overview.paymentConfigured ? '支付已配置' : '支付未配置'" />
          <StatusBadge :status="overview.upstreamConfigured ? 'normal' : 'unpaid'"
            :label="overview.upstreamConfigured ? '上游已配置' : '上游未配置'" />
          <StatusBadge :status="overview.ledgerFrozen ? 'terminated' : 'normal'"
            :label="overview.ledgerFrozen ? '账本已冻结' : '账本正常'" />
        </div>
      </section>

      <div v-if="adminTheme.notice" class="admin-notice row">
        <Icon name="info" :size="16" />
        <span>{{ adminTheme.notice }}</span>
      </div>

      <div class="card-grid" :class="'overview-' + adminTheme.overviewVariant">
        <template v-for="(sec, idx) in adminTheme.sections" :key="sec">
          <Card v-if="sec === 'orders'" class="metric-card" :entrance="idx + 1">
            <template #title><Icon name="order" module />待处理订单</template>
            <template #action>
              <StatusBadge :status="overview.unpaidOrders + overview.pendingDeliveries > 0 ? 'unpaid' : 'normal'"
                :label="overview.unpaidOrders + overview.pendingDeliveries > 0 ? '需关注' : '平稳'" />
            </template>
            <div class="metric-body">
              <p class="metric-value">{{ overview.unpaidOrders + overview.pendingDeliveries }}</p>
              <div class="sub-metrics">
                <div class="sub-row"><span>待支付</span><span class="mono">{{ overview.unpaidOrders }}</span></div>
                <div class="sub-row"><span>已付待交付或核对</span><span class="mono">{{ overview.pendingDeliveries }}</span></div>
              </div>
            </div>
            <template #footer>
              <div class="row">
                <a v-if="has('order.summary')" class="action-link" :href="adminPath('orders') + '#status=unpaid'">待付订单<Icon name="right" :size="16" /></a>
              </div>
            </template>
          </Card>

          <Card v-else-if="sec === 'ledger'" class="metric-card" :entrance="idx + 1">
            <template #title><Icon name="ledger" module />异常款与挂账</template>
            <template #action>
              <StatusBadge :status="overview.ledgerFrozen || overview.anomalyPayments > 0 || overview.manualRefunds > 0 ? 'terminated' : 'normal'"
                :label="overview.ledgerFrozen ? '已冻结' : (overview.anomalyPayments + overview.manualRefunds > 0 ? '待查账' : '一致')" />
            </template>
            <div class="metric-body">
              <p class="metric-value">{{ money(overview.suspenseBalanceMinor, overview.currency) }}</p>
              <div class="sub-metrics">
                <div class="sub-row"><span>未结异常款和挂账</span><span class="mono">{{ overview.anomalyPayments }}</span></div>
                <div class="sub-row"><span>处理中或待人工退款</span><span class="mono">{{ overview.manualRefunds }}</span></div>
              </div>
            </div>
            <template #footer>
              <div class="row">
                <a v-if="has('refund.review')" class="action-link" :href="adminPath('payments')">异常款与退款<Icon name="right" :size="16" /></a>
                <a v-if="has('ledger.reconcile')" class="action-link" :href="adminPath('ledger')">执行对账<Icon name="right" :size="16" /></a>
              </div>
            </template>
          </Card>

          <Card v-else-if="sec === 'jobs'" class="metric-card" :entrance="idx + 1">
            <template #title><Icon name="layers" module />任务与发件箱</template>
            <template #action>
              <StatusBadge :status="overview.reviewOutbox > 0 ? 'terminated' : overview.backlogJobs > 0 ? 'checking' : 'normal'"
                :label="overview.reviewOutbox > 0 ? '待复核' : overview.backlogJobs > 0 ? '排队中' : '畅通'" />
            </template>
            <div class="metric-body">
              <p class="metric-value">{{ overview.backlogJobs + overview.reviewOutbox }}</p>
              <div class="sub-metrics">
                <div class="sub-row"><span>排队或执行中</span><span class="mono">{{ overview.backlogJobs }}</span></div>
                <div class="sub-row"><span>待复核或隔离事件</span><span class="mono">{{ overview.reviewOutbox }}</span></div>
              </div>
            </div>
            <template #footer>
              <div class="row">
                <a v-if="has('ledger.reconcile')" class="action-link" :href="adminPath('ledger')">任务队列<Icon name="right" :size="16" /></a>
                <a v-if="has('extensions.manage')" class="action-link" :href="adminPath('plugins')">插件事件队列<Icon name="right" :size="16" /></a>
              </div>
            </template>
          </Card>

          <Card v-else-if="sec === 'operations'" class="metric-card" :entrance="idx + 1">
            <template #title><Icon name="server" module />待处理上游操作</template>
            <template #action>
              <StatusBadge :status="overview.manualOperations > 0 || overview.unknownServices > 0 ? 'terminated' : overview.pendingOperations > 0 ? 'checking' : 'normal'"
                :label="overview.manualOperations > 0 ? '待人工处置' : overview.pendingOperations > 0 ? '同步中' : '已收敛'" />
            </template>
            <div class="metric-body">
              <p class="metric-value">{{ overview.pendingOperations + overview.manualOperations }}</p>
              <div class="sub-metrics">
                <div class="sub-row"><span>待人工处置</span><span class="mono">{{ overview.manualOperations }}</span></div>
                <div class="sub-row"><span>实例运行中 / 待核对</span><span class="mono">{{ overview.activeServices }} / {{ overview.unknownServices }}</span></div>
              </div>
            </div>
            <template #footer>
              <div class="row">
                <a v-if="has('delivery.read') || has('refund.review')" class="action-link" :href="adminPath('services') + '#tab=manual'">人工处置<Icon name="right" :size="16" /></a>
              </div>
            </template>
          </Card>

          <Card v-else-if="sec === 'tickets'" class="metric-card" :entrance="idx + 1">
            <template #title><Icon name="ticket" module />待处理工单</template>
            <template #action>
              <StatusBadge :status="overview.openTickets > 0 ? 'unpaid' : 'normal'"
                :label="overview.openTickets > 0 ? '待响应' : '无待办'" />
            </template>
            <div class="metric-body">
              <p class="metric-value">{{ overview.openTickets }}</p>
              <div class="sub-metrics">
                <div class="sub-row"><span>待处理且未分派</span><span class="mono">{{ overview.unassignedTickets }}</span></div>
                <div class="sub-row"><span>未关闭总数</span><span class="mono">{{ overview.totalOpenTickets }}</span></div>
              </div>
            </div>
            <template #footer>
              <div class="row">
                <a v-if="has('ticket.reply') || has('ticket.manage')" class="action-link" :href="adminPath('tickets') + '#state=open'">待受理工单<Icon name="right" :size="16" /></a>
                <a v-if="has('ticket.reply') || has('ticket.manage')" class="action-link" :href="adminPath('tickets') + '#assignee=unassigned'">未分派工单<Icon name="right" :size="16" /></a>
              </div>
            </template>
          </Card>

          <Card v-else-if="sec === 'announcements'" class="metric-card" :entrance="idx + 1">
            <template #title><Icon name="megaphone" module />生效公告</template>
            <template #action>
              <StatusBadge :status="overview.activeAnnouncements > 0 ? 'normal' : 'suspended'"
                :label="overview.activeAnnouncements > 0 ? '生效中' : '暂无'" />
            </template>
            <div class="metric-body">
              <p class="metric-value">{{ overview.activeAnnouncements }}</p>
              <div class="sub-metrics">
                <div class="sub-row"><span>公开公告</span><span class="mono">{{ overview.publicAnnouncements }}</span></div>
                <div class="sub-row"><span>定时待发布</span><span class="mono">{{ overview.scheduledAnnouncements }}</span></div>
              </div>
            </div>
            <template #footer>
              <div class="row">
                <a v-if="has('content.manage')" class="action-link" :href="adminPath('announcements')">管理公告<Icon name="right" :size="16" /></a>
              </div>
            </template>
          </Card>
        </template>
      </div>
    </template>
  </div>
</template>

<style scoped>
.hero-title-block { gap: var(--space-xs) }
.admin-notice {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--brand-soft);
  border: var(--line) solid var(--border);
  color: var(--link);
  font: var(--label);
  flex-wrap: nowrap;
}
.admin-notice > span { min-width: 0 }
.card-grid.overview-list { grid-template-columns: minmax(0, 1fr) }
@media (min-width: 768px) {
  .card-grid.overview-two-col { grid-template-columns: repeat(2, minmax(0, 1fr)) }
}
@media (min-width: 1200px) {
  .card-grid.overview-two-col { grid-template-columns: repeat(2, minmax(0, 1fr)) }
  .card-grid.overview-list { grid-template-columns: minmax(0, 1fr) }
}
.card-grid .metric-card { container-type: inline-size; grid-template-rows: auto 1fr auto; align-content: stretch }
@container (width < 16rem) {
  .metric-card :deep(header) { flex-direction: column; align-items: flex-start }
}
.metric-body { display: grid; align-content: start; gap: var(--space-md); min-width: 0 }
.hero-stat { font: var(--kpi); color: var(--on-paper); font-variant-numeric: tabular-nums }
.hero-version { font: var(--section-title); font-size: 1.05rem; color: var(--on-paper); overflow-wrap: anywhere }
.hero-stats > div { min-width: 0; display: grid; align-content: start; gap: var(--space-xs) }

.metric-card .metric-value { color: var(--heading) }
.sub-metrics { display: grid; border-top: var(--line) solid var(--divider); margin-top: var(--space-xs) }
.sub-row {
  display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap;
  gap: var(--space-xs) var(--space-md); padding-block: var(--space-sm);
  font: var(--body-small); color: var(--text-secondary);
}
.sub-row + .sub-row { border-top: var(--line) solid var(--divider) }
.sub-row .mono { font: var(--code); color: var(--text-primary); font-variant-numeric: tabular-nums }
.action-link {
  display: inline-flex; align-items: center; gap: var(--space-xs); min-width: 0; max-width: 100%;
  min-height: var(--small-control-height); padding: var(--space-xs) var(--space-md); border-radius: var(--radius-pill);
  background: var(--brand-soft); color: var(--link); font: var(--label);
  text-decoration: none; transition: background-color var(--selection) ease;
}
.action-link:hover { background: color-mix(in srgb, var(--brand-soft) 65%, var(--brand-primary) 12%); text-decoration: none }
</style>
