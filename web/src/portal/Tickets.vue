<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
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

function onFilePick(target: 'create' | 'reply', event: Event) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files ?? []).slice(0, 5)
  if (target === 'create') createFiles.value = files
  else replyFiles.value = files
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
    notice.value = '公开回复已发送。'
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
  <div class="row spread">
    <h1>我的工单</h1>
    <div class="row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新工单</PillButton>
      <PillButton icon="ticket" :disabled="busy" @click="openCreate()">提交工单</PillButton>
    </div>
  </div>

  <form class="ticket-filters" @submit.prevent="load(0)">
    <Field v-model="queryText" label="搜索单号或主题" placeholder="输入工单号或关键词" />
    <label class="stack">工单状态
      <select v-model="stateFilter">
        <option value="">全部状态</option>
        <option v-for="(label, key) in ticketStates" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <label class="stack">工单分类
      <select v-model="categoryFilter">
        <option value="">全部分类</option>
        <option v-for="(label, key) in ticketCategories" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <label class="stack">排序
      <select v-model="sortKey">
        <option value="updated_at">按最近回复</option>
        <option value="created_at">按创建时间</option>
      </select>
    </label>
    <PillButton type="submit" variant="secondary" :disabled="busy">筛选工单</PillButton>
  </form>

  <p v-if="notice" role="status">{{ notice }}</p>
  <Card v-if="failure || !list">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load(offset)" />
  </Card>
  <Card v-else-if="!list.length">
    <LoadState state="empty" title="暂无工单" description="如需技术支持、账单核对或实例协助，可直接提交新工单。" />
  </Card>
  <div v-else class="commerce-grid">
    <Card v-for="(t, i) in list" :key="t.id" :entrance="i">
      <template #title><Icon name="ticket" module />{{ t.subject }}</template>
      <template #action><StatusBadge :status="ticketBadge(t.state)" :label="ticketStates[t.state] ?? t.state" /></template>
      <span class="mono">{{ t.ticketNo }}</span>
      <div class="row spread small secondary">
        <span>{{ ticketCategories[t.category] ?? t.category }} · 优先级 {{ ticketPriorities[t.priority] ?? t.priority }}</span>
        <span>{{ t.assigneeName || '等待接入' }}</span>
      </div>
      <p v-if="t.serviceNo" class="mono small secondary">关联实例 {{ t.serviceNo }} {{ t.serviceName ? '· ' + t.serviceName : '' }}</p>
      <p v-if="t.orderNo" class="mono small secondary">关联订单 {{ t.orderNo }}</p>
      <p class="small secondary">最近更新 {{ localDate(t.lastPublicMessageAt) }}</p>
      <template #footer>
        <PillButton variant="secondary" icon="right" @click="openDetail(t)">查看详情</PillButton>
      </template>
    </Card>
  </div>

  <div v-if="offset || list?.length === 30" class="row spread">
    <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 30)">上一页</PillButton>
    <PillButton variant="secondary" :disabled="list?.length !== 30 || busy" @click="load(offset + 30)">下一页</PillButton>
  </div>

  <Sheet v-model="createOpen" title="提交新工单">
    <form class="trade stack" @submit.prevent="submitTicket">
      <Field v-model="subject" label="工单主题" required maxlength="160" placeholder="简明描述遇到的问题" />
      <div class="pair">
        <label class="stack">工单分类
          <select v-model="category">
            <option v-for="(label, key) in ticketCategories" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
        <label class="stack">优先级
          <select v-model="priority">
            <option v-for="(label, key) in ticketPriorities" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
      </div>
      <label class="stack">关联本人实例（可选）
        <select v-model="serviceId">
          <option value="">不关联实例</option>
          <option v-for="s in services" :key="s.id" :value="s.id">{{ s.serviceNo }} · {{ s.name }}</option>
        </select>
      </label>
      <label class="stack">关联本人订单（可选）
        <select v-model="orderId">
          <option value="">不关联订单</option>
          <option v-for="o in orders" :key="o.id" :value="o.id">{{ o.orderNo }} · {{ o.name }}</option>
        </select>
      </label>
      <Field v-model="body" type="multiline" label="问题描述（纯文本）" required maxlength="8000" placeholder="请补充具体现象、发生时间或报错信息" />
      <label class="stack small">附件（可选，最多 5 个，单个 ≤ 5 MiB，支持 PNG/JPG/WebP/PDF/TXT）
        <input class="file-input" type="file" multiple accept=".png,.jpg,.jpeg,.webp,.pdf,.txt,.log" @change="onFilePick('create', $event)" />
      </label>
      <div v-if="createFiles.length" class="stack small secondary">
        <span v-for="f in createFiles" :key="f.name + f.size">{{ f.name }}（{{ formatBytes(f.size) }}）</span>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" icon="ticket" size="large" :loading="busy" :disabled="!subject.trim() || !body.trim()">确认提交工单</PillButton>
    </form>
  </Sheet>

  <Sheet v-model="detailOpen" title="工单详情">
    <div v-if="current" class="trade stack">
      <div class="row spread">
        <StatusBadge :status="ticketBadge(current.state)" :label="ticketStates[current.state] ?? current.state" />
        <span class="mono small">{{ current.ticketNo }}</span>
      </div>
      <h3>{{ current.subject }}</h3>
      <div class="row spread small secondary">
        <span>{{ ticketCategories[current.category] ?? current.category }} · {{ ticketPriorities[current.priority] ?? current.priority }}</span>
        <span>创建于 {{ localDate(current.createdAt) }}</span>
      </div>
      <p v-if="current.serviceNo" class="mono small secondary">关联实例 {{ current.serviceNo }} {{ current.serviceName ? '· ' + current.serviceName : '' }}</p>
      <p v-if="current.orderNo" class="mono small secondary">关联订单 {{ current.orderNo }}</p>

      <div class="stack detail">
        <article v-for="m in current.messages" :key="m.id" class="msg-box stack" :class="{ staff: m.authorStaff }">
          <div class="row spread small">
            <strong>{{ m.authorStaff ? '客服支持' : '我' }}</strong>
            <span class="secondary">{{ localDate(m.createdAt) }}</span>
          </div>
          <p class="plain-text">{{ m.body }}</p>
          <div v-if="m.attachments?.length" class="row wrap small">
            <a v-for="att in m.attachments" :key="att.id" :href="'/api/v1/tickets/attachments/' + att.id" class="att-link" download>
              <Icon name="inbox" :size="14" /> {{ att.filename }}（{{ formatBytes(att.bytes) }}）
            </a>
          </div>
        </article>
      </div>

      <p v-if="error" role="alert">{{ error }}</p>

      <template v-if="current.state !== 'closed'">
        <form v-if="!confirmClose" class="stack detail" @submit.prevent="submitReply">
          <Field v-model="replyBody" type="multiline" label="补充回复（纯文本）" required maxlength="8000" placeholder="输入回复内容" />
          <label class="stack small">附加文件（可选，最多 5 个，单个 ≤ 5 MiB）
            <input class="file-input" type="file" multiple accept=".png,.jpg,.jpeg,.webp,.pdf,.txt,.log" @change="onFilePick('reply', $event)" />
          </label>
          <div v-if="replyFiles.length" class="stack small secondary">
            <span v-for="f in replyFiles" :key="f.name + f.size">{{ f.name }}（{{ formatBytes(f.size) }}）</span>
          </div>
          <div class="row spread">
            <PillButton type="submit" icon="arrow" :loading="busy" :disabled="!replyBody.trim()">发送回复</PillButton>
            <PillButton variant="outline" :disabled="busy" @click="confirmClose = true">关闭工单</PillButton>
          </div>
        </form>
        <div v-else class="stack detail">
          <p>确认关闭此工单？关闭后将无法继续发送公开回复。</p>
          <div class="row">
            <PillButton variant="danger" :loading="busy" @click="closeTicket">确认关闭</PillButton>
            <PillButton variant="secondary" :disabled="busy" @click="confirmClose = false">取消</PillButton>
          </div>
        </div>
      </template>
      <p v-else class="small secondary detail">工单已于 {{ current.closedAt ? localDate(current.closedAt) : '—' }} 关闭。</p>
    </div>
  </Sheet>
</template>

<style scoped>
.ticket-filters { display: flex; flex-wrap: wrap; align-items: end; gap: var(--space-sm) }
.ticket-filters > :not(button) { flex: 1 1 170px; min-width: 0 }
.msg-box { padding: var(--space-md); border-radius: var(--radius-control); background: var(--well); border: var(--line) solid var(--border) }
.msg-box.staff { background: var(--brand-soft); border-color: var(--brand-primary) }
.plain-text { white-space: pre-wrap; overflow-wrap: anywhere; margin: 0 }
.file-input { padding: var(--space-sm); border-radius: var(--radius-control); background: var(--well); border: var(--line) solid var(--field-edge); max-width: 100% }
.att-link { display: inline-flex; align-items: center; gap: 4px; padding: 4px 10px; border-radius: var(--radius-pill); background: var(--surface); border: var(--line) solid var(--border); text-decoration: none; max-width: 100%; overflow-wrap: anywhere }
</style>
