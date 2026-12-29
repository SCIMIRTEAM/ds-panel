<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message, session } from '../portal/api'
import { money } from '../portal/commerce'
import type { AdminOverview } from '../portal/support'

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
  <header class="page-header">
    <div>
      <h1>管理概览</h1>
      <p>站点核心队列、资金账本与上游交付实时态势</p>
    </div>
    <div class="action-row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新概览</PillButton>
    </div>
  </header>

  <Card v-if="failure || !overview">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>

  <template v-else>
    <section class="hero-banner" aria-label="站点运营状态">
      <div class="hero-top">
        <span class="eyebrow">SITE OPERATIONS · 实时态势</span>
        <h2>{{ session?.site }} · 运营态势</h2>
        <p class="hero-desc">核心安装、支付通道、上游适配与账本状态集中巡检</p>
      </div>
      <div class="hero-stats">
        <div>
          <span class="eyebrow">运行环境</span>
          <strong class="hero-stat">{{ overview.mode === 'demo' ? '演示环境' : '正式环境' }}</strong>
        </div>
        <div>
          <span class="eyebrow">结算币种</span>
          <strong class="hero-stat mono">{{ overview.currency }}</strong>
        </div>
        <div>
          <span class="eyebrow">运行中实例</span>
          <strong class="hero-stat mono">{{ overview.activeServices }}</strong>
        </div>
      </div>
      <div class="hero-badges">
        <StatusBadge status="normal" label="已安装" />
        <StatusBadge :status="overview.paymentConfigured ? 'normal' : 'unpaid'"
          :label="overview.paymentConfigured ? '支付已配置' : '支付未配置'" />
        <StatusBadge :status="overview.upstreamConfigured ? 'normal' : 'unpaid'"
          :label="overview.upstreamConfigured ? '上游已配置' : '上游未配置'" />
        <StatusBadge :status="overview.ledgerFrozen ? 'terminated' : 'normal'"
          :label="overview.ledgerFrozen ? '账本已冻结' : '账本正常'" />
      </div>
    </section>

    <div class="kpi-grid">
      <Card class="metric-card" :entrance="1">
        <template #title><Icon name="order" module />待处理订单</template>
        <template #action>
          <StatusBadge :status="overview.unpaidOrders + overview.pendingDeliveries > 0 ? 'unpaid' : 'normal'"
            :label="overview.unpaidOrders + overview.pendingDeliveries > 0 ? '需关注' : '平稳'" />
        </template>
        <div class="metric-body">
          <p class="metric-value">{{ overview.unpaidOrders + overview.pendingDeliveries }}</p>
        <div class="sub-metrics">
          <div class="sub-row"><span>有效未付订单</span><span class="mono">{{ overview.unpaidOrders }}</span></div>
          <div class="sub-row"><span>已付待交付 / 核对中</span><span class="mono">{{ overview.pendingDeliveries }}</span></div>
        </div>
        </div>
        <template #footer>
          <div class="metric-links">
            <a v-if="has('order.summary')" class="action-link" href="/admin/orders#status=unpaid">筛选待付订单<Icon name="right" :size="14" /></a>
          </div>
        </template>
      </Card>

      <Card class="metric-card" :entrance="2">
        <template #title><Icon name="ledger" module />账本与挂账差错</template>
        <template #action>
          <StatusBadge :status="overview.ledgerFrozen || overview.anomalyPayments > 0 || overview.manualRefunds > 0 ? 'terminated' : 'normal'"
            :label="overview.ledgerFrozen ? '已冻结' : (overview.anomalyPayments + overview.manualRefunds > 0 ? '待查账' : '一致')" />
        </template>
        <div class="metric-body">
          <p class="metric-value money-value">{{ money(overview.suspenseBalanceMinor, overview.currency) }}</p>
        <div class="sub-metrics">
          <div class="sub-row"><span>未结异常/挂账收款</span><span class="mono">{{ overview.anomalyPayments }}</span></div>
          <div class="sub-row"><span>处理中 / 待人工退款</span><span class="mono">{{ overview.manualRefunds }}</span></div>
        </div>
        </div>
        <template #footer>
          <div class="metric-links">
            <a v-if="has('refund.review')" class="action-link" href="/admin/payments">异常款与退款<Icon name="right" :size="14" /></a>
            <a v-if="has('ledger.reconcile')" class="action-link" href="/admin/ledger">执行对账<Icon name="right" :size="14" /></a>
          </div>
        </template>
      </Card>

      <Card class="metric-card" :entrance="3">
        <template #title><Icon name="layers" module />任务与发件箱积压</template>
        <template #action>
          <StatusBadge :status="overview.reviewOutbox > 0 ? 'terminated' : overview.backlogJobs > 0 ? 'checking' : 'normal'"
            :label="overview.reviewOutbox > 0 ? '有隔离/待复核' : overview.backlogJobs > 0 ? '排队中' : '畅通'" />
        </template>
        <div class="metric-body">
          <p class="metric-value">{{ overview.backlogJobs + overview.reviewOutbox }}</p>
        <div class="sub-metrics">
          <div class="sub-row"><span>待执行 / 运行中任务</span><span class="mono">{{ overview.backlogJobs }}</span></div>
          <div class="sub-row"><span>待复核发件箱 / 隔离事件</span><span class="mono">{{ overview.reviewOutbox }}</span></div>
        </div>
        </div>
        <template #footer>
          <div class="metric-links">
            <a v-if="has('ledger.reconcile')" class="action-link" href="/admin/ledger">查看任务队列<Icon name="right" :size="14" /></a>
            <a v-if="has('extensions.manage')" class="action-link" href="/admin/plugins">插件事件队列<Icon name="right" :size="14" /></a>
          </div>
        </template>
      </Card>

      <Card class="metric-card" :entrance="4">
        <template #title><Icon name="server" module />未决上游操作</template>
        <template #action>
          <StatusBadge :status="overview.manualOperations > 0 || overview.unknownServices > 0 ? 'terminated' : overview.pendingOperations > 0 ? 'checking' : 'normal'"
            :label="overview.manualOperations > 0 ? '待人工处置' : overview.pendingOperations > 0 ? '同步中' : '已收敛'" />
        </template>
        <div class="metric-body">
          <p class="metric-value">{{ overview.pendingOperations + overview.manualOperations }}</p>
        <div class="sub-metrics">
          <div class="sub-row"><span>待人工处置操作</span><span class="mono">{{ overview.manualOperations }}</span></div>
          <div class="sub-row"><span>运行中实例 / 待核对实例</span><span class="mono">{{ overview.activeServices }} / {{ overview.unknownServices }}</span></div>
        </div>
        </div>
        <template #footer>
          <div class="metric-links">
            <a v-if="has('delivery.read') || has('refund.review')" class="action-link" href="/admin/services#tab=manual">进入人工处置<Icon name="right" :size="14" /></a>
          </div>
        </template>
      </Card>

      <Card class="metric-card" :entrance="5">
        <template #title><Icon name="ticket" module />待处理工单</template>
        <template #action>
          <StatusBadge :status="overview.openTickets > 0 ? 'unpaid' : 'normal'"
            :label="overview.openTickets > 0 ? '待响应' : '已清零'" />
        </template>
        <div class="metric-body">
          <p class="metric-value">{{ overview.openTickets }}</p>
        <div class="sub-metrics">
          <div class="sub-row"><span>未分派待处理</span><span class="mono">{{ overview.unassignedTickets }}</span></div>
          <div class="sub-row"><span>未关闭工单总数</span><span class="mono">{{ overview.totalOpenTickets }}</span></div>
        </div>
        </div>
        <template #footer>
          <div class="metric-links">
            <a v-if="has('ticket.reply') || has('ticket.manage')" class="action-link" href="/admin/tickets#state=open">查看待受理队列<Icon name="right" :size="14" /></a>
            <a v-if="has('ticket.reply') || has('ticket.manage')" class="action-link" href="/admin/tickets#assignee=unassigned">未分派工单<Icon name="right" :size="14" /></a>
          </div>
        </template>
      </Card>

      <Card class="metric-card" :entrance="6">
        <template #title><Icon name="megaphone" module />当前有效公告</template>
        <template #action>
          <StatusBadge :status="overview.activeAnnouncements > 0 ? 'normal' : 'suspended'"
            :label="overview.activeAnnouncements > 0 ? '生效中' : '无生效'" />
        </template>
        <div class="metric-body">
          <p class="metric-value">{{ overview.activeAnnouncements }}</p>
        <div class="sub-metrics">
          <div class="sub-row"><span>其中公开受众（含访客）</span><span class="mono">{{ overview.publicAnnouncements }}</span></div>
          <div class="sub-row"><span>定时待发布公告</span><span class="mono">{{ overview.scheduledAnnouncements }}</span></div>
        </div>
        </div>
        <template #footer>
          <div class="metric-links">
            <a v-if="has('content.manage')" class="action-link" href="/admin/announcements">管理公告与定时<Icon name="right" :size="14" /></a>
          </div>
        </template>
      </Card>
    </div>
  </template>
</template>

<style scoped>
.kpi-grid .metric-card { grid-template-rows: auto 1fr auto; align-content: stretch }
.metric-body { display: grid; align-content: start; gap: var(--space-md); min-width: 0 }
.hero-banner { align-content: start }
.hero-top { display: grid; gap: var(--space-sm); min-width: 0 }
.hero-top .eyebrow { color: var(--paper-secondary) }
.hero-desc { color: var(--paper-secondary); font: var(--body) }
.hero-stat { font: var(--kpi); color: var(--on-paper); font-variant-numeric: tabular-nums }
.hero-stats .eyebrow { color: var(--paper-secondary) }
.hero-stats > div { min-width: 0 }
.hero-badges { display: flex; flex-wrap: wrap; gap: var(--space-sm); min-width: 0 }

.metric-card .metric-value { margin: 0; color: var(--heading) }
.money-value { font-size: clamp(1.125rem, 1.6vw, 1.4rem); overflow-wrap: anywhere }
.sub-metrics { display: grid; border-top: var(--line) solid var(--divider); margin-top: var(--space-xs) }
.sub-row {
  display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap;
  gap: var(--space-xs) var(--space-md); padding-block: var(--space-sm);
  font: var(--body-small); color: var(--text-secondary);
}
.sub-row + .sub-row { border-top: var(--line) solid var(--divider) }
.sub-row .mono { font: var(--code); color: var(--text-primary); font-variant-numeric: tabular-nums }
.metric-links { display: flex; flex-wrap: wrap; gap: var(--space-sm); width: 100%; min-width: 0 }
.action-link {
  display: inline-flex; align-items: center; gap: 4px; min-width: 0; max-width: 100%;
  min-height: 38px; padding: 4px 12px; border-radius: var(--radius-pill);
  background: var(--brand-soft); color: var(--link); font: var(--label);
  text-decoration: none; transition: background-color var(--selection) ease;
}
.action-link:hover { background: color-mix(in srgb, var(--brand-soft) 65%, var(--brand-primary) 12%); text-decoration: none }
</style>
