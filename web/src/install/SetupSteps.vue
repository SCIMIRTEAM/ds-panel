<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import { InstallError, post, type Review } from './api'

const props = defineProps<{ external: boolean; origin: string; csrf: string }>()
const step = defineModel<number>('step', { required: true })
const kind = ref('bundled')
const database = reactive({
  host: '', port: '5432', name: '', schema: 'ds_panel', tls: 'verify-full',
  migrationUser: '', migrationPassword: '', runtimeUser: '', runtimePassword: '',
})
const ca = ref<HTMLInputElement>()
const site = reactive({
  mode: 'demo', name: '', origin: props.origin, timezone: 'Asia/Shanghai', currency: 'CNY',
  email: '', password: '', confirm: '',
})
const review = ref<Review>()
let databaseId = ''
const busy = ref(false)
const error = ref('')
const title = ref<HTMLElement>()
const errorField = ref('')
const stepLabels = ['验证安装码', '环境检测', '数据库', '站点设置', '确认安装']
const fields: Record<string, string> = {
  bad_name: 'name', bad_email: 'email', bad_origin: 'origin', bad_timezone: 'timezone', bad_password: 'confirm',
}
const sources = [{ value: 'bundled', label: '随包数据库' }, { value: 'external', label: '外部数据库' }]
const modes = [{ value: 'demo', label: '演示' }, { value: 'production', label: '正式' }]
const tls = [{ value: 'verify-full', label: '验证证书与主机' }, { value: 'disable', label: '关闭（仅回环）' }]
const summary = computed(() => {
  const s = review.value?.settings
  if (!s) return []
  return [
    ['环境', s.mode === 'demo' ? '演示' : '正式'], ['站点名称', s.name], ['规范站点地址', s.origin],
    ['展示时区', s.timezone], ['结算币种', s.currency], ['数据库', kind.value === 'bundled' ? '随包数据库' : '外部数据库'],
  ]
})
const errors: Record<string, string> = {
  bad_target: '请核对本机授权的主机、端口和库名，或检查随包数据库配置。',
  bad_tls: '请检查 TLS 模式和 PEM 格式的 CA 证书。远端必须验证证书和主机名。',
  bad_schema: '请使用专用 schema。以小写字母或下划线开头，仅含小写字母、数字和下划线，最多 63 位。',
  missing_credentials: '请为两个账号分别设置独立的用户名和密码，随包模式请检查私有凭据文件。',
  db_unavailable: '无法连接数据库。请核对连接地址、账号、密码和证书。',
  db_version: '请使用 PostgreSQL 15 或更高版本并启用 UTF-8 编码。',
  db_quota: '请确保迁移账号和运行账号可以同时连接数据库。',
  migration_privileges: '请允许迁移账号创建专用 schema，或将空 schema 的所有权授予迁移账号。',
  runtime_privileges: '请撤销运行账号的建表、临时表、角色继承和管理权限。',
  environment: '环境检测出现阻断，请返回重新检测。',
  bad_origin: '请使用部署时设置的规范站点地址。',
  bad_name: '站点名称需为 1 至 80 个可见字符。',
  bad_timezone: '请输入有效的时区，例如 Asia/Shanghai 或 UTC。',
  bad_currency: '请选择支持的结算币种。',
  bad_password: '两次密码须一致，请检查长度、字符种类和重复字符，避免包含邮箱。',
  bad_email: '请输入完整的管理员邮箱。',
  session_required: '安装会话已过期。请在本机重新签发安装码并刷新页面。',
  conflict: '安装正在进行或确认信息已失效。请访问站点首页确认进度。',
  'DS-I301': '维护模式 DS-I301。请核对根密钥、数据库与安装标记。',
  'DS-I302': '安装中断 DS-I302。请由本机操作者运行 ds-panel recover 核对安装批次。',
  'DS-I305': '维护模式 DS-I305。目标已有数据。请在本机核对备份，换用专用空库并重新签发安装码。',
}
async function focusStep() {
  await nextTick()
  window.scrollTo(0, 0)
  title.value?.focus({ preventScroll: true })
}
onMounted(focusStep)

function back() {
  if (busy.value) return
  error.value = ''
  review.value = undefined
  step.value--
  if (step.value > 2) focusStep()
}
async function advance() {
  if (busy.value) return
  busy.value = true
  errorField.value = error.value = ''
  try {
    if (step.value === 3) {
      const file = ca.value?.files?.[0]
      if (file && file.size > 65536) throw new InstallError('bad_tls')
      const data = kind.value === 'bundled' ? { kind: 'bundled' } : {
        kind: 'external', ...database, port: Number(database.port), ca: file ? await file.text() : '',
      }
      const result = await post<{ databaseId: string }>('database', props.csrf, data)
      databaseId = result.databaseId
    } else if (step.value === 4) {
      review.value = await post<Review>('site', props.csrf, { databaseId, ...site })
    } else {
      await post('submit', props.csrf, { requestId: review.value?.requestId })
      location.replace('/login')
      return
    }
    step.value++
    await focusStep()
  } catch (err) {
    errorField.value = err instanceof InstallError ? fields[err.message] || '' : ''
    error.value = (err instanceof InstallError && errors[err.message]) || '未能确认结果。请从站点首页检查安装状态。'
  } finally {
    database.migrationPassword = database.runtimePassword = site.password = site.confirm = ''
    busy.value = false
  }
}
</script>

<template>
  <form method="post" class="stack steps" autocomplete="off" @submit.prevent="advance">
    <ol class="stepper" aria-label="安装进度">
      <li v-for="(label, i) in stepLabels" :key="label" :aria-current="step === i + 1 ? 'step' : undefined"
        :class="{ done: step > i + 1, current: step === i + 1 }">
        <span class="bar" aria-hidden="true"></span>
        <span class="node" aria-hidden="true">
          <Icon v-if="step > i + 1" name="check" :size="14" />
          <template v-else>{{ i + 1 }}</template>
        </span>
        <span class="label">{{ label }}</span>
      </li>
    </ol>
    <p class="mobile-step" aria-hidden="true">第 {{ step }} 步 · {{ stepLabels[step - 1] }}</p>

    <Card v-if="step === 3" :entrance="0">
      <template #title><Icon name="server" module /><span ref="title" tabindex="-1">配置数据库</span></template>
      <Segments v-model="kind" label="数据库来源" :options="sources" />
      <p v-if="kind === 'bundled'" class="secondary">使用部署时指定的 PostgreSQL。服务端直接读取两个专用账号的私有凭据。</p>
      <p v-else-if="!external" class="secondary">请由本机操作者先设置 DS_EXTERNAL_DB_ADDR 和 DS_EXTERNAL_DB_NAME，再重启服务。</p>
      <template v-else>
        <p class="secondary">仅连接部署时授权的目标。请准备独立的空库和两个专用账号。</p>
        <div class="pair">
          <Field v-model.trim="database.host" label="主机" required />
          <Field v-model="database.port" label="端口" inputmode="numeric" pattern="[0-9]{1,5}" required />
          <Field v-model.trim="database.name" label="库名" required />
          <Field v-model.trim="database.schema" label="专用 schema" required />
        </div>
        <hr />
        <h3>TLS 模式</h3>
        <Segments v-model="database.tls" label="TLS 模式" :options="tls" />
        <label v-if="database.tls === 'verify-full'" class="stack">
          CA 文件（可选，PEM，最多 64 KiB）
          <input ref="ca" type="file" accept=".pem,.crt" />
        </label>
        <hr />
        <div class="pair">
          <Field v-model.trim="database.migrationUser" label="迁移账号" required />
          <Field v-model="database.migrationPassword" type="password" label="迁移密码" required />
          <Field v-model.trim="database.runtimeUser" label="运行账号" required />
          <Field v-model="database.runtimePassword" type="password" label="运行密码" required />
        </div>
      </template>
    </Card>
    <template v-else-if="step === 4">
      <Card :entrance="0">
        <template #title><Icon name="sliders" module /><span ref="title" tabindex="-1">站点设置</span></template>
        <Segments v-model="site.mode" label="环境模式" :options="modes" />
        <p class="secondary">演示和正式站点各用独立数据库与根密钥。安装后无法切换环境。</p>
        <Field v-model="site.name" :error="errorField === 'name' ? error : undefined" label="站点名称" maxlength="80" required />
        <Field v-model="site.origin" :error="errorField === 'origin' ? error : undefined" label="规范站点地址" required />
        <div class="pair">
          <Field v-model.trim="site.timezone" :error="errorField === 'timezone' ? error : undefined" label="展示时区" required />
          <label class="currency">结算币种
            <select v-model="site.currency">
              <option v-for="item in ['CNY', 'USD', 'EUR', 'HKD', 'JPY', 'KRW', 'SGD', 'GBP', 'TWD']" :key="item">{{ item }}</option>
            </select>
          </label>
        </div>
      </Card>
      <Card :entrance="1">
        <template #title><Icon name="user" module />首位管理员</template>
        <Field v-model.trim="site.email" :error="errorField === 'email' ? error : undefined" label="管理员邮箱" autocomplete="username" inputmode="email" required />
        <p class="secondary">密码至少 12 位，含大写、小写、数字和符号中的三类，至少 6 个不同字符。</p>
        <div class="pair">
          <Field v-model="site.password" type="password" label="管理员密码" autocomplete="new-password" required />
          <Field v-model="site.confirm" :error="errorField === 'confirm' ? error : undefined" type="password" label="确认密码" autocomplete="new-password" required />
        </div>
      </Card>
    </template>
    <template v-else>
      <Card paper :entrance="0">
        <template #title><Icon name="check" /><span ref="title" tabindex="-1">确认安装</span></template>
        <p>确认后将创建站点和首位管理员，并关闭安装入口。请核对以下信息。</p>
      </Card>
      <Card :entrance="1">
        <dl>
          <div v-for="[label, value] in summary" :key="label" class="row">
            <dt class="secondary">{{ label }}</dt><dd>{{ value }}</dd>
          </div>
        </dl>
      </Card>
    </template>
    <p v-if="error && !errorField" role="alert">{{ error }} <a v-if="step === 5" href="/">查看首页</a></p>
    <div class="actions row">
      <PillButton variant="secondary" :disabled="busy" @click="back">上一步</PillButton>
      <PillButton type="submit" :icon="step === 5 ? 'check' : 'arrow'" size="large" :loading="busy"
        :disabled="step === 3 && kind === 'external' && !external">
        {{ step === 3 ? '验证并继续' : step === 4 ? '核对安装信息' : '确认并安装' }}
      </PillButton>
    </div>
  </form>
</template>

<style scoped>
.steps { gap: var(--space-lg) }
.stepper {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: var(--space-sm);
  list-style: none;
  margin: 0;
  padding: 0;
}
.stepper li {
  position: relative;
  display: grid;
  justify-items: center;
  gap: 8px;
  min-width: 0;
  text-align: center;
  font: var(--label);
  color: var(--text-secondary);
}
.stepper .node {
  display: grid;
  place-items: center;
  min-width: 30px;
  min-height: 30px;
  padding: 0 8px;
  border-radius: var(--radius-pill);
  border: var(--line) solid var(--border);
  background: var(--surface);
  color: var(--text-secondary);
  font: var(--label);
}
.stepper .label { overflow-wrap: anywhere }
.stepper .bar { display: none }
.stepper li.done { color: var(--text-primary) }
.stepper li.done .node { background: var(--brand-soft); border-color: transparent; color: var(--brand-primary) }
.stepper li.current { color: var(--link); font-weight: 600 }
.stepper li.current .node { background: var(--brand-primary); border-color: var(--brand-primary); color: var(--on-primary); font-weight: 600 }
.stepper li:not(:last-child)::after {
  content: "";
  position: absolute;
  top: 14px;
  left: calc(50% + 22px);
  width: calc(100% - 44px);
  height: 2px;
  border-radius: var(--radius-pill);
  background: var(--border);
}
.stepper li.done:not(:last-child)::after { background: var(--brand-primary) }
.mobile-step { display: none; margin: 0; font: var(--label); color: var(--text-secondary) }
.pair { display: grid; gap: var(--space-md); grid-template-columns: minmax(0, 1fr) }
@media (min-width: 580px) { .pair { grid-template-columns: repeat(2, minmax(0, 1fr)) } }
.currency { display: grid; gap: var(--space-xs); font: var(--label) }
select, input[type=file] {
  width: 100%; min-width: 0; max-width: 100%; min-height: 46px; font: var(--body); color: inherit; background: var(--well);
  border-radius: var(--radius-control); border: var(--line) solid var(--field-edge); padding: 10px;
}
.actions { justify-content: space-between }
[role=alert] { color: var(--danger) }
a { color: var(--link) }
dl, dd { margin: 0 }
dl > div { justify-content: space-between; padding-block: var(--space-md) }
dl > div + div { border-top: var(--line) solid var(--divider) }
@media (max-width: 639px) {
  .stepper {
    gap: 6px;
    padding: var(--space-sm) var(--space-md);
    background: var(--surface);
    border: var(--line) solid var(--border);
    border-radius: var(--radius-control);
  }
  .stepper li { display: block }
  .stepper .node, .stepper .label { display: none }
  .stepper .bar {
    display: block;
    width: 100%;
    min-width: 0;
    min-height: 6px;
    height: 6px;
    border-radius: var(--radius-pill);
    background: var(--border);
  }
  .stepper li.done .bar, .stepper li.current .bar { background: var(--brand-primary) }
  .stepper li::after { display: none }
  .mobile-step { display: block }
}
</style>
