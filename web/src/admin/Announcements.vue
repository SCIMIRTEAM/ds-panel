<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message } from '../portal/api'
import { localDate } from '../portal/commerce'
import {
  announcementAudiences, announcementBadge, announcementStates,
  localInputToRFC3339, toLocalDateTimeInput, type Announcement,
} from '../portal/support'

const list = ref<Announcement[]>()
const stateFilter = ref('')
const audienceFilter = ref('')
const queryText = ref('')
const sortKey = ref('updated_at')
const direction = ref('desc')
const offset = ref(0)

const busy = ref(false)
const failure = ref('')
const notice = ref('')
const error = ref('')

const open = ref(false)
const editingId = ref('')
const editingVersion = ref(1)
const title = ref('')
const body = ref('')
const audience = ref<'public' | 'authenticated'>('public')
const pinned = ref(false)
const actionMode = ref<'draft' | 'publish' | 'schedule'>('publish')
const publishLocal = ref('')
const expireLocal = ref('')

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
  if (audienceFilter.value) q.set('audience', audienceFilter.value)
  if (queryText.value.trim()) q.set('q', queryText.value.trim())
  try {
    list.value = (await api<{ announcements: Announcement[] }>('admin/announcements?' + q)).announcements
    offset.value = start
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
}

function openEditor(item?: Announcement) {
  error.value = ''
  if (item) {
    editingId.value = item.id
    editingVersion.value = item.version
    title.value = item.title
    body.value = item.body
    audience.value = item.audience
    pinned.value = item.pinned
    publishLocal.value = toLocalDateTimeInput(item.publishAt)
    expireLocal.value = toLocalDateTimeInput(item.expireAt)
    actionMode.value = item.state === 'scheduled' ? 'schedule' : item.state === 'published' ? 'publish' : 'draft'
  } else {
    editingId.value = ''
    editingVersion.value = 1
    title.value = ''
    body.value = ''
    audience.value = 'public'
    pinned.value = false
    publishLocal.value = ''
    expireLocal.value = ''
    actionMode.value = 'publish'
  }
  open.value = true
}

async function save() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await api<{ announcement: Announcement }>('admin/announcements', {
      id: editingId.value,
      version: editingVersion.value,
      title: title.value.trim(),
      body: body.value.trim(),
      audience: audience.value,
      pinned: pinned.value,
      publishAt: localInputToRFC3339(publishLocal.value),
      expireAt: localInputToRFC3339(expireLocal.value),
      action: actionMode.value,
    })
    open.value = false
    notice.value = res.announcement.state === 'scheduled'
      ? '定时公告已安排上线。'
      : res.announcement.state === 'published'
        ? '公告已发布生效。'
        : '公告草稿已保存。'
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
  if (!error.value) await load(offset.value)
}

async function publishNow(item: Announcement) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    await api('admin/announcements/publish', { id: item.id, version: item.version })
    notice.value = '公告已立即发布。'
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
  if (!failure.value) await load(offset.value)
}

async function withdraw(item: Announcement) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    await api('admin/announcements/withdraw', { id: item.id, version: item.version })
    notice.value = '公告已立即撤回下线。'
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
  if (!failure.value) await load(offset.value)
}

onMounted(load)
</script>

<template>
  <div class="page-header">
    <div class="titles">
      <h1>公告管理</h1>
      <p>按受众隔离展示，支持草稿、立即发布与定时上线</p>
    </div>
    <div class="action-row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新</PillButton>
      <PillButton icon="inbox" :disabled="busy" @click="openEditor()">新建公告</PillButton>
    </div>
  </div>

  <form class="toolbar ann-filters" @submit.prevent="load(0)">
    <Field v-model="queryText" label="搜索标题或正文" />
    <label class="filter">状态
      <select v-model="stateFilter">
        <option value="">全部状态</option>
        <option v-for="(label, key) in announcementStates" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <label class="filter">受众范围
      <select v-model="audienceFilter">
        <option value="">全部受众</option>
        <option v-for="(label, key) in announcementAudiences" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <label class="filter">排序
      <select v-model="sortKey">
        <option value="updated_at">按更新时间</option>
        <option value="publish_at">按发布时间</option>
        <option value="created_at">按创建时间</option>
      </select>
    </label>
    <label class="filter">方向
      <select v-model="direction">
        <option value="desc">降序</option>
        <option value="asc">升序</option>
      </select>
    </label>
    <PillButton type="submit" variant="secondary" :disabled="busy">筛选</PillButton>
  </form>

  <p v-if="notice" role="status" class="notice">{{ notice }}</p>
  <Card v-if="failure || !list">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load(offset)" />
  </Card>
  <Card v-else-if="!list.length">
    <LoadState state="empty" title="暂无公告" description="可创建草稿、立即发布或安排定时发布公告，并按公开或已登录受众隔离展示。" />
  </Card>
  <div v-else class="card-grid">
    <Card v-for="(a, i) in list" :key="a.id" :entrance="i">
      <template #title><Icon name="megaphone" module />{{ a.title }}</template>
      <template #action>
        <StatusBadge :status="announcementBadge(a.state)" :label="announcementStates[a.state] ?? a.state" />
      </template>
      <div class="row wrap">
        <StatusBadge v-if="a.pinned" status="checking" label="置顶" icon="pin" />
        <StatusBadge status="suspended" :label="announcementAudiences[a.audience] ?? a.audience" />
      </div>
      <p class="plain-text small">{{ a.body }}</p>
      <dl class="facts">
        <div><dt>发布时间</dt><dd>{{ a.publishAt ? localDate(a.publishAt) : '尚未设置' }}</dd></div>
        <div v-if="a.expireAt"><dt>到期时间</dt><dd>{{ localDate(a.expireAt) }}</dd></div>
        <div v-if="a.withdrawnAt"><dt>撤回时间</dt><dd>{{ localDate(a.withdrawnAt) }}</dd></div>
      </dl>
      <template #footer>
        <PillButton variant="secondary" icon="edit" @click="openEditor(a)">编辑</PillButton>
        <PillButton v-if="a.state === 'draft' || a.state === 'scheduled' || a.state === 'withdrawn'" variant="ghost" icon="megaphone" :disabled="busy" @click="publishNow(a)">立即发布</PillButton>
        <PillButton v-if="a.state === 'published' || a.state === 'scheduled'" variant="outline" icon="close" :disabled="busy" @click="withdraw(a)">撤回下线</PillButton>
      </template>
    </Card>
  </div>

  <div v-if="offset || list?.length === 50" class="row spread">
    <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 50)">上一页</PillButton>
    <PillButton variant="secondary" :disabled="list?.length !== 50 || busy" @click="load(offset + 50)">下一页</PillButton>
  </div>

  <Sheet v-model="open" :title="editingId ? '编辑公告' : '新建公告'">
    <form class="trade stack" @submit.prevent="save">
      <Field v-model="title" label="公告标题" required maxlength="160" placeholder="输入简明清晰的标题" />
      <Field v-model="body" type="multiline" label="公告正文（纯文本安全渲染）" required maxlength="16000" placeholder="仅纯文本展示，不会执行 HTML 或脚本" />
      <div class="pair">
        <label class="stack">受众范围
          <select v-model="audience">
            <option value="public">公开（含未登录访客）</option>
            <option value="authenticated">仅已登录用户</option>
          </select>
        </label>
        <label class="stack">发布方式
          <select v-model="actionMode">
            <option value="draft">保存草稿</option>
            <option value="publish">立即发布</option>
            <option value="schedule">定时发布</option>
          </select>
        </label>
      </div>
      <label class="row check-row">
        <input v-model="pinned" type="checkbox" />
        <span>置顶公告（在同受众有效公告中优先展示）</span>
      </label>
      <div class="pair">
        <label class="stack small">发布时间{{ actionMode === 'schedule' ? '（必填）' : '（可选）' }}
          <input v-model="publishLocal" class="dt-input" type="datetime-local" :required="actionMode === 'schedule'" />
        </label>
        <label class="stack small">到期时间（可选，须晚于发布时间）
          <input v-model="expireLocal" class="dt-input" type="datetime-local" />
        </label>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" icon="check" size="large" :loading="busy" :disabled="!title.trim() || !body.trim()">
        {{ actionMode === 'draft' ? '保存草稿' : actionMode === 'schedule' ? '保存定时发布' : '立即发布公告' }}
      </PillButton>
    </form>
  </Sheet>
</template>

<style scoped>
.spread { justify-content: space-between }
.ann-filters select, .trade select, .trade input { min-width: 0; max-width: 100% }
.ann-filters select { width: 100% }
.ann-filters { align-items: end }
.ann-filters > :not(button) { flex: 1 1 160px; min-width: 0 }
.filter { display: grid; gap: var(--space-xs); font: var(--label); min-width: 0 }
.notice {
  margin: 0;
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-control);
  border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border));
  background: var(--success-soft);
  color: var(--success);
  font: var(--body-small);
}
.facts { display: grid; gap: var(--space-xs); margin: 0; font: var(--body-small) }
.facts > div { display: flex; justify-content: space-between; gap: var(--space-sm) }
.facts dt { color: var(--text-secondary); flex: none }
.facts dd { margin: 0; text-align: right; overflow-wrap: anywhere }
.plain-text { white-space: pre-wrap; overflow-wrap: anywhere; margin: 0 }
.pair { display: grid; gap: var(--space-md); grid-template-columns: minmax(0, 1fr) }
@media (min-width: 580px) { .pair { grid-template-columns: repeat(2, minmax(0, 1fr)) } }
.check-row { min-height: var(--touch); cursor: pointer }
.check-row input { width: 18px; height: 18px }
.dt-input { min-height: 46px; width: 100%; border-radius: var(--radius-control); border: var(--line) solid var(--field-edge); background: var(--well); color: inherit; padding: var(--space-sm) var(--space-md) }
</style>
