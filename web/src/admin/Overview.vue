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
  <div class="row spread">
    <h1>管理概览</h1>
    <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新概览</PillButton>
  </div>

  <Card v-if="failure || !overview">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>

  <template v-else>
    <Card paper :entrance="0">
      <div class="row spread">
        <h2>{{ session?.site }} · 运营态势</h2>
        <span>{{ overview.mode === 'demo' ? '演示环境' : '正式环境' }} · {{ overview.currency }}</span>
      </div>
      <div class="row wrap">
        <StatusBadge status="normal" label="已安装" />
        <StatusBadge :status="overview.paymentConfigured ? 'normal' : 'unpaid'"
          :label="overview.paymentConfigured ? '支付已配置' : '支付未配置'" />
        <StatusBadge :status="overview.upstreamConfigured ? 'normal' : 'unpaid'"
          :label="overview.upstreamConfigured ? '上游已配置' : '上游未配置'" />
        <StatusBadge :status="overview.ledgerFrozen ? 'terminated' : 'normal'"
          :label="overview.ledgerFrozen ? '账本已冻结' : '账本正常'" />
      </div>
    </Card>

    <div class="commerce-grid">
      <Card :entrance="1">
        <template #title><Icon name="order" module />待处理订单</template>
        <template #action>
          <StatusBadge :status="overview.unpaidOrders + overview.pendingDeliveries > 0 ? 'unpaid' : 'normal'"
            :label="overview.unpaidOrders + overview.pendingDeliveries > 0 ? '需关注' : '平稳'" />
        </template>
        <p class="kpi">{{ overview.unpaidOrders + overview.pendingDeliveries }}</p>
        <div class="stack small secondary">
          <div class="row spread"><span>有效未付订单</span><span class="mono">{{ overview.unpaidOrders }}</span></div>
          <div class="row spread"><span>已付待交付 / 核对中</span><span class="mono">{{ overview.pendingDeliveries }}</span></div>
        </div>
        <template #footer>
          <a v-if="has('order.summary')" href="/admin/orders#status=unpaid">筛选待付订单</a>
        </template>
      </Card>

      <Card :entrance="2">
        <template #title><Icon name="alert" module />账本与挂账差错</template>
        <template #action>
          <StatusBadge :status="overview.ledgerFrozen || overview.anomalyPayments > 0 || overview.manualRefunds > 0 ? 'terminated' : 'normal'"
            :label="overview.ledgerFrozen ? '已冻结' : (overview.anomalyPayments + overview.manualRefunds > 0 ? '待查账' : '一致')" />
        </template>
        <p class="kpi">{{ money(overview.suspenseBalanceMinor, overview.currency) }}</p>
        <div class="stack small secondary">
          <div class="row spread"><span>未结异常/挂账收款</span><span class="mono">{{ overview.anomalyPayments }}</span></div>
          <div class="row spread"><span>处理中 / 待人工退款</span><span class="mono">{{ overview.manualRefunds }}</span></div>
        </div>
        <template #footer>
          <a v-if="has('refund.review')" href="/admin/payments">异常款与退款</a>
          <a v-if="has('ledger.reconcile')" href="/admin/ledger">执行对账</a>
        </template>
      </Card>

      <Card :entrance="3">
        <template #title><Icon name="layers" module />任务与发件箱积压</template>
        <template #action>
          <StatusBadge :status="overview.reviewOutbox > 0 ? 'terminated' : overview.backlogJobs > 0 ? 'checking' : 'normal'"
            :label="overview.reviewOutbox > 0 ? '有隔离/待复核' : overview.backlogJobs > 0 ? '排队中' : '畅通'" />
        </template>
        <p class="kpi">{{ overview.backlogJobs + overview.reviewOutbox }}</p>
        <div class="stack small secondary">
          <div class="row spread"><span>待执行 / 运行中任务</span><span class="mono">{{ overview.backlogJobs }}</span></div>
          <div class="row spread"><span>待复核发件箱 / 隔离事件</span><span class="mono">{{ overview.reviewOutbox }}</span></div>
        </div>
        <template #footer>
          <a v-if="has('ledger.reconcile')" href="/admin/ledger">查看任务队列</a>
          <a v-if="has('extensions.manage')" href="/admin/plugins">插件事件队列</a>
        </template>
      </Card>

      <Card :entrance="4">
        <template #title><Icon name="server" module />未决上游操作</template>
        <template #action>
          <StatusBadge :status="overview.manualOperations > 0 || overview.unknownServices > 0 ? 'terminated' : overview.pendingOperations > 0 ? 'checking' : 'normal'"
            :label="overview.manualOperations > 0 ? '待人工处置' : overview.pendingOperations > 0 ? '同步中' : '已收敛'" />
        </template>
        <p class="kpi">{{ overview.pendingOperations + overview.manualOperations }}</p>
        <div class="stack small secondary">
          <div class="row spread"><span>待人工处置操作</span><span class="mono">{{ overview.manualOperations }}</span></div>
          <div class="row spread"><span>运行中实例 / 待核对实例</span><span class="mono">{{ overview.activeServices }} / {{ overview.unknownServices }}</span></div>
        </div>
        <template #footer>
          <a v-if="has('delivery.read') || has('refund.review')" href="/admin/services#tab=manual">进入人工处置</a>
        </template>
      </Card>

      <Card :entrance="5">
        <template #title><Icon name="ticket" module />待处理工单</template>
        <template #action>
          <StatusBadge :status="overview.openTickets > 0 ? 'unpaid' : 'normal'"
            :label="overview.openTickets > 0 ? '待响应' : '已清零'" />
        </template>
        <p class="kpi">{{ overview.openTickets }}</p>
        <div class="stack small secondary">
          <div class="row spread"><span>未分派待处理</span><span class="mono">{{ overview.unassignedTickets }}</span></div>
          <div class="row spread"><span>未关闭工单总数</span><span class="mono">{{ overview.totalOpenTickets }}</span></div>
        </div>
        <template #footer>
          <a v-if="has('ticket.reply') || has('ticket.manage')" href="/admin/tickets#state=open">查看待受理队列</a>
          <a v-if="has('ticket.reply') || has('ticket.manage')" href="/admin/tickets#assignee=unassigned">未分派工单</a>
        </template>
      </Card>

      <Card :entrance="6">
        <template #title><Icon name="inbox" module />当前有效公告</template>
        <template #action>
          <StatusBadge :status="overview.activeAnnouncements > 0 ? 'normal' : 'suspended'"
            :label="overview.activeAnnouncements > 0 ? '生效中' : '无生效'" />
        </template>
        <p class="kpi">{{ overview.activeAnnouncements }}</p>
        <div class="stack small secondary">
          <div class="row spread"><span>其中公开受众（含访客）</span><span class="mono">{{ overview.publicAnnouncements }}</span></div>
          <div class="row spread"><span>定时待发布公告</span><span class="mono">{{ overview.scheduledAnnouncements }}</span></div>
        </div>
        <template #footer>
          <a v-if="has('content.manage')" href="/admin/announcements">管理公告与定时</a>
        </template>
      </Card>
    </div>
  </template>
</template>

<style scoped>
.kpi { font: var(--kpi); font-variant-numeric: tabular-nums; margin: 0 }
</style>
