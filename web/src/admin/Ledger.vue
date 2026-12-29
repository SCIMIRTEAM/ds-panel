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
  <div class="row spread">
    <h1>账本与对账</h1>
    <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新数据</PillButton>
  </div>
  <Segments v-model="tab" label="账务视图" :options="[{ value: 'ledger', label: '账本概览' }, { value: 'queue', label: '任务队列' }]" />
  <Card v-if="error || !overview">
    <LoadState :state="error ? 'error' : 'loading'" :title="error" @retry="load()" />
  </Card>
  <template v-else-if="tab === 'ledger'">
    <Card paper :entrance="0">
      <div class="row spread"><h2>用户余额合计</h2><span>{{ overview.postings }} 笔交易</span></div>
      <div class="amount kpi">{{ amount(overview.walletsMinor) }}</div>
      <div class="row spread"><span>销售待结算</span><span class="amount">{{ amount(overview.salesMinor) }}</span></div>
      <div class="row spread"><span>渠道清算</span><span class="amount">{{ amount(overview.clearingMinor) }}</span></div>
      <div class="row spread"><span>异常款待核对</span><span class="amount">{{ amount(overview.suspenseMinor) }}</span></div>
    </Card>
    <Card :entrance="1">
      <template #title><Icon name="monitor" module />资金核对</template>
      <template #action><PillButton :loading="busy" icon="check" @click="load(0, true)">执行对账</PillButton></template>
      <p v-if="overview.frozen" role="alert">资金操作已暂停。请核对差异来源，修复后重新对账。</p>
      <p v-if="notice" role="status">{{ notice }}</p>
      <p class="secondary">核对 {{ currency }} 分录、账户快照、订单收款与冲正记录。保留最近 10 次结果供查看。</p>
      <LoadState v-if="!overview.runs.length" state="empty" title="暂无对账记录" description="执行对账后，将显示核对结果和请求编号。" />
      <article v-for="r in overview.runs" :key="r.id" class="stack detail">
        <div class="row spread">
          <strong>{{ localDate(r.checkedAt) }} · {{ session?.timezone }}</strong>
          <StatusBadge :status="r.differences.length ? 'terminated' : 'normal'" :label="r.differences.length ? r.differences.length + ' 项差异' : '一致'" />
        </div>
        <span class="mono secondary">请求编号 {{ r.requestId }}</span>
        <div v-for="d in r.differences" :key="d.category + d.objectId" class="stack detail">
          <h3>{{ categories[d.category] }}</h3>
          <span class="mono">对象 {{ d.objectId }}</span>
          <div class="row spread"><span>预期</span><span class="amount">{{ amount(d.expectedMinor) }}</span></div>
          <div class="row spread"><span>实际</span><span class="amount">{{ amount(d.actualMinor) }}</span></div>
          <span v-if="d.requestId" class="mono">记账请求 {{ d.requestId }}</span>
          <span v-if="d.reference" class="mono">关联流水 {{ d.reference }}</span>
        </div>
      </article>
    </Card>
  </template>
  <template v-else>
    <div class="row spread">
      <h2>发件箱投递</h2><span class="secondary small">待处理任务优先</span>
    </div>
    <Card v-if="!jobs.length"><LoadState state="empty" title="暂无任务" description="充值、支付和冲正入账后将生成投递任务。" /></Card>
    <div class="pair">
      <Card v-for="job in jobs" :key="job.id">
        <template #title><Icon module name="layers" />{{ events[job.type] }}</template>
        <template #action>
          <StatusBadge :status="job.status === 'done' ? 'normal' : job.status === 'review' ? 'terminated' : 'checking'" :label="statuses[job.status]" />
        </template>
        <p>{{ job.subscriber === 'timeline' ? '订单时间线' : job.subscriber === 'delivery' ? '上游交付' : '结算核验' }} · {{ job.attempts }} 次尝试</p>
        <p class="mono">事件 {{ job.eventId }}</p>
        <details class="detail">
          <summary>投递详情</summary>
          <div class="stack">
            <p class="mono">任务 {{ job.id }}</p>
            <p>订阅状态 · {{ statuses[job.state] }}</p>
            <p>计划执行 · {{ localDate(job.runAt) }}</p>
            <p v-if="job.leaseUntil">租约截止 · {{ localDate(job.leaseUntil) }}</p>
            <p v-if="job.lastError" role="alert">投递失败，请按事件编号核对处理记录。</p>
          </div>
        </details>
      </Card>
    </div>
    <div v-if="offset || jobs.length === 50" class="row spread">
      <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 50)">上一页</PillButton>
      <PillButton variant="secondary" :disabled="busy || jobs.length !== 50" @click="load(offset + 50)">下一页</PillButton>
    </div>
  </template>
</template>

<style scoped>
summary { min-height: var(--touch); cursor: pointer; color: var(--link); font: var(--button) }
</style>
