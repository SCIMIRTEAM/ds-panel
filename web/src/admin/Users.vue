<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import Activity from '../portal/Activity.vue'
import Reauth from '../portal/Reauth.vue'
import { api, date, message, refresh, roles, session, type User } from '../portal/api'
import { getAdminPath } from '../shared/adminPath'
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

type Detail = User & { status: 'active' | 'disabled'; created: string }
const tab = ref('users')
const users = ref<Detail[]>()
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
      if (self.value) { location.replace(getAdminPath()); return }
      if (response.recoveryToken) token.value = response.recoveryToken
      await detail(target.id)
      await find(offset.value)
    }
    note.value = '操作已完成。'
  })
}
watch(tab, () => { token.value = '' })
onMounted(() => run(() => find(0)))
</script>

<template>
  <div v-if="session" class="page stack">
    <PageHeader title="管理后台">
      <template #actions>
        <Segments v-model="tab" label="后台页面" :options="[
          { label: '用户管理', value: 'users' }, { label: '审计日志', value: 'audit' },
        ]" />
      </template>
    </PageHeader>

    <Activity v-if="tab === 'audit'" admin />
    <template v-else>
      <aside class="bento-grid">
        <Reauth class="span-6" />
        <Card class="span-6">
          <template #title><Icon name="sliders" module />公开注册</template>
          <template #action><HintIcon label="公开注册说明" text="开启后，访客可自行注册账号。" /></template>
          <div class="row spread">
            <StatusBadge :status="session.registration ? 'normal' : 'suspended'" :label="session.registration ? '已开启' : '已关闭'" />
            <PillButton variant="secondary" :disabled="disabled" @click="ask('registration')">{{ labels.registration }}</PillButton>
          </div>
        </Card>
      </aside>

      <p v-if="error && (users || selected)" role="alert" class="alert-banner">{{ error }}</p>
      <p v-if="note" role="status" class="form-help">{{ note }}</p>

      <Card v-if="token" paper>
        <template #title><Icon name="key" module />一次性恢复令牌</template>
        <p>令牌仅显示一次，15 分钟内有效，请核实身份后通过独立安全渠道交付。</p>
        <code class="mono token-code" data-grant>{{ token }}</code>
        <div class="form-actions"><PillButton variant="secondary" @click="token = ''">完成交付</PillButton></div>
      </Card>

      <Card v-if="selected">
        <template #title><Icon name="user" module />用户详情</template>
        <template #action><PillButton variant="ghost" size="small" :disabled="busy || !!token" @click="selected = undefined">返回列表</PillButton></template>
        <div class="identity-block">
          <h3>{{ selected.name || selected.email }}</h3>
          <p v-if="selected.name" class="secondary">{{ selected.email }}</p>
          <span class="mono small secondary">{{ selected.id }}</span>
        </div>
        <p class="small secondary">注册于 {{ date(selected.created) }}</p>
        <div class="row">
          <StatusBadge :status="selected.status === 'active' ? 'normal' : 'suspended'" :label="selected.status === 'active' ? '已启用' : '已停用'" />
          <StatusBadge :status="selected.mfa ? 'normal' : 'suspended'" :label="selected.mfa ? 'MFA 已绑定' : 'MFA 未绑定'" />
        </div>
        <h3 class="row">
          角色
          <HintIcon v-if="!manageable" label="权限说明" text="仅站点所有者可管理此账号。" />
        </h3>
        <div class="role-grid">
          <label v-for="(label, value) in roles" :key="value" class="role-option">
            <input v-model="assigned" type="checkbox" :value="value"
              :disabled="!manageable || (!owner && ['owner', 'admin'].includes(value))" />
            <span>{{ label }}</span>
          </label>
        </div>
        <div v-if="manageable && !token" class="form-actions">
          <template v-if="selected.status === 'active'">
            <PillButton variant="secondary" :disabled="disabled" @click="ask('revoke')">撤销全部会话</PillButton>
            <PillButton v-if="!self" variant="secondary" :disabled="disabled" @click="ask('recover')">签发恢复令牌</PillButton>
            <PillButton v-if="!self && selected.mfa" variant="outline" :disabled="disabled" @click="ask('reset-mfa')">重置多因素认证</PillButton>
          </template>
          <PillButton variant="outline" :disabled="disabled" @click="ask('status')">{{ labels.status }}</PillButton>
          <PillButton v-if="selected.status === 'active'" :disabled="disabled || !assigned.length" @click="ask('roles')">保存角色</PillButton>
        </div>
      </Card>

      <template v-else>
        <form class="filter-bar" @submit.prevent="run(() => find(0))">
          <Field v-model.trim="filters.q" label="搜索账号" placeholder="邮箱或显示名称" icon="search" />
          <label>角色
            <select v-model="filters.role">
              <option value="">全部角色</option>
              <option v-for="(name, key) in roles" :key="key" :value="key">{{ name }}</option>
            </select>
          </label>
          <label>状态
            <select v-model="filters.status">
              <option value="">全部状态</option><option value="active">启用</option><option value="disabled">停用</option>
            </select>
          </label>
          <label>排序
            <select v-model="filters.sort">
              <option value="created">注册时间</option><option value="email">邮箱</option><option value="name">显示名称</option>
            </select>
          </label>
          <label>顺序
            <select v-model="filters.direction"><option value="desc">降序</option><option value="asc">升序</option></select>
          </label>
          <PillButton type="submit" icon="sliders" :disabled="busy">筛选</PillButton>
        </form>

        <Card v-if="!users">
          <LoadState :state="error ? 'error' : 'loading'" :title="error" @retry="run(() => find(offset))" />
        </Card>
        <Card v-else-if="!users.length"><LoadState state="empty" title="暂无匹配用户" /></Card>
        <div v-else class="data-table-wrap admin-card-table">
          <table class="data-table users-table" :aria-label="'本页共 ' + users.length + ' 个账号'">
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
                  <div class="row role-chips">
                    <StatusBadge v-for="r in user.roles" :key="r" status="checking"
                      :icon="r === 'user' ? 'user' : 'shield'" :label="roles[r] || '其他角色'" />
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

        <div v-if="users" class="pager">
          <PillButton variant="secondary" size="small" :disabled="busy || !offset" @click="run(() => find(offset - 50))">上一页</PillButton>
          <span>第 {{ offset / 50 + 1 }} 页 · {{ users.length }} 个账号</span>
          <PillButton variant="secondary" size="small" :disabled="busy || users.length < 50" @click="run(() => find(offset + 50))">下一页</PillButton>
        </div>
      </template>
    </template>

    <Sheet v-model="confirming" :title="labels[operation] || '确认操作'">
      <div class="stack">
        <p>{{ operation === 'registration' ? session.site : selected?.email }}</p>
        <p v-if="operation === 'registration'">注册设置将立即生效。</p>
        <p v-else-if="operation === 'recover'">新令牌会使旧令牌失效，请先核实用户身份。</p>
        <template v-else>
          <p v-if="operation === 'roles'">新角色为 {{ assigned.map(r => roles[r]).join('、') }}。</p>
          <p v-if="operation === 'reset-mfa'">原验证器、恢复码和全部会话将立即失效。</p>
          <p v-else>此账号的全部会话将立即失效。</p>
        </template>
        <template v-if="sensitive">
          <h3>操作原因</h3>
          <Segments v-model="reason" label="操作原因" :options="[
            { value: 'lost_access', label: '凭据遗失' }, { value: 'identity_verified', label: '身份核实' },
            { value: 'security_incident', label: '安全事件' },
          ]" />
        </template>
        <div class="form-actions">
          <PillButton variant="secondary" @click="confirming = false">取消</PillButton>
          <PillButton variant="danger" :disabled="disabled || (sensitive && !reason)" @click="apply">确认操作</PillButton>
        </div>
      </div>
    </Sheet>
  </div>
</template>

<style src="../ui/admin-layout.css"></style>

<style scoped>
.alert-banner {
  padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--danger-soft); color: var(--danger);
}
.token-code {
  display: block; max-width: 100%; padding: var(--space-md); border-radius: var(--radius-control);
  background: rgb(255 255 255 / 10%); overflow-wrap: anywhere; word-break: break-all;
}
.identity-block { display: grid; gap: var(--space-xs); min-width: 0 }
.role-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 150px), 1fr)); gap: var(--space-sm) }
.role-option {
  display: flex; align-items: center; gap: var(--space-sm); min-height: var(--control-height);
  padding: var(--space-sm) var(--space-md); border: var(--line) solid var(--border);
  border-radius: var(--radius-control); background: var(--surface-subtle); cursor: pointer; min-width: 0;
}
.role-grid input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
.users-table { table-layout: fixed }
.users-table th { white-space: nowrap }
.users-table th:nth-child(1) { width: 44% }
.users-table th:nth-child(2) { width: 24% }
.users-table th:nth-child(3) { width: 12% }
.users-table th:nth-child(4) { width: 20% }

.user-cell { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--space-sm); min-width: 0 }
.user-id { display: grid; gap: var(--space-xxs); min-width: 0 }
@container (max-width: 1060px) {
  .users-table { table-layout: auto }
  .role-chips { justify-content: flex-end }
}
</style>
