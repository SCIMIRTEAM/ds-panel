<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import TicketAttachments from './TicketAttachments.vue'
import { api, message, uploadAttachment } from './api'
import { localDate, type Order, type Service } from './commerce'
import {
  formatBytes, ticketBadge, ticketCategories, ticketPriorities, ticketStates,
  type Ticket, type TicketMessage,
} from './support'

const list = ref<Ticket[]>()
const services = ref<Service[]>([])
const orders = ref<Order[]>([])
const stateFilter = ref('')
const categoryFilter = ref('')
const queryText = ref('')
const sortKey = ref('updated_at')
const offset = ref(0)

const busy = ref(false)
const failure = ref('')
const notice = ref('')
const error = ref('')

// Create sheet state
const createOpen = ref(false)
const subject = ref('')
const body = ref('')
const category = ref('general')
const priority = ref('normal')
const orderId = ref('')
const serviceId = ref('')
const createFiles = ref<File[]>([])

// Detail sheet state
const detailOpen = ref(false)
const current = ref<Ticket>()
const replyBody = ref('')
const replyFiles = ref<File[]>([])
const confirmClose = ref(false)

async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  const q = new URLSearchParams({ offset: String(start), sort: sortKey.value })
  if (stateFilter.value) q.set('state', stateFilter.value)
  if (categoryFilter.value) q.set('category', categoryFilter.value)
  if (queryText.value.trim()) q.set('q', queryText.value.trim())
  try {
    list.value = (await api<{ tickets: Ticket[] }>('tickets?' + q)).tickets
    offset.value = start
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
}

async function loadTargets() {
  try {
    const [svcs, ords] = await Promise.all([
      api<{ services: Service[] }>('services').catch(() => ({ services: [] })),
      api<{ orders: Order[] }>('orders').catch(() => ({ orders: [] })),
    ])
    services.value = svcs.services
    orders.value = ords.orders
  } catch { /* optional target pickers */ }
}

function openCreate(preset?: { serviceId?: string; orderId?: string }) {
  subject.value = ''
  body.value = ''
  category.value = preset?.orderId ? 'billing' : preset?.serviceId ? 'technical' : 'general'
  priority.value = 'normal'
  serviceId.value = preset?.serviceId ?? ''
  orderId.value = preset?.orderId ?? ''
  createFiles.value = []
  error.value = ''
  createOpen.value = true
  void loadTargets()
}

async function submitTicket() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  let created: Ticket | undefined
  try {
    const res = await api<{ ticket: Ticket; message: TicketMessage }>('tickets', {
      subject: subject.value.trim(),
      body: body.value.trim(),
      category: category.value,
      priority: priority.value,
      serviceId: serviceId.value,
      orderId: orderId.value,
    })
    for (const file of createFiles.value) {
      await uploadAttachment('tickets/attachments', res.ticket.id, res.message.id, file)
    }
    createOpen.value = false
    notice.value = '工单已提交：' + res.ticket.ticketNo
    created = res.ticket
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
  if (created) {
    await load(0)
    await openDetail(created)
  }
}

async function openDetail(t: Ticket) {
  error.value = ''
  replyBody.value = ''
  replyFiles.value = []
  confirmClose.value = false
  current.value = t
  detailOpen.value = true
  try {
    current.value = (await api<{ ticket: Ticket }>('tickets?id=' + t.id)).ticket
  } catch (err) {
    error.value = message(err)
  }
}

async function submitReply() {
  const t = current.value
  if (!t || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await api<{ ticket: Ticket; message: TicketMessage }>('tickets/reply', {
      ticketId: t.id,
      body: replyBody.value.trim(),
    })
    for (const file of replyFiles.value) {
      await uploadAttachment('tickets/attachments', t.id, res.message.id, file)
    }
    replyBody.value = ''
    replyFiles.value = []
    current.value = (await api<{ ticket: Ticket }>('tickets?id=' + t.id)).ticket
    notice.value = '回复已发送。'
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
  if (!error.value) await load(offset.value)
}

async function closeTicket() {
  const t = current.value
  if (!t || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    current.value = (await api<{ ticket: Ticket }>('tickets/state', {
      ticketId: t.id,
      version: t.version,
      action: 'close',
    })).ticket
    confirmClose.value = false
    notice.value = '工单已关闭。'
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
  if (!error.value) await load(offset.value)
}

onMounted(async () => {
  await Promise.all([load(), loadTargets()])
  if (location.hash) {
    const hash = location.hash.slice(1)
    if (hash.startsWith('service=')) {
      openCreate({ serviceId: decodeURIComponent(hash.slice('service='.length)) })
    } else if (hash.startsWith('order=')) {
      openCreate({ orderId: decodeURIComponent(hash.slice('order='.length)) })
    }
    history.replaceState(null, '', location.pathname)
  }
})
</script>

<template>
  <div class="page stack tickets-page">
    <PageHeader title="我的工单">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新工单</PillButton>
        <PillButton icon="plus" :disabled="busy" @click="openCreate()">新建工单</PillButton>
      </template>
    </PageHeader>

    <form class="filter-bar ticket-filters" @submit.prevent="load(0)">
      <Field v-model="queryText" label="搜索工单" icon="search" placeholder="单号或主题" />
      <label>工单状态
        <select v-model="stateFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in ticketStates" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label>工单分类
        <select v-model="categoryFilter">
          <option value="">全部分类</option>
          <option v-for="(label, key) in ticketCategories" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label>排序
        <select v-model="sortKey">
          <option value="updated_at">最近回复</option>
          <option value="created_at">创建时间</option>
        </select>
      </label>
      <PillButton type="submit" variant="secondary" icon="sliders" :disabled="busy">筛选工单</PillButton>
    </form>

    <p v-if="notice" role="status" class="notice">{{ notice }}</p>
    <Card v-if="failure || !list">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load(offset)" />
    </Card>
    <Card v-else-if="!list.length">
      <LoadState state="empty" title="暂无工单" />
    </Card>
    <div v-else class="card-grid portal-grid ticket-grid">
      <Card v-for="(t, i) in list" :key="t.id" :entrance="i" class="ticket-card">
        <template #title><Icon name="ticket" module />{{ t.subject }}</template>
        <template #action><StatusBadge :status="ticketBadge(t.state)" :label="ticketStates[t.state] ?? '未知'" /></template>

        <div class="ticket-body stack">
          <div class="row meta-line">
            <span class="mono ticket-no">{{ t.ticketNo }}</span>
            <span class="secondary small">{{ ticketCategories[t.category] ?? '未知' }}</span>
            <span class="secondary small">优先级 {{ ticketPriorities[t.priority] ?? '未知' }}</span>
          </div>
          <div class="assignee-row row spread small">
            <span class="secondary">处理人</span>
            <strong>{{ t.assigneeName || '待分配' }}</strong>
          </div>
          <p v-if="t.serviceNo" class="mono small link-ref">关联实例 {{ t.serviceNo }} {{ t.serviceName ? '· ' + t.serviceName : '' }}</p>
          <p v-if="t.orderNo" class="mono small link-ref">关联订单 {{ t.orderNo }}</p>
          <p class="small secondary updated-at">最近更新 {{ localDate(t.lastPublicMessageAt) }}</p>
        </div>

        <template #footer>
          <PillButton variant="secondary" size="small" icon="right" @click="openDetail(t)">查看详情</PillButton>
        </template>
      </Card>
    </div>

    <div v-if="!failure && (offset || list?.length === 30)" class="pager">
      <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 30)">上一页</PillButton>
      <span>第 {{ offset / 30 + 1 }} 页</span>
      <PillButton variant="secondary" :disabled="list?.length !== 30 || busy" @click="load(offset + 30)">下一页</PillButton>
    </div>
  </div>

  <Sheet v-model="createOpen" title="提交新工单">
    <form class="trade stack ticket-form" @submit.prevent="submitTicket">
      <Field v-model="subject" label="工单主题" required maxlength="160" />
      <div class="form-grid">
        <label>工单分类
          <select v-model="category">
            <option v-for="(label, key) in ticketCategories" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
        <label>优先级
          <select v-model="priority">
            <option v-for="(label, key) in ticketPriorities" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
      </div>
      <label class="stack">关联实例
        <select v-model="serviceId">
          <option value="">不关联实例</option>
          <option v-for="s in services" :key="s.id" :value="s.id">{{ s.serviceNo }} · {{ s.name }}</option>
        </select>
      </label>
      <label class="stack">关联订单
        <select v-model="orderId">
          <option value="">不关联订单</option>
          <option v-for="o in orders" :key="o.id" :value="o.id">{{ o.orderNo }} · {{ o.name }}</option>
        </select>
      </label>
      <Field v-model="body" type="multiline" label="问题描述" required maxlength="8000" placeholder="现象、时间或报错信息" />
      <TicketAttachments v-model="createFiles" />
      <p v-if="error" role="alert" class="alert-box">{{ error }}</p>
      <div class="form-actions">
        <PillButton type="submit" icon="ticket" :loading="busy" :disabled="!subject.trim() || !body.trim()">确认提交工单</PillButton>
      </div>
    </form>
  </Sheet>

  <Sheet v-model="detailOpen" title="工单详情">
    <div v-if="current" class="trade stack ticket-detail">
      <div class="detail-head">
        <div class="row spread">
          <StatusBadge :status="ticketBadge(current.state)" :label="ticketStates[current.state] ?? '未知'" />
          <span class="mono small ticket-no">{{ current.ticketNo }}</span>
        </div>
        <h3 class="detail-subject">{{ current.subject }}</h3>
        <div class="row spread small secondary meta-info">
          <span>{{ ticketCategories[current.category] ?? '未知' }} · 优先级 {{ ticketPriorities[current.priority] ?? '未知' }}</span>
          <span>创建于 {{ localDate(current.createdAt) }}</span>
        </div>
        <p v-if="current.serviceNo" class="mono small link-ref">关联实例 {{ current.serviceNo }} {{ current.serviceName ? '· ' + current.serviceName : '' }}</p>
        <p v-if="current.orderNo" class="mono small link-ref">关联订单 {{ current.orderNo }}</p>
      </div>

      <div class="thread stack detail">
        <article v-for="m in current.messages" :key="m.id" class="msg-box stack" :class="m.authorStaff ? 'staff' : 'mine'">
          <div class="row spread small msg-meta">
            <span class="sender">
              <Icon :name="m.authorStaff ? 'shield' : 'user'" :size="16" />
              <strong>{{ m.authorStaff ? '客服支持' : '我' }}</strong>
            </span>
            <span class="secondary">{{ localDate(m.createdAt) }}</span>
          </div>
          <p class="plain-text">{{ m.body }}</p>
          <div v-if="m.attachments?.length" class="att-chips">
            <a v-for="att in m.attachments" :key="att.id" :href="'/api/v1/tickets/attachments/' + att.id" class="att-link small" download>
              <Icon name="download" :size="16" />
              <span>{{ att.filename }}（{{ formatBytes(att.bytes) }}）</span>
            </a>
          </div>
        </article>
      </div>

      <p v-if="error" role="alert" class="alert-box">{{ error }}</p>

      <template v-if="current.state !== 'closed'">
        <form v-if="!confirmClose" class="stack reply-form detail" @submit.prevent="submitReply">
          <Field v-model="replyBody" type="multiline" label="补充回复" required maxlength="8000" />
          <TicketAttachments v-model="replyFiles" />
          <div class="form-actions">
            <PillButton variant="outline" :disabled="busy" @click="confirmClose = true">关闭工单</PillButton>
            <PillButton type="submit" icon="arrow" :loading="busy" :disabled="!replyBody.trim()">发送回复</PillButton>
          </div>
        </form>
        <div v-else class="stack detail close-confirm">
          <p>工单关闭后无法继续回复。</p>
          <div class="form-actions">
            <PillButton variant="secondary" :disabled="busy" @click="confirmClose = false">取消</PillButton>
            <PillButton variant="danger" :loading="busy" @click="closeTicket">确认关闭</PillButton>
          </div>
        </div>
      </template>
      <p v-else class="small secondary detail closed-note">工单已于 {{ current.closedAt ? localDate(current.closedAt) : '—' }} 关闭。</p>
    </div>
  </Sheet>
</template>

<style scoped>
.ticket-card { grid-template-rows: auto minmax(0, 1fr) auto }
.ticket-body { gap: var(--space-sm) }
.meta-line { gap: 6px }
.ticket-no { font-weight: 600; color: var(--heading) }
.assignee-row { padding-top: var(--space-xs) }
.assignee-row strong { color: var(--text-primary); font: var(--body-small) }
.link-ref { color: var(--text-secondary); overflow-wrap: anywhere }
.updated-at { color: var(--text-muted) }
.att-chips { display: flex; flex-wrap: wrap; gap: var(--space-xs); min-width: 0 }
.alert-box { padding: var(--space-md); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
.detail-head { display: grid; gap: var(--space-sm); min-width: 0 }
.meta-info { gap: var(--space-xs) var(--space-md) }
.thread {
  gap: var(--space-md);
  padding: var(--space-md);
  background: var(--surface-subtle);
  border-radius: var(--radius-card);
  border: var(--line) solid var(--border);
}
.msg-box {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  border: var(--line) solid var(--border);
  gap: var(--space-sm);
  min-width: 0;
  max-width: 94%;
}
.msg-box.mine { align-self: flex-end; background: var(--brand-soft); border-color: var(--border-hover) }
.msg-box.staff { align-self: flex-start; background: var(--surface); border-left: 3px solid var(--brand-primary) }
.msg-meta { justify-content: space-between; gap: var(--space-xs) }
.sender { display: inline-flex; align-items: center; gap: 6px; color: var(--heading) }
.msg-box.staff .sender { color: var(--link) }
.plain-text { white-space: pre-wrap; overflow-wrap: anywhere; margin: 0; line-height: 1.65 }
.att-link {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border-radius: var(--radius-pill);
  background: var(--surface);
  border: var(--line) solid var(--border);
  text-decoration: none;
  color: var(--link);
  max-width: 100%;
  min-height: var(--small-control-height);
}
.att-link span { overflow-wrap: anywhere }
.att-link:hover { text-decoration: underline }
.reply-form { gap: var(--space-md) }
.closed-note { line-height: 1.5 }
</style>
