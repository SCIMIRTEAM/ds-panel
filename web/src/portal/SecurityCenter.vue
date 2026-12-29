<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Activity from './Activity.vue'
import Reauth from './Reauth.vue'
import { api, date, message, passwordHint, refresh, session } from './api'

type Login = { id: string; created: string; seen: string; expires: string; current: boolean }
type Binding = { secret: string; uri: string }
const tabs = [
  { label: '资料', value: 'profile' }, { label: '安全', value: 'security' },
  { label: '会话', value: 'sessions' }, { label: '活动', value: 'activity' },
]
const tab = ref(location.hash === '#security' ? 'security' : 'profile')
const name = ref(session.value!.account.name)
const password = ref('')
const current = ref('')
const confirm = ref('')
const code = ref('')
const pending = ref<Binding>()
const codes = ref<string[]>([])
const busy = ref(false)
const notice = ref('')
const failure = ref('')
const sessions = ref<Login[]>([])
const prompt = ref(false)
const operation = ref('')

async function run(work: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  failure.value = notice.value = ''
  try { await work() }
  catch (err) { failure.value = message(err) }
  finally {
    code.value = password.value = current.value = confirm.value = ''
    busy.value = false
  }
}
async function list() {
  sessions.value = (await api<{ sessions: Login[] }>('me/sessions')).sessions
}
function onTab() {
  pending.value = undefined
  codes.value = []
  notice.value = failure.value = code.value = password.value = current.value = confirm.value = ''
  if (tab.value === 'sessions') run(list)
}
watch(tab, onTab)
onMounted(onTab)
function profile() {
  run(async () => {
    await api('me/profile', { name: name.value })
    await refresh()
    notice.value = '个人资料已保存。'
  })
}
function changePassword() {
  run(async () => {
    await api('me/password', { current: current.value, password: password.value, confirm: confirm.value })
    await refresh()
    notice.value = '密码已更改，其他会话已撤销。'
  })
}
function revoke(id?: string) {
  run(async () => {
    await api('me/sessions/revoke', id ? { id } : { others: true })
    await list()
    notice.value = '会话已撤销。'
  })
}
function begin() {
  run(async () => { pending.value = await api<Binding>('me/mfa/enroll', {}) })
}
function factor(action: string) {
  prompt.value = false
  run(async () => {
    const result = await api<{ codes?: string[] }>('me/mfa/' + action, { code: code.value.trim() })
    pending.value = undefined
    codes.value = result.codes ?? []
    await refresh()
    notice.value = action === 'disable' ? '多因素认证已停用。' : '凭据已更新，其他会话已撤销。'
  })
}
function ask(action: string) {
  operation.value = action
  prompt.value = true
}
</script>

<template>
  <div v-if="session" class="stack security-page">
    <header class="page-header">
      <div class="head-copy">
        <span class="eyebrow">ACCOUNT &amp; SECURITY</span>
        <h1>个人中心</h1>
        <p>{{ session.account.email }} · 管理个人资料、登录凭据、会话与安全活动。</p>
      </div>
      <StatusBadge :status="session.account.mfa ? 'normal' : 'unpaid'" :label="session.account.mfa ? '多因素认证已启用' : '未启用多因素认证'" />
    </header>

    <div class="tabs-shell">
      <Segments v-model="tab" label="个人中心" :options="tabs" />
    </div>
    <p v-if="failure" role="alert" class="alert-box">{{ failure }}</p>
    <p v-if="notice" role="status" class="notice-box">{{ notice }}</p>

    <div v-if="tab === 'profile'" class="bento-grid">
      <Card class="span-6">
        <template #title><Icon name="user" module />个人资料</template>
        <div class="account-summary row">
          <span class="avatar-mark"><Icon name="user" :size="22" /></span>
          <div class="stack email-box">
            <strong>{{ session.account.name || '未设置昵称' }}</strong>
            <p class="secondary">{{ session.account.email }}</p>
          </div>
        </div>
        <form class="stack" method="post" @submit.prevent="profile">
          <Field v-model="name" label="显示名称" maxlength="64" />
          <div class="action-row"><PillButton type="submit" icon="check" :loading="busy">保存资料</PillButton></div>
        </form>
      </Card>
      <Card class="span-6">
        <template #title><Icon name="sliders" module />修改密码</template>
        <form class="stack" method="post" @submit.prevent="changePassword">
          <Field v-model="current" type="password" label="当前密码" autocomplete="current-password" required />
          <p class="secondary small hint-text">{{ passwordHint }} 修改后将撤销其他会话。</p>
          <div class="pair">
            <Field v-model="password" type="password" label="新密码" autocomplete="new-password" required />
            <Field v-model="confirm" type="password" label="确认新密码" autocomplete="new-password" required />
          </div>
          <div class="action-row"><PillButton type="submit" icon="lock" :loading="busy">更新密码</PillButton></div>
        </form>
      </Card>
    </div>

    <template v-else-if="tab === 'security'">
      <Card v-if="codes.length" paper class="recovery-card">
        <template #title><Icon name="key" module />保存一次性恢复码</template>
        <p class="paper-note">只显示一次，每组限用一次。请离线保存，离开本页后将无法再次查看。</p>
        <div class="recovery-grid">
          <span v-for="(value, index) in codes" :key="index" class="mono recovery-code" data-recovery>{{ value }}</span>
        </div>
        <div class="action-row"><PillButton variant="secondary" icon="check" @click="codes = []">我已保存</PillButton></div>
      </Card>
      <div v-else class="bento-grid">
        <Reauth class="span-6 reauth-cell" />
        <Card class="span-6 mfa-card">
          <template #title><Icon name="check" module />多因素认证</template>
          <div><StatusBadge :status="session.account.mfa ? 'normal' : 'suspended'" :label="session.account.mfa ? '已启用' : '未启用'" /></div>
          <template v-if="session.account.mfa">
            <p class="secondary mfa-desc">动态码每 30 秒更换一次，已使用的动态码不可重复验证。</p>
            <div class="action-row">
              <PillButton :disabled="!session.account.recent || busy" @click="ask('regenerate')">重新生成恢复码</PillButton>
              <PillButton variant="outline" :disabled="!session.account.recent || busy" @click="ask('disable')">停用多因素认证</PillButton>
            </div>
          </template>
          <template v-else-if="pending && session.account.recent">
            <p class="mfa-desc">将以下密钥添加到你的验证器，选择基于时间的 6 位动态码。请在 5 分钟内完成验证。</p>
            <code class="mono seed-box" data-seed>{{ pending.secret }}</code>
            <details class="uri-details"><summary>查看验证器 URI</summary><code class="mono uri-code">{{ pending.uri }}</code></details>
            <form class="stack" method="post" @submit.prevent="factor('activate')">
              <Field v-model="code" label="验证器动态码" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" required />
              <div class="action-row"><PillButton type="submit" icon="shield" :loading="busy">验证并绑定</PillButton></div>
            </form>
          </template>
          <div v-else class="action-row">
            <PillButton :disabled="!session.account.recent" :loading="busy" icon="shield" @click="begin">绑定验证器</PillButton>
          </div>
        </Card>
      </div>
      <Sheet v-model="prompt" title="确认更改安全凭据">
        <div class="trade stack prompt-body">
          <p class="mono secondary">{{ session.account.email }}</p>
          <p>{{ operation === 'disable' ? '解绑后，登录将不再要求动态码。' : '请保存新生成的恢复码。' }}原恢复码和其他会话会立即失效。</p>
          <PillButton variant="danger" icon="shield" @click="factor(operation)">确认更改</PillButton>
        </div>
      </Sheet>
    </template>

    <Card v-else-if="tab === 'sessions'">
      <template #title><Icon name="monitor" module />活跃会话</template>
      <template #action>
        <PillButton variant="secondary" size="small" :disabled="busy || sessions.length < 2" @click="revoke()">撤销其他会话</PillButton>
      </template>
      <p v-if="!sessions.length" class="secondary small empty-sessions">暂无会话记录。</p>
      <div v-else class="data-table-wrap sessions-wrap">
        <table class="data-table sessions-table">
          <thead>
            <tr>
              <th scope="col">会话</th>
              <th scope="col">登录时间</th>
              <th scope="col">活动与到期</th>
              <th scope="col">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in sessions" :key="item.id">
              <td data-label="会话">
                <div class="cell session-kind"><strong>{{ item.current ? '当前会话' : '其他会话' }}</strong></div>
              </td>
              <td data-label="登录时间">
                <div class="cell small">{{ date(item.created) }}</div>
              </td>
              <td data-label="活动与到期">
                <div class="cell small secondary">最近活动 {{ date(item.seen) }} · 最迟到期 {{ date(item.expires) }}</div>
              </td>
              <td data-label="操作">
                <div class="cell cell-action">
                  <PillButton v-if="!item.current" variant="outline" size="small" icon="logout" :disabled="busy" @click="revoke(item.id)">撤销会话</PillButton>
                  <span v-else class="small secondary">当前设备</span>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </Card>
    <Activity v-else />
  </div>
</template>

<style scoped>
.head-copy { display: grid; gap: var(--space-xs); min-width: 0 }
.security-page { min-width: 0 }
.tabs-shell { max-width: 100%; padding: var(--space-xs); background: var(--surface); border: var(--line) solid var(--border); border-radius: var(--radius-pill) }
.tabs-shell :deep(.segments) { background: var(--surface-subtle) }
.alert-box { padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
.notice-box { padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control); background: var(--success-soft); color: var(--success); font: var(--body-strong) }
.account-summary { flex-wrap: nowrap; padding: var(--space-md); border-radius: var(--radius-control); background: var(--surface-subtle); border: var(--line) solid var(--border) }
.avatar-mark { width: 44px; height: 44px; border-radius: var(--radius-control); background: var(--brand-soft); color: var(--brand-primary); display: grid; place-items: center; flex: none }
.email-box { gap: 2px; min-width: 0 }
.email-box .secondary { font: var(--body-small); overflow-wrap: anywhere }
.hint-text { line-height: 1.6 }
.recovery-card { gap: var(--space-lg) }
.paper-note { color: var(--paper-secondary); line-height: 1.6 }
.recovery-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 180px), 1fr)); gap: var(--space-sm) }
.recovery-code {
  display: block;
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-small);
  background: var(--ripple);
  border: var(--line) solid var(--paper-line);
  color: var(--on-paper);
  font-weight: 600;
  letter-spacing: .04em;
  overflow-wrap: anywhere;
}
.mfa-card { grid-template-rows: auto auto 1fr }
.mfa-desc { line-height: 1.6 }
.seed-box {
  display: block;
  padding: var(--space-md) var(--space-lg);
  background: var(--surface-subtle);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  color: var(--heading);
  font-size: 1rem;
  overflow-wrap: anywhere;
  word-break: break-all;
}
.uri-details summary { min-height: var(--touch); cursor: pointer; color: var(--link); font: var(--button); display: flex; align-items: center }
.uri-code { display: block; margin-top: var(--space-xs); font-size: .75rem; overflow-wrap: anywhere; color: var(--text-secondary) }
.prompt-body { min-width: 0 }
.prompt-body .pill { width: fit-content }
.cell { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); justify-items: start; gap: 4px }
.sessions-table :is(th, td) { overflow-wrap: anywhere }
.cell-action { align-items: center }
@media (max-width: 640px) {
  .tabs-shell { border-radius: var(--radius-control) }
  .sessions-table .cell { justify-self: end; text-align: right; justify-items: end }
  .sessions-table .session-kind { justify-items: end }
}
</style>
