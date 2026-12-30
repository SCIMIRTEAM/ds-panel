<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message } from '../portal/api'
import { localDate } from '../portal/commerce'
import {
  announcementBadge, announcementStates,
  localInputToRFC3339, toLocalDateTimeInput, type Announcement,
} from '../portal/support'

const audiences = { public: '所有人', authenticated: '已登录用户' }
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
      ? '已设置定时发布。'
      : res.announcement.state === 'published'
        ? '公告已发布。'
        : '草稿已保存。'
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
    notice.value = '公告已发布。'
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
    notice.value = '公告已撤回。'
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
  <div class="page stack">
    <PageHeader title="公告管理">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新</PillButton>
        <PillButton icon="plus" :disabled="busy" @click="openEditor()">新建公告</PillButton>
      </template>
    </PageHeader>

    <form class="filter-bar" @submit.prevent="load(0)">
      <Field v-model="queryText" label="搜索公告" placeholder="标题或正文" icon="search" />
      <label>状态
        <select v-model="stateFilter">
          <option value="">全部状态</option>
          <option v-for="(label, key) in announcementStates" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label>受众范围
        <select v-model="audienceFilter">
          <option value="">全部受众</option>
          <option v-for="(label, key) in audiences" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label>排序
        <select v-model="sortKey">
          <option value="updated_at">更新时间</option>
          <option value="publish_at">发布时间</option>
          <option value="created_at">创建时间</option>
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

    <p v-if="notice" role="status" class="form-help">{{ notice }}</p>
    <Card v-if="failure || !list">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load(offset)" />
    </Card>
    <Card v-else-if="!list.length">
      <LoadState state="empty" title="暂无公告" />
    </Card>
    <div v-else class="card-grid">
      <Card v-for="(a, i) in list" :key="a.id" class="announcement" :entrance="i">
        <template #title><Icon name="megaphone" module /><span class="title">{{ a.title }}</span></template>
        <div class="row">
          <StatusBadge :status="announcementBadge(a.state)" :label="announcementStates[a.state] ?? '未知状态'" />
          <StatusBadge v-if="a.pinned" status="checking" label="置顶" icon="pin" />
          <StatusBadge status="suspended" :label="audiences[a.audience] ?? '未知受众'" />
        </div>
        <p class="plain-text small">{{ a.body }}</p>
        <dl class="facts">
          <div><dt>发布时间</dt><dd>{{ a.publishAt ? localDate(a.publishAt) : '未设置' }}</dd></div>
          <div v-if="a.expireAt"><dt>到期时间</dt><dd>{{ localDate(a.expireAt) }}</dd></div>
          <div v-if="a.withdrawnAt"><dt>撤回时间</dt><dd>{{ localDate(a.withdrawnAt) }}</dd></div>
        </dl>
        <template #footer>
          <div class="form-actions">
            <PillButton size="small" variant="secondary" icon="edit" @click="openEditor(a)">编辑</PillButton>
            <PillButton v-if="a.state === 'published' || a.state === 'scheduled'" size="small" variant="outline" :disabled="busy" @click="withdraw(a)">撤回</PillButton>
            <PillButton v-if="a.state === 'draft' || a.state === 'scheduled' || a.state === 'withdrawn'" size="small" :disabled="busy" @click="publishNow(a)">立即发布</PillButton>
          </div>
        </template>
      </Card>
    </div>

    <div v-if="offset || list?.length === 50" class="pager">
      <PillButton variant="secondary" size="small" :disabled="!offset || busy" @click="load(offset - 50)">上一页</PillButton>
      <span>第 {{ offset / 50 + 1 }} 页</span>
      <PillButton variant="secondary" size="small" :disabled="list?.length !== 50 || busy" @click="load(offset + 50)">下一页</PillButton>
    </div>

    <Sheet v-model="open" :title="editingId ? '编辑公告' : '新建公告'">
      <form class="trade stack" @submit.prevent="save">
        <Field v-model="title" label="公告标题" required maxlength="160" />
        <Field v-model="body" type="multiline" label="公告正文" required maxlength="16000" placeholder="仅支持纯文本" />
        <div class="form-grid">
          <label>受众范围
            <select v-model="audience">
              <option v-for="(label, key) in audiences" :key="key" :value="key">{{ label }}</option>
            </select>
          </label>
          <label>发布方式
            <select v-model="actionMode">
              <option value="draft">保存草稿</option>
              <option value="publish">立即发布</option>
              <option value="schedule">定时发布</option>
            </select>
          </label>
          <label>发布时间{{ actionMode === 'schedule' ? '（必填）' : '（可选）' }}
            <span class="date-field">
              <input v-model="publishLocal" type="datetime-local" :required="actionMode === 'schedule'" />
              <span v-if="!publishLocal" aria-hidden="true">选择日期和时间</span>
            </span>
          </label>
          <label>到期时间（可选）
            <span class="date-field">
              <input v-model="expireLocal" type="datetime-local" />
              <span v-if="!expireLocal" aria-hidden="true">须晚于发布时间</span>
            </span>
          </label>
          <div class="row full">
            <label class="row check-row">
              <input v-model="pinned" type="checkbox" />置顶公告
            </label>
            <HintIcon label="置顶说明" text="在相同受众的有效公告中优先展示。" />
          </div>
        </div>
        <p v-if="error" role="alert">{{ error }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="open = false">取消</PillButton>
          <PillButton type="submit" icon="check" :loading="busy" :disabled="!title.trim() || !body.trim()">
            {{ actionMode === 'draft' ? '保存草稿' : actionMode === 'schedule' ? '定时发布' : '立即发布' }}
          </PillButton>
        </div>
      </form>
    </Sheet>
  </div>
</template>

<style scoped>
.card-grid .announcement { grid-template-rows: auto auto 1fr auto auto }
.title { flex: 1 }
.announcement .form-actions { width: 100% }
.facts { display: grid; gap: var(--space-xs); margin: 0; font: var(--body-small) }
.facts > div { display: flex; justify-content: space-between; gap: var(--space-sm) }
.facts dt { color: var(--text-secondary); flex: none }
.facts dd { margin: 0; text-align: right }
.date-field { display: grid; grid-template-columns: minmax(0, 1fr); align-items: center }
.date-field > * { grid-area: 1 / 1 }
.date-field > span {
  margin-inline: var(--field-padding) var(--space-huge);
  pointer-events: none; color: var(--text-secondary); font: var(--body);
}
.date-field input:not(:focus):has(+ span)::-webkit-datetime-edit { opacity: 0 }
.date-field input:focus + span { visibility: hidden }
.check-row { min-height: var(--control-height); cursor: pointer }
.check-row input { width: 20px; height: 20px; accent-color: var(--brand-primary) }
</style>
