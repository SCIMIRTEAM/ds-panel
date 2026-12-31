<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { passwordErrors } from '../ui/password'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import HintIcon from '../ui/HintIcon.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import { InstallError, post, type Review } from './api'

const props = defineProps<{ external: boolean; origin: string; csrf: string }>()
const step = defineModel<number>('step', { required: true })
const address = new URL(props.origin)
const verifiedOrigin = ref('')
const kind = ref('bundled')
const database = reactive({
  host: '', port: '5432', name: '', schema: 'ds_panel', tls: 'verify-full',
  migrationUser: '', migrationPassword: '', runtimeUser: '', runtimePassword: '',
})
const ca = ref<HTMLInputElement>()
const caName = ref('')
watch(ca, () => { caName.value = '' })
const site = reactive({
  mode: 'demo', name: '', origin: props.origin, timezone: 'Asia/Shanghai', currency: 'CNY',
  domain: address.protocol === 'https:' ? address.hostname : '', email: '', password: '', confirm: '',
})
const review = ref<Review>()
let databaseId = ''
const busy = ref(false)
const error = ref('')
const title = ref<HTMLElement>()
const errorField = ref('')
const fields: Record<string, string> = {
  bad_name: 'name', bad_email: 'email', bad_timezone: 'timezone', password_mismatch: 'confirm',

}
const sources = [{ value: 'bundled', label: '随包数据库' }, { value: 'external', label: '外部数据库' }]
const modes = [{ value: 'demo', label: '演示' }, { value: 'production', label: '正式' }]
const tls = [{ value: 'verify-full', label: '验证证书与主机' }, { value: 'disable', label: '关闭（仅回环）' }]
const summary = computed((): [string, string][] => {
  const s = review.value?.settings
  if (!s) return []
  const rows: [string, string][] = [
    ['环境', s.mode === 'demo' ? '演示' : '正式'], ['站点名称', s.name || 'DS-Panel'], ['规范站点地址', s.origin],
  ]
  if (s.domain) rows.push(['站点域名', s.domain])
  rows.push(['展示时区', s.timezone], ['结算币种', s.currency], ['数据库', kind.value === 'bundled' ? '随包数据库' : '外部数据库'])
  return rows
})
const errors: Record<string, string> = {
  bad_target: '请核对授权的主机、端口、库名或随包数据库配置。',
  bad_tls: '请检查 TLS 模式及 CA 证书，远程连接须验证证书和主机名。',
  bad_schema: '模式名限 63 位，仅含小写字母、数字和下划线，不能以数字开头。',
  missing_credentials: '两个账号需独立凭据，随包数据库请检查凭据文件。',
  db_unavailable: '数据库连接失败，请核对地址、账号、密码和证书。',
  db_version: '请使用 PostgreSQL 15 或更高版本并启用 UTF-8 编码。',
  db_quota: '请确保迁移账号和运行账号可以同时连接数据库。',
  migration_privileges: '请允许迁移账号创建数据库模式或授予其空模式的所有权。',
  runtime_privileges: '请撤销运行账号的建表、临时表、角色继承和管理权限。',
  environment: '环境检测出现阻断，请返回重新检测。',
  bad_origin: '请使用部署时设置的规范站点地址。',
  tls_disabled: '请启用自动 HTTPS 并监听 80/443 端口后重试。',
  domain_unverified: '请返回域名步骤，重新验证并签发证书。',
  dns_missing: '未查到 A/AAAA 记录，请添加解析并等待生效后重试。',
  public_ip_unknown: '无法确定本机公网 IP，请在服务配置中设置 DS_PUBLIC_IP 后重启。',
  dns_mismatch: '解析不匹配，请将所有 A/AAAA 记录指向本机公网 IP，移除错误记录并关闭 CDN 代理。',
  acme_account: 'ACME 账号注册失败，请检查联系邮箱和证书服务配置。',
  acme_network: 'ACME 请求超时或连接失败，请检查网络及防火墙、云安全组的 TCP 80/443 规则。',
  acme_challenge: '域名验证失败，请确认 80/443 未被其他服务占用，并在防火墙和云安全组放行。',
  acme_rate_limit: '证书机构已限速，请稍后重试。',
  acme_caa: 'CAA 记录禁止签发，请允许当前证书机构后重试。',
  acme_rejected: '证书机构拒绝了该域名，请换用有效公网域名。',
  acme_service: '证书机构暂时不可用，请稍后重试。',
  acme_csr: '证书机构拒绝了签名请求，请核对域名后重试。',
  acme_certificate: '证书签发或校验失败，请检查证书服务和系统时间后重试。',
  https_unavailable: 'HTTPS 连接失败，请检查证书信任及防火墙和云安全组是否放行 TCP 443。',
  bad_domain: '请输入有效的域名，支持中文域名，请勿包含协议、端口或路径。',
  bad_name: '站点名称最多 80 个可见字符。',
  bad_timezone: '请输入有效时区，如 UTC。',
  bad_currency: '请选择支持的结算币种。',
  ...passwordErrors,
  bad_email: '请输入完整的管理员邮箱。',
  session_required: '安装会话已过期，请在本机重新签发安装码并刷新。',
  conflict: '安装进行中或确认信息已失效，请核对安装状态。',
  'DS-I301': '维护模式 DS-I301，请核对根密钥、数据库和安装标记。',
  'DS-I302': '安装中断 DS-I302，请在本机执行 ds-panel recover 核对安装批次。',
  'DS-I305': '目标库已有数据（DS-I305），请核对备份、换用空库并重新签发安装码。',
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
      const { origin } = await post<{ origin: string }>('domain', props.csrf, { databaseId, domain: site.domain.trim() })
      // Probe from the browser, since a local TCP check cannot see a cloud firewall.
      try {
        await fetch(origin + '/healthz', {
          mode: 'no-cors', credentials: 'omit', cache: 'no-store', signal: AbortSignal.timeout(10000),
        })
      } catch {
        throw new InstallError('https_unavailable')
      }
      verifiedOrigin.value = origin
    } else if (step.value === 5) {
      review.value = await post<Review>('site', props.csrf, { databaseId, ...site, name: site.name.trim(), domain: site.domain.trim() })
    } else {
      const result = await post<{ redirect: string }>('submit', props.csrf, { requestId: review.value?.requestId })
      if (result.redirect !== verifiedOrigin.value + '/login') throw new InstallError('https_unavailable')
      location.replace(result.redirect)
      return
    }
    step.value++
    await focusStep()
  } catch (err) {
    errorField.value = err instanceof InstallError ? fields[err.message] || (err.message in passwordErrors ? 'password' : '') : ''
    error.value = (err instanceof InstallError && errors[err.message]) || (step.value === 4 ? '检测中断，请检查网络后重试。' : '结果未知，请核对安装状态。')
  } finally {
    database.migrationPassword = database.runtimePassword = site.password = site.confirm = ''
    busy.value = false
  }
}
</script>

<template>
  <form method="post" class="page stack steps" autocomplete="off" @submit.prevent="advance">
    <Card v-if="step === 3" :entrance="0">
      <template #title><Icon name="server" module /><span ref="title" tabindex="-1">配置数据库</span></template>
      <template #action>
        <HintIcon label="数据库来源说明" :text="kind === 'bundled'
          ? '随包数据库使用部署时配置的连接和账号。'
          : '仅连接已授权的空库，迁移与运行需独立账号。'" />
      </template>
      <Segments v-model="kind" label="数据库来源" :options="sources" />
      <p v-if="kind === 'external' && !external" role="alert">请在主机上设置 DS_EXTERNAL_DB_ADDR 和 DS_EXTERNAL_DB_NAME 后重启服务。</p>
      <template v-if="kind === 'external' && external">
        <div class="form-grid">
          <Field v-model.trim="database.host" label="主机" required />
          <Field v-model="database.port" label="端口" inputmode="numeric" pattern="[0-9]{1,5}" required />
          <Field v-model.trim="database.name" label="库名" required />
          <Field v-model.trim="database.schema" label="专用模式名" required />
        </div>
        <hr />
        <span class="field-label">TLS 模式</span>
        <Segments v-model="database.tls" label="TLS 模式" :options="tls" />
        <div v-if="database.tls === 'verify-full'" class="certificate">
          <div class="row">
            <span class="field-label">CA 证书（可选）</span>
            <span class="form-help">PEM 格式，最大 64 KiB</span>
          </div>
          <div class="row">
            <input ref="ca" hidden type="file" aria-label="CA 证书" accept=".pem,.crt" @change="caName = ca?.files?.[0]?.name ?? ''" />
            <PillButton variant="secondary" icon="plus" @click="ca?.click()">选择文件</PillButton>
            <span class="form-help" aria-live="polite">{{ caName || '未选择文件' }}</span>
          </div>
        </div>
        <hr />
        <div class="form-grid">
          <Field v-model.trim="database.migrationUser" label="迁移账号" required />
          <Field v-model="database.migrationPassword" type="password" label="迁移密码" required />
          <Field v-model.trim="database.runtimeUser" label="运行账号" required />
          <Field v-model="database.runtimePassword" type="password" label="运行密码" required />
        </div>
      </template>
    </Card>
    <Card v-else-if="step === 4" :entrance="0">
      <template #title><Icon name="globe" module /><span ref="title" tabindex="-1">绑定域名并开启 HTTPS</span></template>
      <Field v-model.trim="site.domain" label="站点域名" required :readonly="busy" maxlength="253"
        placeholder="panel.example.com" autocomplete="off" spellcheck="false" autocapitalize="off" />
      <p class="form-help">在 DNS 控制台添加 A 记录指向本机公网 IPv4，使用 IPv6 时添加 AAAA 记录。子域名填主机名（如 panel），根域名填 @。</p>
      <p class="form-help">请确保 TCP 80/443 未被其他程序占用，并在防火墙和云安全组放行。解析通过后自动申请 ACME 证书。</p>
      <p v-if="busy" role="status">正在检测解析、签发证书并验证 HTTPS…</p>
    </Card>
    <template v-else-if="step === 5">
      <Card :entrance="0">
        <template #title><Icon name="sliders" module /><span ref="title" tabindex="-1">站点设置</span></template>
        <Segments v-model="site.mode" label="环境模式" :options="modes" />
        <p class="warning">安装后无法切换环境，演示和正式站须使用独立数据库及根密钥。</p>
        <div class="name-row">
          <Field v-model="site.name" :error="errorField === 'name' ? error : undefined" label="站点名称" maxlength="80" placeholder="DS-Panel" />
          <HintIcon label="站点名称说明" text="选填，留空使用 DS-Panel。" />
        </div>
        <p class="form-help">HTTPS 已验证 · {{ verifiedOrigin }}</p>
        <div class="form-grid">
          <Field v-model.trim="site.timezone" :error="errorField === 'timezone' ? error : undefined" label="展示时区" required />
          <label>结算币种
            <select v-model="site.currency">
              <option v-for="item in ['CNY', 'USD', 'EUR', 'HKD', 'JPY', 'KRW', 'SGD', 'GBP', 'TWD']" :key="item">{{ item }}</option>
            </select>
          </label>
        </div>
      </Card>
      <Card :entrance="1">
        <template #title><Icon name="user" module />首位管理员</template>
        <Field v-model.trim="site.email" :error="errorField === 'email' ? error : undefined" label="管理员邮箱" autocomplete="username" inputmode="email" required />
        <div class="form-grid">
          <Field v-model="site.password" password-rules :error="errorField === 'password' ? error : undefined" type="password" label="管理员密码" autocomplete="new-password" required />
          <Field v-model="site.confirm" :error="errorField === 'confirm' ? error : undefined" type="password" label="确认密码" autocomplete="new-password" required />
        </div>
      </Card>
    </template>
    <template v-else>
      <Card paper :entrance="0">
        <template #title><Icon name="check" module /><span ref="title" tabindex="-1">确认安装</span></template>
        <p>安装后将创建站点和首位管理员，并关闭安装入口。</p>
      </Card>
      <Card :entrance="1">
        <dl>
          <div v-for="[label, value] in summary" :key="label" class="row">
            <dt class="secondary">{{ label }}</dt><dd>{{ value }}</dd>
          </div>
        </dl>
      </Card>
    </template>
    <p v-if="error && !errorField" role="alert">{{ error }} <a v-if="step === 6" :href="verifiedOrigin + '/login'">前往登录</a></p>
    <div class="form-actions">
      <PillButton variant="secondary" :disabled="busy" @click="back">上一步</PillButton>
      <PillButton type="submit" :icon="step === 6 ? 'check' : 'arrow'" :loading="busy"
        :disabled="(step === 3 && kind === 'external' && !external) || (step === 4 && !site.domain.trim())">
        {{ step === 3 ? '验证并继续' : step === 4 ? (error ? '重新检测并签发' : '检测并开启 HTTPS') : step === 5 ? '核对安装信息' : '确认并安装' }}
      </PillButton>
    </div>
  </form>
</template>

<style scoped>
.field-label { font: var(--label) }
.name-row { display: flex; align-items: flex-end; gap: var(--space-xs) }
.name-row > :first-child { flex: 1; min-width: 0 }
.name-row .hint-icon { margin-bottom: calc((var(--control-height) - 24px) / 2) }
.certificate { display: grid; gap: var(--field-gap) }

.warning { color: var(--warning); font: var(--body-small) }
[role=alert] { color: var(--danger) }
a { color: var(--link) }
dl, dd { margin: 0 }
dl > div { justify-content: space-between; padding-block: var(--space-md) }
dl > div + div { border-top: var(--line) solid var(--divider) }
</style>
