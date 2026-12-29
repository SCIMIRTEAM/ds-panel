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
  <template v-if="session">
    <h1>个人中心</h1>
    <Segments v-model="tab" label="个人中心" :options="tabs" />
    <p v-if="failure" role="alert">{{ failure }}</p>
    <p v-if="notice" role="status">{{ notice }}</p>
    <template v-if="tab === 'profile'">
      <Card>
        <template #title><Icon name="user" module />个人资料</template>
        <p class="secondary">{{ session.account.email }}</p>
        <form class="stack" method="post" @submit.prevent="profile">
          <Field v-model="name" label="显示名称" maxlength="64" />
          <PillButton type="submit" :loading="busy">保存资料</PillButton>
        </form>
      </Card>
      <Card>
        <template #title><Icon name="sliders" module />修改密码</template>
        <form class="stack" method="post" @submit.prevent="changePassword">
          <Field v-model="current" type="password" label="当前密码" autocomplete="current-password" required />
          <p class="secondary">{{ passwordHint }} 修改后将撤销其他会话。</p>
          <div class="pair">
            <Field v-model="password" type="password" label="新密码" autocomplete="new-password" required />
            <Field v-model="confirm" type="password" label="确认新密码" autocomplete="new-password" required />
          </div>
          <PillButton type="submit" :loading="busy">更新密码</PillButton>
        </form>
      </Card>
    </template>
    <template v-else-if="tab === 'security'">
      <Card v-if="codes.length" paper>
        <template #title>保存一次性恢复码</template>
        <p>只显示一次，每组限用一次。请离线保存，离开本页后将无法再次查看。</p>
        <div class="pair mono"><span v-for="(value, index) in codes" :key="index" data-recovery>{{ value }}</span></div>
        <PillButton variant="secondary" @click="codes = []">我已保存</PillButton>
      </Card>
      <Reauth v-else />
      <Card v-if="!codes.length">
        <template #title><Icon name="check" module />多因素认证</template>
        <StatusBadge :status="session.account.mfa ? 'normal' : 'suspended'" :label="session.account.mfa ? '已启用' : '未启用'" />
        <template v-if="session.account.mfa">
          <p class="secondary">动态码每 30 秒更换一次，已使用的动态码不可重复验证。</p>
          <PillButton :disabled="!session.account.recent || busy" @click="ask('regenerate')">重新生成恢复码</PillButton>
          <PillButton variant="outline" :disabled="!session.account.recent || busy" @click="ask('disable')">停用多因素认证</PillButton>
        </template>
        <template v-else-if="pending && session.account.recent">
          <p>将以下密钥添加到你的验证器，选择基于时间的 6 位动态码。请在 5 分钟内完成验证。</p>
          <code class="mono" data-seed>{{ pending.secret }}</code>
          <details><summary>查看验证器 URI</summary><code class="mono">{{ pending.uri }}</code></details>
          <form class="stack" method="post" @submit.prevent="factor('activate')">
            <Field v-model="code" label="验证器动态码" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" required />
            <PillButton type="submit" :loading="busy">验证并绑定</PillButton>
          </form>
        </template>
        <PillButton v-else :disabled="!session.account.recent" :loading="busy" @click="begin">绑定验证器</PillButton>
      </Card>
      <Sheet v-model="prompt" title="确认更改安全凭据">
        <p>{{ session.account.email }}</p>
        <p>{{ operation === 'disable' ? '解绑后，登录将不再要求动态码。' : '请保存新生成的恢复码。' }}原恢复码和其他会话会立即失效。</p>
        <PillButton variant="danger" @click="factor(operation)">确认更改</PillButton>
      </Sheet>
    </template>
    <Card v-else-if="tab === 'sessions'">
      <template #title><Icon name="monitor" module />活跃会话</template>
      <template #action>
        <PillButton variant="secondary" :disabled="busy || sessions.length < 2" @click="revoke()">撤销其他会话</PillButton>
      </template>
      <div v-for="item in sessions" :key="item.id" class="stack detail">
        <div class="row spread">
          <h3>{{ item.current ? '当前会话' : '其他会话' }}</h3>
          <PillButton v-if="!item.current" variant="outline" :disabled="busy" @click="revoke(item.id)">撤销会话</PillButton>
        </div>
        <p>登录时间 {{ date(item.created) }}</p>
        <p class="secondary">最近活动 {{ date(item.seen) }} · 最迟到期 {{ date(item.expires) }}</p>
      </div>
    </Card>
    <Activity v-else />
  </template>
</template>
