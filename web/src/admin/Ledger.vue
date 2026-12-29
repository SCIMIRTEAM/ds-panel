<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api, message, session } from '../portal/api'
import { localDate, money } from '../portal/commerce'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import StatusBadge from '../ui/StatusBadge.vue'

const categories = { posting: '分录不平衡', account: '余额快照不符', payment: '付款记录不符', refund: '冲正记录不符', unlinked: '未关联交易' }
const statuses = { queued: '等待执行', running: '执行中', done: '已完成', review: '待处理' }
const events = { 'order.paid': '订单付款', 'wallet.credited': '演示充值', 'order.refunded': '整单冲正' }
type Issue = {
  category: keyof typeof categories; objectId: string; expectedMinor?: string; actualMinor?: string
  reference?: string; requestId?: string
}
type Report = { id: string; requestId: string; checkedAt: string; differences: Issue[] }
type Overview = {
  currency: string; frozen: boolean; walletsMinor: string; salesMinor: string; clearingMinor: string; suspenseMinor: string
  postings: number; runs: Report[]
}
type Job = {
  id: string; eventId: string; type: keyof typeof events; state: keyof typeof statuses; status: keyof typeof statuses
  subscriber: string; attempts: number; runAt: string; leaseUntil?: string; lastError?: string
}

const tab = ref('ledger')
const overview = ref<Overview>()
const jobs = ref<Job[]>([])
const busy = ref(false)
const error = ref('')
const notice = ref('')
const offset = ref(0)
const currency = session.value!.currency

async function load(start = 0, reconcile = false) {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    if (reconcile) {
      const { report } = await api<{ report: Report }>('admin/ledger/reconcile', {})
      notice.value = report.differences.length ? '本次发现 ' + report.differences.length + ' 项差异，资金操作已暂停。' : '本次对账未发现差异。'
    }
    const [ledger, queue] = await Promise.all([
      api<{ overview: Overview }>('admin/ledger'), api<{ jobs: Job[] }>('admin/jobs?offset=' + start),
    ])
    overview.value = ledger.overview
    jobs.value = queue.jobs
    offset.value = start
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
function amount(value?: string) { return value ? money(value, currency) : '—' }
onMounted(() => load())
</script>

<template>
  <header class="page-header">
    <div>
      <h1>账本与对账</h1>
      <p>资金账户快照、分录核对与事件投递队列</p>
    </div>
    <div class="action-row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新数据</PillButton>
    </div>
  </header>

  <Segments v-model="tab" label="账务视图" :options="[{ value: 'ledger', label: '账本概览' }, { value: 'queue', label: '任务队列' }]" />

  <Card v-if="error || !overview">
    <LoadState :state="error ? 'error' : 'loading'" :title="error" @retry="load()" />
  </Card>

  <template v-else-if="tab === 'ledger'">
    <div class="kpi-grid">
      <Card class="kpi-card" :entrance="0">
        <template #title><Icon name="wallet" module />用户余额合计</template>
        <template #action><span class="chip">{{ overview.postings }} 笔交易</span></template>
        <p class="metric-value money-value">{{ amount(overview.walletsMinor) }}</p>
        <p class="kpi-caption">全部用户钱包余额合计快照</p>
      </Card>
      <Card class="kpi-card" :entrance="1">
        <template #title><Icon name="receipt" module />销售待结算</template>
        <p class="metric-value money-value">{{ amount(overview.salesMinor) }}</p>
        <p class="kpi-caption">已入账销售待清算金额 · {{ currency }}</p>
      </Card>
      <Card class="kpi-card" :entrance="2">
        <template #title><Icon name="payment" module />渠道清算</template>
        <p class="metric-value money-value">{{ amount(overview.clearingMinor) }}</p>
        <p class="kpi-caption">支付渠道在途清算资金 · {{ currency }}</p>
      </Card>
      <Card class="kpi-card" :entrance="3">
        <template #title><Icon name="ledger" module />异常款待核对</template>
        <p class="metric-value money-value">{{ amount(overview.suspenseMinor) }}</p>
        <p class="kpi-caption">挂账与异常收款余额 · {{ currency }}</p>
      </Card>
    </div>

    <Card :entrance="1">
      <template #title><Icon name="monitor" module />资金核对</template>
      <template #action><PillButton :loading="busy" icon="check" @click="load(0, true)">执行对账</PillButton></template>
      <p v-if="overview.frozen" role="alert" class="alert-banner">资金操作已暂停。请核对差异来源，修复后重新对账。</p>
      <p v-if="notice" role="status" class="notice-banner">{{ notice }}</p>
      <p class="secondary small">核对 {{ currency }} 分录、账户快照、订单收款与冲正记录。保留最近 10 次结果供查看。</p>

      <LoadState v-if="!overview.runs.length" state="empty" title="暂无对账记录" description="执行对账后，将显示核对结果和请求编号。" />
      <div v-else class="data-table-wrap inner-table admin-card-table">
        <table class="data-table">
          <thead>
            <tr><th>核对时间</th><th>结果</th><th>请求编号</th><th>差异明细</th></tr>
          </thead>
          <tbody>
            <tr v-for="r in overview.runs" :key="r.id">
              <td data-label="核对时间">
                <span class="small">{{ localDate(r.checkedAt) }} · {{ session?.timezone }}</span>
              </td>
              <td data-label="结果">
                <StatusBadge :status="r.differences.length ? 'terminated' : 'normal'" :label="r.differences.length ? r.differences.length + ' 项差异' : '一致'" />
              </td>
              <td data-label="请求编号">
                <span class="mono small secondary">{{ r.requestId }}</span>
              </td>
              <td data-label="差异明细">
                <span v-if="!r.differences.length" class="small secondary">账实相符，无差异项</span>
                <div v-else class="diff-list">
                  <div v-for="d in r.differences" :key="d.category + d.objectId" class="diff-box stack">
                    <strong>{{ categories[d.category] }}</strong>
                    <span class="mono small secondary">对象 {{ d.objectId }}</span>
                    <div class="kv-row small"><span>预期</span><span class="amount diff-amount">{{ amount(d.expectedMinor) }}</span></div>
                    <div class="kv-row small"><span>实际</span><span class="amount diff-amount">{{ amount(d.actualMinor) }}</span></div>
                    <span v-if="d.requestId" class="mono small secondary">记账请求 {{ d.requestId }}</span>
                    <span v-if="d.reference" class="mono small secondary">关联流水 {{ d.reference }}</span>
                  </div>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </Card>
  </template>

  <template v-else>
    <div class="row spread queue-head">
      <h2>发件箱投递</h2><span class="secondary small">待处理任务优先</span>
    </div>
    <Card v-if="!jobs.length"><LoadState state="empty" title="暂无任务" description="充值、支付和冲正入账后将生成投递任务。" /></Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table">
        <thead>
          <tr><th>事件类型</th><th>状态</th><th>投递目标</th><th>事件编号</th><th>投递详情</th></tr>
        </thead>
        <tbody>
          <tr v-for="job in jobs" :key="job.id">
            <td data-label="事件类型">
              <div class="event-cell"><Icon name="layers" :size="16" /><strong>{{ events[job.type] }}</strong></div>
            </td>
            <td data-label="状态">
              <StatusBadge :status="job.status === 'done' ? 'normal' : job.status === 'review' ? 'terminated' : 'checking'" :label="statuses[job.status]" />
            </td>
            <td data-label="投递目标">
              <p class="small">{{ job.subscriber === 'timeline' ? '订单时间线' : job.subscriber === 'delivery' ? '上游交付' : '结算核验' }} · {{ job.attempts }} 次尝试</p>
            </td>
            <td data-label="事件编号">
              <span class="mono small">{{ job.eventId }}</span>
            </td>
            <td data-label="投递详情">
              <details class="job-details">
                <summary>投递详情</summary>
                <div class="stack detail-body">
                  <p class="mono small">任务 {{ job.id }}</p>
                  <p class="small">订阅状态 · {{ statuses[job.state] }}</p>
                  <p class="small">计划执行 · {{ localDate(job.runAt) }}</p>
                  <p v-if="job.leaseUntil" class="small">租约截止 · {{ localDate(job.leaseUntil) }}</p>
                  <p v-if="job.lastError" role="alert" class="small alert-banner">投递失败，请按事件编号核对处理记录。</p>
                </div>
              </details>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="offset || jobs.length === 50" class="pager">
      <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 50)">上一页</PillButton>
      <PillButton variant="secondary" :disabled="busy || jobs.length !== 50" @click="load(offset + 50)">下一页</PillButton>
    </div>
  </template>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.data-table th { white-space: nowrap }
.kpi-card .metric-value { margin: 0; color: var(--heading) }
.money-value { font-size: clamp(1.15rem, 1.5vw, 1.4rem); overflow-wrap: anywhere }
.kpi-caption { margin: 0; font: var(--body-small); color: var(--text-secondary) }

.alert-banner, .notice-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control); font: var(--body);
}
.alert-banner { background: var(--danger-soft); color: var(--danger) }
.notice-banner {
  background: var(--success-soft); color: var(--success);
  border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border));
}

.inner-table { margin-top: var(--space-xs) }
.diff-list { display: grid; gap: var(--space-sm); min-width: 0; text-align: left }
.diff-box { padding: var(--space-md); background: var(--surface-subtle); border-radius: var(--radius-control); border: var(--line) solid var(--border); gap: 6px }
.diff-amount { font-size: .95rem }
.kv-row { display: flex; justify-content: space-between; flex-wrap: wrap; gap: var(--space-sm) }

.event-cell { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-sm); min-width: 0 }
.queue-head h2 { font: var(--section-title) }
.job-details { min-width: 0 }
summary { min-height: var(--touch); cursor: pointer; color: var(--link); font: var(--label) }
.detail-body { padding: var(--space-sm); background: var(--surface-subtle); border-radius: var(--radius-control); text-align: left }
.detail-body p { margin: 0 }
.pager { display: flex; justify-content: space-between; flex-wrap: wrap; gap: var(--space-sm) }
</style>
