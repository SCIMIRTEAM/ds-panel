<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import Activity from '../portal/Activity.vue'
import Reauth from '../portal/Reauth.vue'
import { api, date, message, refresh, roles, session, type User } from '../portal/api'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'

type Detail = User & { status: 'active' | 'disabled'; created: string }
const tab = ref('users')
const users = ref<Detail[]>([])
const selected = ref<Detail>()
const assigned = ref<string[]>([])
const filters = reactive({ q: '', role: '', status: '', sort: 'created', direction: 'desc' })
const offset = ref(0)
const error = ref('')
const note = ref('')
const token = ref('')
const operation = ref('')
const reason = ref('')
const confirming = ref(false)
const busy = ref(false)
const owner = computed(() => session.value?.account.roles.includes('owner'))
const self = computed(() => selected.value?.id === session.value?.account.id)
const manageable = computed(() => owner.value || (!self.value && !selected.value?.roles.some(r => ['admin', 'owner'].includes(r))))
const disabled = computed(() => busy.value || !session.value?.account.recent)
const sensitive = computed(() => operation.value === 'recover' || operation.value === 'reset-mfa')
const labels = computed<Record<string, string>>(() => ({
  registration: session.value?.registration ? '关闭注册' : '开启注册',
  roles: '保存角色', status: selected.value?.status === 'active' ? '停用账号' : '启用账号',
  revoke: '撤销全部会话', recover: '签发恢复令牌', 'reset-mfa': '重置多因素认证',
}))
async function run(work: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = note.value = ''
  try { await work() }
  catch (e) { error.value = message(e) }
  finally { busy.value = false }
}
async function find(start: number) {
  const query = new URLSearchParams({ ...filters, offset: String(start) })
  users.value = (await api<{ users: Detail[] }>('admin/users?' + query)).users
  offset.value = start
}
async function detail(id: string) {
  const { user } = await api<{ user: Detail }>('admin/users?id=' + encodeURIComponent(id))
  selected.value = user
  assigned.value = [...user.roles]
}
function ask(action: string) {
  operation.value = action
  reason.value = ''
  confirming.value = true
}
function apply() {
  confirming.value = false
  run(async () => {
    const action = operation.value
    if (action === 'registration') {
      await api('admin/registration', { enabled: !session.value!.registration })
      await refresh()
    } else {
      const target = selected.value!
      const response = await api<{ recoveryToken?: string }>('admin/users/' + action, {
        id: target.id, reason: reason.value, roles: assigned.value, enabled: target.status !== 'active',
      })
      if (self.value) { location.replace('/login'); return }
      if (response.recoveryToken) token.value = response.recoveryToken
      await detail(target.id)
      await find(offset.value)
    }
    note.value = '操作已完成，已记录审计事件。'
  })
}
watch(tab, () => { token.value = '' })
onMounted(() => run(() => find(0)))
</script>

<template>
  <div v-if="session" class="stack users-page">
    <header class="page-header">
      <div>
        <h1>管理后台</h1>
        <p>账号目录、角色授权、安全复核与审计追踪</p>
      </div>
      <Segments v-model="tab" label="后台页面" :options="[
        { label: '用户管理', value: 'users' }, { label: '审计日志', value: 'audit' },
      ]" />
    </header>

    <Activity v-if="tab === 'audit'" admin />
    <div v-else class="management">
      <aside class="side-stack">
        <Reauth />
        <Card>
          <template #title><Icon name="sliders" module />公开注册</template>
          <div><StatusBadge :status="session.registration ? 'normal' : 'suspended'" :label="session.registration ? '已开启' : '已关闭'" /></div>
          <p class="secondary small">控制访客是否可以通过公开入口创建新账号。</p>
          <div><PillButton variant="secondary" :disabled="disabled" @click="ask('registration')">{{ labels.registration }}</PillButton></div>
        </Card>
      </aside>

      <section class="main-stack">
        <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
        <p v-if="note" role="status" class="notice-banner">{{ note }}</p>

        <Card v-if="token" paper>
          <template #title>一次性恢复令牌</template>
          <p>请核实目标身份，并通过独立安全渠道交付。令牌 15 分钟内有效，仅展示一次。</p>
          <code class="mono token-code" data-grant>{{ token }}</code>
          <div><PillButton variant="secondary" @click="token = ''">完成交付</PillButton></div>
        </Card>

        <Card v-if="selected">
          <template #title><Icon name="user" module />用户详情</template>
          <template #action><PillButton variant="ghost" :disabled="busy || !!token" @click="selected = undefined">返回列表</PillButton></template>
          <div class="identity-block">
            <h3>{{ selected.name || selected.email }}</h3>
            <p class="secondary">{{ selected.email }}</p>
            <span class="mono small secondary">{{ selected.id }}</span>
          </div>
          <p class="small secondary">注册于 {{ date(selected.created) }}</p>
          <div class="row">
            <StatusBadge :status="selected.status === 'active' ? 'normal' : 'suspended'" :label="selected.status === 'active' ? '已启用' : '已停用'" />
            <StatusBadge :status="selected.mfa ? 'normal' : 'suspended'" :label="selected.mfa ? 'MFA 已绑定' : 'MFA 未绑定'" />
          </div>
          <h3 class="role-heading">角色</h3>
          <div class="role-grid">
            <label v-for="(label, value) in roles" :key="value" class="role-option">
              <input v-model="assigned" type="checkbox" :value="value"
                :disabled="!manageable || (!owner && ['owner', 'admin'].includes(value))" />
              <span>{{ label }}</span>
            </label>
          </div>
          <div v-if="manageable && !token" class="action-row detail-actions">
            <template v-if="selected.status === 'active'">
              <PillButton :disabled="disabled || !assigned.length" @click="ask('roles')">保存角色</PillButton>
              <PillButton variant="secondary" :disabled="disabled" @click="ask('revoke')">撤销全部会话</PillButton>
              <PillButton v-if="!self" variant="secondary" :disabled="disabled" @click="ask('recover')">签发恢复令牌</PillButton>
              <PillButton v-if="!self && selected.mfa" variant="outline" :disabled="disabled" @click="ask('reset-mfa')">重置多因素认证</PillButton>
            </template>
            <PillButton variant="outline" :disabled="disabled" @click="ask('status')">{{ labels.status }}</PillButton>
          </div>
          <p v-if="!manageable" class="secondary small">仅站点所有者可管理此账号。</p>
        </Card>

        <template v-else>
          <form class="toolbar filter-bar" @submit.prevent="run(() => find(0))">
            <Field v-model.trim="filters.q" label="搜索账号" placeholder="邮箱或显示名称" icon="search" />
            <label class="stack filter-control">角色
              <select v-model="filters.role">
                <option value="">全部角色</option>
                <option v-for="(name, key) in roles" :key="key" :value="key">{{ name }}</option>
              </select>
            </label>
            <label class="stack filter-control">状态
              <select v-model="filters.status">
                <option value="">全部状态</option><option value="active">启用</option><option value="disabled">停用</option>
              </select>
            </label>
            <label class="stack filter-control">排序字段
              <select v-model="filters.sort">
                <option value="created">注册时间</option><option value="email">邮箱</option><option value="name">显示名称</option>
              </select>
            </label>
            <label class="stack filter-control">顺序
              <select v-model="filters.direction"><option value="desc">降序</option><option value="asc">升序</option></select>
            </label>
            <PillButton type="submit" class="filter-submit" :loading="busy" icon="search">查询用户</PillButton>
          </form>

          <div class="list-meta row spread">
            <span class="section-label">用户列表</span>
            <span class="secondary small">当前显示 {{ users.length }} 个账号</span>
          </div>

          <div class="data-table-wrap admin-card-table">
            <table class="data-table users-table">
              <thead>
                <tr><th>用户</th><th>角色</th><th>状态</th><th>注册时间</th></tr>
              </thead>
              <tbody>
                <tr v-for="user in users" :key="user.id">
                  <td data-label="用户">
                    <article class="user-cell">
                      <div class="user-id">
                        <strong>{{ user.name || user.email }}</strong>
                        <span v-if="user.name" class="mono small secondary">{{ user.email }}</span>
                      </div>
                      <PillButton variant="secondary" size="small" icon="right" :disabled="busy" @click="run(() => detail(user.id))">查看详情</PillButton>
                    </article>
                  </td>
                  <td data-label="角色">
                    <div class="role-chips">
                      <span v-for="r in user.roles" :key="r" class="chip">{{ roles[r] || r }}</span>
                    </div>
                  </td>
                  <td data-label="状态">
                    <StatusBadge :status="user.status === 'active' ? 'normal' : 'suspended'" :label="user.status === 'active' ? '启用' : '停用'" />
                  </td>
                  <td data-label="注册时间">
                    <time class="small secondary">{{ date(user.created) }}</time>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div v-if="!users.length && !busy" class="empty-box">没有符合条件的用户。</div>

          <div class="pager">
            <PillButton variant="ghost" :disabled="busy || !offset" @click="run(() => find(offset - 50))">上一页</PillButton>
            <span class="secondary small">偏移 {{ offset }}</span>
            <PillButton variant="ghost" :disabled="busy || users.length < 50" @click="run(() => find(offset + 50))">下一页</PillButton>
          </div>
        </template>
      </section>
    </div>

    <Sheet v-model="confirming" :title="labels[operation] || '确认操作'">
      <div class="stack confirm-body">
        <p>{{ operation === 'registration' ? session.site : selected?.email }}</p>
        <p v-if="operation === 'registration'">将立即更改本站公开注册入口。</p>
        <p v-else-if="operation === 'recover'">请确认已核对用户身份。签发新令牌会作废此前的恢复令牌。</p>
        <template v-else>
          <p v-if="operation === 'roles'">新角色为 {{ assigned.map(r => roles[r]).join('、') }}。</p>
          <p v-if="operation === 'reset-mfa'">原验证器和恢复码将失效。</p>
          <p>此账号的全部会话会立即失效。</p>
        </template>
        <template v-if="sensitive">
          <h3>操作原因</h3>
          <Segments v-model="reason" label="操作原因" :options="[
            { value: 'lost_access', label: '凭据遗失' }, { value: 'identity_verified', label: '身份核实' },
            { value: 'security_incident', label: '安全事件' },
          ]" />
        </template>
        <div><PillButton variant="danger" :disabled="disabled || (sensitive && !reason)" @click="apply">确认操作</PillButton></div>
      </div>
    </Sheet>
  </div>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.users-page { min-width: 0 }
.side-stack, .main-stack { display: grid; gap: var(--grid-gap); align-content: start; min-width: 0 }
.management { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--grid-gap); align-items: start }
@media (min-width: 1024px) { .management { grid-template-columns: minmax(0, 300px) minmax(0, 1fr) } }

.alert-banner, .notice-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  font: var(--body); overflow-wrap: anywhere;
}
.alert-banner { background: var(--danger-soft); color: var(--danger); border: var(--line) solid color-mix(in srgb, var(--danger) 24%, var(--border)) }
.notice-banner { background: var(--success-soft); color: var(--success); border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border)) }

.token-code {
  display: block; max-width: 100%; padding: var(--space-md); border-radius: var(--radius-control);
  background: rgb(255 255 255 / 10%); overflow-wrap: anywhere; word-break: break-all;
}
.identity-block { display: grid; gap: var(--space-xs); min-width: 0 }
.role-heading { margin-top: var(--space-xs) }
.role-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 150px), 1fr)); gap: var(--space-sm) }
.role-option {
  display: flex; align-items: center; gap: var(--space-sm); min-height: var(--touch);
  padding: var(--space-sm) var(--space-md); border: var(--line) solid var(--border);
  border-radius: var(--radius-control); background: var(--surface-subtle); cursor: pointer; min-width: 0;
}
.role-grid input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
.detail-actions { margin-top: var(--space-xs) }

.filter-bar {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: end;
  gap: 12px 16px;
  padding: var(--space-lg); background: var(--surface);
  border: var(--line) solid var(--border); border-radius: var(--radius-card);
}
@media (min-width: 1100px) {
  .filter-bar { grid-template-columns: repeat(3, minmax(0, 1fr)) }
}
.filter-bar :deep(.field) { min-width: 0 }
.filter-control { min-width: 0; white-space: nowrap }
.filter-submit { width: 100%; align-self: end }
.users-table { table-layout: fixed }
.users-table th { white-space: nowrap }
.users-table th:nth-child(1) { width: 44% }
.users-table th:nth-child(2) { width: 24% }
.users-table th:nth-child(3) { width: 12% }
.users-table th:nth-child(4) { width: 20% }
@container (max-width: 1060px) {
  .users-table { table-layout: auto }
}
.list-meta { padding-inline: var(--space-xs) }

.user-cell { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--space-sm); min-width: 0; text-align: left }
.user-id { display: grid; gap: 2px; min-width: 0; overflow-wrap: anywhere }
.role-chips { display: flex; flex-wrap: wrap; gap: 6px; min-width: 0 }
.pager { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: var(--space-sm) }
.confirm-body p { line-height: 1.6 }

@media (max-width: 640px) {
  .user-cell { justify-content: flex-end; text-align: right }
  .role-chips { justify-content: flex-end }
  .filter-bar .pill { width: 100% }
  .user-cell :deep(.pill) { width: auto }
}
</style>
