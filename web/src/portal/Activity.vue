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
  <Card>
    <template #title><Icon name="order" module />{{ admin ? '审计日志' : '我的安全活动' }}</template>
    <form v-if="admin" class="stack" @submit.prevent="load()">
      <div class="pair">
        <Field v-model.trim="filters.target" label="对象 ID" />
        <Field v-model.trim="filters.action" label="操作" placeholder="例如 session.login" />
        <Field v-model.trim="filters.request_id" label="请求号" />
        <label class="stack">结果
          <select v-model="filters.outcome">
            <option value="">全部结果</option><option value="success">成功</option>
            <option value="failure">失败</option><option value="denied">拒绝</option>
          </select>
        </label>
      </div>
      <PillButton type="submit" :loading="busy">查询审计日志</PillButton>
    </form>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-if="!busy && !items.length" class="secondary">暂无可见记录。</p>
    <article v-for="(item, i) in items" :key="i" class="detail stack">
      <div class="row spread">
        <h3>{{ labels[item.action] || item.action }}</h3>
        <StatusBadge :status="item.outcome === 'success' ? 'normal' : 'terminated'"
          :label="item.outcome === 'success' ? '成功' : item.outcome === 'denied' ? '拒绝' : '失败'" />
      </div>
      <span class="secondary small">{{ date(item.occurredAt) }} · {{ item.action }}</span>
      <template v-if="admin">
        <span class="mono">操作者 {{ item.actor || '—' }} · 对象 {{ item.target }}</span>
        <span v-if="item.metadata && Object.keys(item.metadata).length" class="mono">{{ JSON.stringify(item.metadata) }}</span>
      </template>
      <span class="secondary mono">请求号 {{ item.requestId }}</span>
    </article>
    <div class="row spread">
      <PillButton variant="secondary" :disabled="busy || !offset" @click="load(offset - 50)">上一页</PillButton>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新</PillButton>
      <PillButton variant="secondary" :disabled="busy || items.length < 50" @click="load(offset + 50)">下一页</PillButton>
    </div>
  </Card>
</template>
