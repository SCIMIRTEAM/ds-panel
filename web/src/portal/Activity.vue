<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, date, message } from './api'

const props = defineProps<{ admin?: boolean }>()
type Entry = { actor?: string; target?: string; action: string; outcome: string; requestId: string; occurredAt: string; metadata?: Record<string, unknown> }
const items = ref<Entry[]>([])
const busy = ref(false)
const offset = ref(0)
const error = ref('')
const filters = reactive({ action: '', target: '', request_id: '', outcome: '' })
const labels: Record<string, string> = {
  'session.login': '登录', 'session.reauth': '身份复核', 'session.logout': '退出登录', 'session.revoke': '撤销会话',
  'account.register': '注册账号', 'account.password': '修改密码', 'account.profile': '编辑资料', 'account.theme': '更改外观',
  'mfa.challenge': '发起二步验证', 'mfa.enroll': '开始绑定验证器', 'mfa.activate': '启用多因素认证',
  'mfa.disable': '解绑验证器', 'mfa.regenerate': '更新恢复码', 'mfa.recovery_used': '使用恢复码', 'mfa.verify': '二步验证',
  'admin.roles': '调整角色', 'admin.status': '更改账号状态', 'admin.registration': '更改注册设置',
  'admin.revoke': '撤销全部会话', 'admin.mfa_reset': '重置验证器', 'admin.recover': '签发恢复令牌',
  'recovery.complete': '重设密码', 'admin.adjust_check': '校验调账权限', 'site.install': '安装站点',
}
async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const query = new URLSearchParams({ ...filters, offset: String(start) })
    const path = props.admin ? 'admin/audit' : 'me/activity'
    items.value = (await api<{ events: Entry[] }>(path + '?' + query)).events
    offset.value = start
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
onMounted(() => load())
</script>

<template>
  <Card class="activity-card">
    <template #title><Icon name="activity" module />{{ admin ? '审计日志' : '我的安全活动' }}</template>
    <template #action><span class="chip count-chip">{{ items.length }} 条</span></template>

    <form v-if="admin" class="stack filter-block" @submit.prevent="load()">
      <div class="filter-grid">
        <Field v-model.trim="filters.target" label="对象 ID" />
        <Field v-model.trim="filters.action" label="操作" placeholder="例如 session.login" />
        <Field v-model.trim="filters.request_id" label="请求号" />
        <label class="stack outcome-label">结果
          <select v-model="filters.outcome">
            <option value="">全部结果</option><option value="success">成功</option>
            <option value="failure">失败</option><option value="denied">拒绝</option>
          </select>
        </label>
      </div>
      <div class="action-row"><PillButton type="submit" icon="search" :loading="busy">查询审计日志</PillButton></div>
    </form>
    <p v-if="error" role="alert" class="alert-box">{{ error }}</p>
    <p v-if="!busy && !items.length" class="empty-box empty-activity">暂无可见记录。</p>
    <div v-if="items.length" class="data-table-wrap activity-wrap">
      <table class="data-table activity-table">
        <thead>
          <tr>
            <th scope="col">操作</th>
            <th scope="col">结果</th>
            <th scope="col">时间</th>
            <th v-if="admin" scope="col">操作者与对象</th>
            <th scope="col">请求号</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(item, i) in items" :key="i">
            <td data-label="操作">
              <div class="cell action-cell">
                <h3 class="action-title">{{ labels[item.action] || item.action }}</h3>
                <span class="mono small secondary">{{ item.action }}</span>
              </div>
            </td>
            <td data-label="结果">
              <div class="cell badge-cell">
                <StatusBadge :status="item.outcome === 'success' ? 'normal' : 'terminated'"
                  :label="item.outcome === 'success' ? '成功' : item.outcome === 'denied' ? '拒绝' : '失败'" />
              </div>
            </td>
            <td data-label="时间">
              <div class="cell small secondary">{{ date(item.occurredAt) }}</div>
            </td>
            <td v-if="admin" data-label="操作者与对象">
              <div class="cell mono small admin-target">
                <span>操作者 {{ item.actor || '—' }} · 对象 {{ item.target }}</span>
                <span v-if="item.metadata && Object.keys(item.metadata).length" class="secondary metadata">{{ JSON.stringify(item.metadata) }}</span>
              </div>
            </td>
            <td data-label="请求号">
              <div class="cell mono small req-id">{{ item.requestId }}</div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="row spread pager">
      <PillButton variant="secondary" :disabled="busy || !offset" @click="load(offset - 50)">上一页</PillButton>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新</PillButton>
      <PillButton variant="secondary" :disabled="busy || items.length < 50" @click="load(offset + 50)">下一页</PillButton>
    </div>
  </Card>
</template>

<style scoped>
.activity-card { min-width: 0; gap: var(--space-lg) }
.count-chip { background: var(--surface-subtle); color: var(--text-secondary) }
.filter-block { min-width: 0 }
.filter-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 190px), 1fr)); gap: var(--space-md); align-items: end }
.outcome-label { font: var(--label) }
.outcome-label select {
  min-width: 0; max-width: 100%; width: 100%; min-height: 46px;
  color: inherit; font: var(--body); border: var(--line) solid var(--field-edge);
  background: var(--well); border-radius: var(--radius-control); padding: var(--space-md);
}
.alert-box { padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
.empty-activity { font: var(--body) }
.activity-table :is(th, td) { overflow-wrap: anywhere }
.cell { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 4px; justify-items: start }
.action-title { font: var(--body-strong); overflow-wrap: anywhere; min-width: 0 }
.action-cell strong { color: var(--heading); font: var(--body-strong) }
.badge-cell, .req-id { justify-items: end; text-align: right }
.admin-target { overflow-wrap: anywhere; justify-items: start; text-align: left }
.metadata { font-size: .72rem }
.pager { gap: var(--space-xs) }
@media (max-width: 640px) {
  .activity-table .cell { justify-self: stretch; text-align: right; justify-items: end }
  .activity-table .admin-target { justify-items: end }
}
</style>
