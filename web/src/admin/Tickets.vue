<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message, session, uploadAttachment } from '../portal/api'
import { localDate } from '../portal/commerce'
import {
  formatBytes, ticketBadge, ticketCategories, ticketPriorities, ticketStates,
  type StaffOption, type Ticket, type TicketMessage,
} from '../portal/support'

const has = (perm: string) => session.value?.account.permissions.includes(perm)
const canManage = computed(() => has('ticket.manage'))
const canReply = computed(() => has('ticket.reply'))

const list = ref<Ticket[]>()
const staff = ref<StaffOption[]>([])
const stateFilter = ref('')
const assigneeFilter = ref('')
const categoryFilter = ref('')
const priorityFilter = ref('')
const queryText = ref('')
const sortKey = ref('updated_at')
const direction = ref('desc')
const offset = ref(0)

const busy = ref(false)
const failure = ref('')
const notice = ref('')
const error = ref('')

const open = ref(false)
const current = ref<Ticket>()
const assigneeId = ref('')
const visibility = ref<'public' | 'internal'>('public')
const replyBody = ref('')
const replyFiles = ref<File[]>([])

const visOptions = [
  { value: 'public' as const, label: '公开回复（用户可见）' },
  { value: 'internal' as const, label: '内部备注（仅内部可见）' },
]

async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  const q = new URLSearchParams({
    offset: String(start),
    sort: sortKey.value,
    direction: direction.value,
  })
  if (stateFilter.value) q.set('state', stateFilter.value)
  if (assigneeFilter.value) q.set('assignee', assigneeFilter.value)
  if (categoryFilter.value) q.set('category', categoryFilter.value)
  if (priorityFilter.value) q.set('priority', priorityFilter.value)
  if (queryText.value.trim()) q.set('q', queryText.value.trim())
  try {
    const res = await api<{ tickets: Ticket[]; staff: StaffOption[] }>('admin/tickets?' + q)
    list.value = res.tickets
    staff.value = res.staff
    offset.value = start
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
}

async function openTicket(t: Ticket) {
  error.value = ''
  replyBody.value = ''
  replyFiles.value = []
  visibility.value = 'public'
  current.value = t
  assigneeId.value = t.assigneeId ?? ''
  open.value = true
  try {
    const full = (await api<{ ticket: Ticket }>('admin/tickets?id=' + t.id)).ticket
    current.value = full
    assigneeId.value = full.assigneeId ?? ''
  } catch (err) {
    error.value = message(err)
  }
}

function onFilePick(event: Event) {
  const input = event.target as HTMLInputElement
  replyFiles.value = Array.from(input.files ?? []).slice(0, 5)
}

async function saveAssign() {
  const t = current.value
  if (!t || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    current.value = (await api<{ ticket: Ticket }>('admin/tickets/assign', {
      ticketId: t.id,
      version: t.version,
      assigneeId: assigneeId.value,
    })).ticket
    notice.value = '工单处理人分派已更新。'
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
  if (!error.value) await load(offset.value)
}

async function submitReply() {
  const t = current.value
  if (!t || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await api<{ ticket: Ticket; message: TicketMessage }>('admin/tickets/reply', {
      ticketId: t.id,
      body: replyBody.value.trim(),
      visibility: visibility.value,
    })
    for (const file of replyFiles.value) {
      await uploadAttachment('admin/tickets/attachments', t.id, res.message.id, file)
    }
    replyBody.value = ''
    replyFiles.value = []
    current.value = (await api<{ ticket: Ticket }>('admin/tickets?id=' + t.id)).ticket
    assigneeId.value = current.value.assigneeId ?? ''
    notice.value = visibility.value === 'internal' ? '内部备注已记录（不对用户展示）。' : '公开回复已发送给用户。'
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
  if (!error.value) await load(offset.value)
}

async function changeState(action: 'close' | 'reopen') {
  const t = current.value
  if (!t || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    current.value = (await api<{ ticket: Ticket }>('admin/tickets/state', {
      ticketId: t.id,
      version: t.version,
      action,
    })).ticket
    notice.value = action === 'close' ? '工单已关闭。' : '工单已重新打开。'
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
  if (!error.value) await load(offset.value)
}

onMounted(async () => {
  if (location.hash) {
    const params = new URLSearchParams(location.hash.slice(1))
    if (params.get('state')) stateFilter.value = params.get('state') ?? ''
    if (params.get('assignee')) assigneeFilter.value = params.get('assignee') ?? ''
    if (params.get('priority')) priorityFilter.value = params.get('priority') ?? ''
    history.replaceState(null, '', location.pathname)
  }
  await load()
})
</script>

<template>
  <div class="page-header">
    <div class="titles">
      <h1>客服工单队列</h1>
      <p>按状态、处理人与优先级分派并响应用户工单</p>
    </div>
    <div class="action-row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新队列</PillButton>
    </div>
  </div>

  <form class="toolbar queue-filters" @submit.prevent="load(0)">
    <div class="query-field"><Field v-model="queryText" label="关键词（单号 / 主题 / 邮箱）" /></div>
    <label class="filter">状态
      <select v-model="stateFilter">
        <option value="">全部状态</option>
        <option v-for="(label, key) in ticketStates" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <label class="filter">处理人
      <select v-model="assigneeFilter">
        <option value="">全部处理人</option>
        <option value="unassigned">未分派</option>
        <option value="me">指派给我</option>
        <option v-for="s in staff" :key="s.id" :value="s.id">{{ s.name }}</option>
      </select>
    </label>
    <label class="filter">分类
      <select v-model="categoryFilter">
        <option value="">全部分类</option>
        <option v-for="(label, key) in ticketCategories" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <label class="filter">优先级
      <select v-model="priorityFilter">
        <option value="">全部优先级</option>
        <option v-for="(label, key) in ticketPriorities" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <label class="filter">排序字段
      <select v-model="sortKey">
        <option value="updated_at">按更新时间</option>
        <option value="created_at">按创建时间</option>
        <option value="priority">按优先级</option>
        <option value="state">按状态</option>
      </select>
    </label>
    <label class="filter">排序方向
      <select v-model="direction">
        <option value="desc">降序</option>
        <option value="asc">升序</option>
      </select>
    </label>
    <PillButton type="submit" variant="primary" class="filter-submit" :disabled="busy">筛选队列</PillButton>
  </form>

  <p v-if="notice" role="status" class="notice">{{ notice }}</p>
  <Card v-if="failure || !list">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load(offset)" />
  </Card>
  <Card v-else-if="!list.length">
    <LoadState state="empty" title="当前队列暂无匹配工单" description="可以调整状态、处理人或关键词筛选条件。" />
  </Card>
  <div v-else class="data-table-wrap admin-card-table">
    <table class="data-table tickets-table">
      <thead>
        <tr>
          <th scope="col">工单</th>
          <th scope="col" class="col-user">用户</th>
          <th scope="col" class="col-meta">分类 / 优先级</th>
          <th scope="col">状态</th>
          <th scope="col" class="col-assignee">处理人</th>
          <th scope="col" class="col-activity">最近活动</th>
          <th scope="col">操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="t in list" :key="t.id">
          <td data-label="工单">
            <div class="cell">
              <strong>{{ t.subject }}</strong>
              <span class="mono small">{{ t.ticketNo }}</span>
              <span v-if="t.serviceNo" class="mono small secondary">实例 {{ t.serviceNo }}{{ t.serviceName ? ' · ' + t.serviceName : '' }}</span>
              <span v-if="t.orderNo" class="mono small secondary">订单 {{ t.orderNo }}</span>
            </div>
          </td>
          <td data-label="用户" class="col-user">
            <div class="cell">
              <span>{{ t.userName || t.userEmail }}</span>
              <span class="small secondary">{{ t.userEmail }}</span>
            </div>
          </td>
          <td data-label="分类 / 优先级" class="col-meta">
            <div class="cell">
              <span>{{ ticketCategories[t.category] ?? t.category }}</span>
              <span class="small secondary">{{ ticketPriorities[t.priority] ?? t.priority }}</span>
            </div>
          </td>
          <td data-label="状态">
            <StatusBadge :status="ticketBadge(t.state)" :label="ticketStates[t.state] ?? t.state" />
          </td>
          <td data-label="处理人" class="col-assignee"><span class="assignee-text">{{ t.assigneeName || '未分派' }}</span></td>
          <td data-label="最近活动" class="col-activity">
            <span class="small secondary time-text">{{ localDate(t.lastMessageAt) }}</span>
          </td>
          <td data-label="操作">
            <PillButton variant="secondary" icon="right" @click="openTicket(t)">进入处理</PillButton>
          </td>
        </tr>
      </tbody>
    </table>
  </div>

  <div v-if="offset || list?.length === 50" class="row spread">
    <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 50)">上一页</PillButton>
    <PillButton variant="secondary" :disabled="list?.length !== 50 || busy" @click="load(offset + 50)">下一页</PillButton>
  </div>

  <Sheet v-model="open" title="处理工单">
    <div v-if="current" class="trade stack">
      <div class="row spread">
        <StatusBadge :status="ticketBadge(current.state)" :label="ticketStates[current.state] ?? current.state" />
        <span class="mono small">{{ current.ticketNo }}</span>
      </div>
      <h3>{{ current.subject }}</h3>
      <p class="small secondary">用户 {{ current.userName || current.userEmail }}（{{ current.userEmail }}） · {{ ticketCategories[current.category] }} · 优先级 {{ ticketPriorities[current.priority] }}</p>
      <p v-if="current.serviceNo" class="mono small secondary">关联实例 {{ current.serviceNo }} {{ current.serviceName ? '· ' + current.serviceName : '' }}</p>
      <p v-if="current.orderNo" class="mono small secondary">关联订单 {{ current.orderNo }}</p>

      <div v-if="canManage" class="row spread detail controls">
        <label class="stack grow">指派处理人
          <select v-model="assigneeId">
            <option value="">未分派</option>
            <option v-for="s in staff" :key="s.id" :value="s.id">{{ s.name }}（{{ s.email }}）</option>
          </select>
        </label>
        <PillButton variant="secondary" :loading="busy" @click="saveAssign">更新分派</PillButton>
        <PillButton v-if="current.state !== 'closed'" variant="outline" :loading="busy" @click="changeState('close')">关闭工单</PillButton>
        <PillButton v-else variant="secondary" :loading="busy" @click="changeState('reopen')">重开工单</PillButton>
      </div>

      <div class="stack detail conversation">
        <article v-for="m in current.messages" :key="m.id" class="msg-box stack" :class="[m.visibility, m.authorStaff ? 'staff' : 'user']">
          <div class="row spread small">
            <div class="row">
              <strong>{{ m.authorName }}</strong>
              <StatusBadge :status="m.visibility === 'internal' ? 'unpaid' : 'checking'"
                :label="m.visibility === 'internal' ? '内部备注 · 仅内部可见' : (m.authorStaff ? '公开回复' : '用户消息')" />
            </div>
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

      <form v-if="canReply" class="stack detail" @submit.prevent="submitReply">
        <Segments v-model="visibility" label="回复可见性" :options="visOptions" />
        <p v-if="visibility === 'internal'" class="small secondary">
          内部备注及其附件仅在管理后台客服视图可见，绝不会进入用户侧 API 或用户通知。
        </p>
        <p v-else-if="current.state === 'closed'" role="alert" class="small">
          工单当前已关闭；如需发送公开回复，请先点击「重开工单」。内部备注仍可直接记录。
        </p>
        <Field v-model="replyBody" type="multiline" :label="visibility === 'internal' ? '内部备注内容（纯文本）' : '公开回复内容（纯文本）'" required maxlength="8000" />
        <label class="stack small">附加文件（可选，继承本条消息可见性，最多 5 个，≤ 5 MiB）
          <input class="file-input" type="file" multiple accept=".png,.jpg,.jpeg,.webp,.pdf,.txt,.log" @change="onFilePick($event)" />
        </label>
        <div v-if="replyFiles.length" class="stack small secondary">
          <span v-for="f in replyFiles" :key="f.name + f.size">{{ f.name }}（{{ formatBytes(f.size) }}）</span>
        </div>
        <PillButton type="submit" icon="arrow" :loading="busy"
          :disabled="!replyBody.trim() || (visibility === 'public' && current.state === 'closed')">
          {{ visibility === 'internal' ? '保存内部备注' : '发送公开回复' }}
        </PillButton>
      </form>
    </div>
  </Sheet>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.spread { justify-content: space-between }
.mono { font-family: var(--mono); overflow-wrap: anywhere }
.queue-filters select, .controls select, .file-input { width: 100%; min-width: 0; max-width: 100% }
.queue-filters {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: end;
  gap: 12px 16px;
  padding: var(--space-md) var(--space-lg);
  background: var(--surface);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-card);
}
.query-field { grid-column: 1 / -1 }
.filter-submit { width: 100%; align-self: end }
.filter { display: grid; gap: 6px; font: var(--label); min-width: 0 }
.filter > label, .filter { white-space: nowrap }
.tickets-table { table-layout: fixed }
.tickets-table th { white-space: nowrap }
.tickets-table :is(th, td) { padding-inline: 10px }
.tickets-table th:nth-child(1) { width: 22% }
.tickets-table th:nth-child(2) { width: 17% }
.tickets-table th:nth-child(3) { width: 11% }
.tickets-table th:nth-child(4) { width: 12% }
.tickets-table th:nth-child(5) { width: 14% }
.tickets-table th:nth-child(6) { width: 11% }
.tickets-table th:nth-child(7) { width: 128px }
.col-meta span { white-space: nowrap }
.assignee-text { font-size: .85rem; white-space: nowrap }
.time-text { white-space: normal; overflow-wrap: normal }
.query-field { display: grid; min-width: 0 }
.cell strong { line-height: 1.4; text-wrap: pretty }
@container (max-width: 1060px) {
  .tickets-table { table-layout: auto }
}
.notice {
  margin: 0;
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-control);
  border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border));
  background: var(--success-soft);
  color: var(--success);
  font: var(--body-small);
}
.cell { display: grid; gap: 2px; min-width: 0 }
.grow { flex: 1 1 200px; min-width: 0 }
.controls { gap: var(--space-sm) }
.conversation { gap: var(--space-sm) }
.msg-box {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--well);
  border: var(--line) solid var(--border);
  max-width: min(100%, 42rem);
  align-self: start;
}
.msg-box.staff {
  align-self: end;
  background: var(--brand-soft);
  border-color: color-mix(in srgb, var(--brand-primary) 24%, var(--border));
}
.msg-box.internal {
  align-self: start;
  background: var(--warning-soft);
  border-color: color-mix(in srgb, var(--warning) 40%, var(--border));
}
.plain-text { white-space: pre-wrap; overflow-wrap: anywhere; margin: 0 }
.file-input { padding: var(--space-sm); border-radius: var(--radius-control); background: var(--well); border: var(--line) solid var(--field-edge); max-width: 100% }
.att-link { display: inline-flex; align-items: center; gap: 4px; padding: 4px 10px; border-radius: var(--radius-pill); background: var(--surface); border: var(--line) solid var(--border); text-decoration: none; max-width: 100%; overflow-wrap: anywhere }
@container (min-width: 900px) {
  .queue-filters { grid-template-columns: repeat(4, minmax(0, 1fr)) }
  .query-field { grid-column: auto }
}
@media (max-width: 560px) {
  .queue-filters { gap: 10px 12px; padding: 14px }
  .query-field, .filter-submit { grid-column: 1 / -1 }
}
</style>
