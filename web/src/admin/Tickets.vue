<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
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
const fileInput = ref<HTMLInputElement>()

const visOptions = [
  { value: 'public' as const, label: '公开回复' },
  { value: 'internal' as const, label: '内部备注' },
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
  error.value = notice.value = ''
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
  input.value = ''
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
    notice.value = '分派已更新。'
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
    notice.value = visibility.value === 'internal' ? '内部备注已保存。' : '公开回复已发送。'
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
    notice.value = action === 'close' ? '工单已关闭。' : '工单已重开。'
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
  <div class="page stack">
    <PageHeader title="客服工单">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新</PillButton>
      </template>
    </PageHeader>

    <form class="filter-bar" @submit.prevent="load(0)">
      <Field v-model="queryText" label="单号、主题或邮箱" icon="search" />
      <label>状态
        <select v-model="stateFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in ticketStates" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label>处理人
        <select v-model="assigneeFilter">
          <option value="">全部处理人</option>
          <option value="unassigned">未分派</option>
          <option value="me">指派给我</option>
          <option v-for="s in staff" :key="s.id" :value="s.id">{{ s.name }}</option>
        </select>
      </label>
      <label>分类
        <select v-model="categoryFilter">
          <option value="">全部分类</option>
          <option v-for="(label, key) in ticketCategories" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label>优先级
        <select v-model="priorityFilter">
          <option value="">全部优先级</option>
          <option v-for="(label, key) in ticketPriorities" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label>排序
        <select v-model="sortKey">
          <option value="updated_at">更新时间</option>
          <option value="created_at">创建时间</option>
          <option value="priority">优先级</option>
          <option value="state">状态</option>
        </select>
      </label>
      <label>顺序
        <select v-model="direction">
          <option value="desc">降序</option>
          <option value="asc">升序</option>
        </select>
      </label>
      <PillButton type="submit" icon="sliders" :disabled="busy">筛选</PillButton>
    </form>

    <p v-if="notice && !open" role="status" class="form-help">{{ notice }}</p>
    <Card v-if="failure || !list">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load(offset)" />
    </Card>
    <Card v-else-if="!list.length">
      <LoadState state="empty" title="暂无匹配工单" />
    </Card>
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table tickets-table">
        <thead>
          <tr>
            <th scope="col">工单</th>
            <th scope="col">用户</th>
            <th scope="col">分类 / 优先级</th>
            <th scope="col">状态</th>
            <th scope="col">处理人</th>
            <th scope="col">最近活动</th>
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
            <td data-label="用户">
              <div class="cell">
                <span>{{ t.userName || t.userEmail }}</span>
                <span v-if="t.userName" class="small secondary">{{ t.userEmail }}</span>
              </div>
            </td>
            <td data-label="分类 / 优先级">
              <div class="cell">
                <span>{{ ticketCategories[t.category] ?? '其他分类' }}</span>
                <span class="small secondary">{{ ticketPriorities[t.priority] ?? '未知' }}</span>
              </div>
            </td>
            <td data-label="状态">
              <StatusBadge :status="ticketBadge(t.state)" :label="ticketStates[t.state] ?? '未知状态'" />
            </td>
            <td data-label="处理人"><span>{{ t.assigneeName || '未分派' }}</span></td>
            <td data-label="最近活动">
              <span class="small secondary time-text">{{ localDate(t.lastMessageAt) }}</span>
            </td>
            <td data-label="操作">
              <PillButton size="small" variant="secondary" icon="right" @click="openTicket(t)">进入处理</PillButton>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="offset || list?.length === 50" class="pager">
      <PillButton variant="secondary" size="small" :disabled="!offset || busy" @click="load(offset - 50)">上一页</PillButton>
      <span>第 {{ offset / 50 + 1 }} 页</span>
      <PillButton variant="secondary" size="small" :disabled="list?.length !== 50 || busy" @click="load(offset + 50)">下一页</PillButton>
    </div>

    <Sheet v-model="open" title="处理工单">
      <div v-if="current" class="trade stack">
        <div class="row spread">
          <StatusBadge :status="ticketBadge(current.state)" :label="ticketStates[current.state] ?? '未知状态'" />
          <span class="mono small">{{ current.ticketNo }}</span>
        </div>
        <h3>{{ current.subject }}</h3>
        <p class="small secondary">{{ current.userName ? current.userName + ' · ' : '' }}{{ current.userEmail }} · {{ ticketCategories[current.category] }} · 优先级 {{ ticketPriorities[current.priority] }}</p>
        <p v-if="current.serviceNo" class="mono small secondary">关联实例 {{ current.serviceNo }} {{ current.serviceName ? '· ' + current.serviceName : '' }}</p>
        <p v-if="current.orderNo" class="mono small secondary">关联订单 {{ current.orderNo }}</p>

        <div v-if="canManage" class="form-grid">
          <label class="full">指派处理人
            <select v-model="assigneeId">
              <option value="">未分派</option>
              <option v-for="s in staff" :key="s.id" :value="s.id">{{ s.name }}（{{ s.email }}）</option>
            </select>
          </label>
          <div class="form-actions">
            <PillButton v-if="current.state !== 'closed'" variant="outline" :loading="busy" @click="changeState('close')">关闭工单</PillButton>
            <PillButton v-else variant="secondary" :loading="busy" @click="changeState('reopen')">重开工单</PillButton>
            <PillButton variant="secondary" :loading="busy" @click="saveAssign">更新分派</PillButton>
          </div>
        </div>

        <div class="stack conversation">
          <article v-for="m in current.messages" :key="m.id" class="msg-box stack" :class="[m.visibility, m.authorStaff ? 'staff' : 'user']">
            <div class="row spread small">
              <div class="row">
                <strong>{{ m.authorName }}</strong>
                <StatusBadge :status="m.visibility === 'internal' ? 'unpaid' : 'checking'"
                  :label="m.visibility === 'internal' ? '内部备注' : (m.authorStaff ? '公开回复' : '用户消息')" />
              </div>
              <span class="secondary">{{ localDate(m.createdAt) }}</span>
            </div>
            <p class="plain-text">{{ m.body }}</p>
            <div v-if="m.attachments?.length" class="row small">
              <a v-for="att in m.attachments" :key="att.id" :href="'/api/v1/tickets/attachments/' + att.id" class="att-link" download>
                <Icon name="inbox" :size="16" /> {{ att.filename }}（{{ formatBytes(att.bytes) }}）
              </a>
            </div>
          </article>
        </div>

        <p v-if="error" role="alert">{{ error }}</p>
        <p v-if="notice" role="status" class="form-help">{{ notice }}</p>

        <form v-if="canReply" class="stack" @submit.prevent="submitReply">
          <div class="row">
            <Segments v-model="visibility" class="visibility" label="回复可见性" :options="visOptions" />
            <HintIcon label="回复可见性说明" text="用户可见公开回复，内部备注及其附件仅客服可见。" />
          </div>
          <p v-if="visibility === 'public' && current.state === 'closed'" role="alert" class="small">
            工单已关闭，请重开后再公开回复。
          </p>
          <Field v-model="replyBody" type="multiline" :label="visibility === 'internal' ? '内部备注内容' : '公开回复内容'" required maxlength="8000" />
          <div class="row">
            <input ref="fileInput" type="file" hidden multiple accept=".png,.jpg,.jpeg,.webp,.pdf,.txt,.log" @change="onFilePick" />
            <PillButton variant="secondary" icon="upload" @click="fileInput?.click()">选择附件</PillButton>
            <span class="form-help" aria-live="polite">{{ replyFiles.length ? '已选 ' + replyFiles.length + ' 个文件' : '未选择文件' }}</span>
            <HintIcon label="附件说明" text="最多 5 个文件，每个不超过 5 MiB，附件与消息的可见范围相同。" />
          </div>
          <div v-if="replyFiles.length" class="stack form-help">
            <span v-for="f in replyFiles" :key="f.name + f.size">{{ f.name }}（{{ formatBytes(f.size) }}）</span>
          </div>
          <div class="form-actions">
            <PillButton type="submit" icon="arrow" :loading="busy"
              :disabled="!replyBody.trim() || (visibility === 'public' && current.state === 'closed')">
              {{ visibility === 'internal' ? '保存内部备注' : '发送公开回复' }}
            </PillButton>
          </div>
        </form>
      </div>
    </Sheet>
  </div>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
@container (42rem <= width < 69rem) {
  .filter-bar { grid-template-columns: repeat(4, minmax(0, 1fr)) }
}
.tickets-table th { white-space: nowrap }
@container (width > 1060px) {
  .tickets-table { table-layout: fixed }
  .tickets-table th:nth-child(2) { width: 16% }
  .tickets-table th:nth-child(3) { width: 7rem }
  .tickets-table th:nth-child(4) { width: 8.5rem }
  .tickets-table th:nth-child(5) { width: 16.5% }
  .tickets-table th:nth-child(6) { width: 7.75rem }
  .tickets-table th:nth-child(7) { width: 8.25rem }
}
.time-text { overflow-wrap: normal }
.cell { display: grid; gap: var(--space-xs); min-width: 0 }
.visibility { flex: 1 }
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
.att-link { display: inline-flex; align-items: center; gap: var(--space-xs); padding: var(--space-xs) var(--space-sm); border-radius: var(--radius-pill); background: var(--surface); border: var(--line) solid var(--border); text-decoration: none; max-width: 100%; overflow-wrap: anywhere }
</style>
