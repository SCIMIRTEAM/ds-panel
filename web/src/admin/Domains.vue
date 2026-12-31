<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge, { type Status } from '../ui/StatusBadge.vue'
import { api, message, session } from '../portal/api'
import { localDate } from '../portal/commerce'
import { siteInfo } from '../site/settings'

type DomainItem = {
  id: string
  host: string
  displayHost: string
  isPrimary: boolean
  dnsStatus: 'unchecked' | 'ok' | 'mismatch' | 'error'
  dnsCheckedAt?: string
  dnsIps: string[]
  dnsError: string
  certSource: 'acme' | 'custom'
  certStatus: 'none' | 'pending' | 'valid' | 'failed'
  certNotAfter?: string
  certIssuer: string
  certError: string
  certCheckedAt?: string
  createdAt: string
  updatedAt: string
}
type DomainSettings = {
  acmeEmail: string
  acmeStaging: boolean
  forceHttps: boolean
  redirectToPrimary: boolean
  hstsEnabled: boolean
  hstsMaxAge: number
}
type DomainRuntime = {
  tlsMode: 'off' | 'auto'
  httpListen: string
  httpsListen: string
  publicIps: string[]
}
type DomainsPayload = { domains: DomainItem[]; settings: DomainSettings; runtime: DomainRuntime }

const dnsBadges: Record<DomainItem['dnsStatus'], { status: Status; label: string }> = {
  ok: { status: 'normal', label: '已生效' },
  mismatch: { status: 'unpaid', label: '解析不匹配' },
  error: { status: 'terminated', label: '检查失败' },
  unchecked: { status: 'suspended', label: '未检查' },
}

function certBadge(d: DomainItem): { status: Status; label: string; icon?: 'shield' } {
  if (d.certStatus === 'valid') {
    return { status: 'normal', label: d.certNotAfter ? `有效至 ${dateOnly(d.certNotAfter)}` : '有效', icon: 'shield' }
  }
  if (d.certStatus === 'pending') return { status: 'checking', label: '申请中' }
  if (d.certStatus === 'failed') return { status: 'terminated', label: '失败' }
  return { status: 'suspended', label: '未申请' }
}

function dateOnly(value: string) {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value.slice(0, 10)
  return d.toLocaleDateString('sv-SE', { timeZone: siteInfo.value.timezone || session.value?.timezone })
}

const domains = ref<DomainItem[]>()
const runtime = ref<DomainRuntime>()
const settingsLoaded = ref(false)
const settingsForm = reactive<DomainSettings>({
  acmeEmail: '', acmeStaging: false, forceHttps: false,
  redirectToPrimary: false, hstsEnabled: false, hstsMaxAge: 31536000,
})
const hstsMaxAge = ref('31536000')

const loaded = ref(false)
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')
const confirmDeleteId = ref('')

const addOpen = ref(false)
const addError = ref('')
const newHost = ref('')
const newPrimary = ref(false)

const uploadOpen = ref(false)
const uploadError = ref('')
const uploadTarget = ref<DomainItem>()
const certPem = ref('')
const keyPem = ref('')

function applySettings(s: DomainSettings) {
  Object.assign(settingsForm, s)
  hstsMaxAge.value = String(s.hstsMaxAge)
  settingsLoaded.value = true
}

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    const res = await api<DomainsPayload>('admin/domains')
    domains.value = res.domains
    runtime.value = res.runtime
    applySettings(res.settings)
    loaded.value = true
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
}

async function refreshList() {
  const res = await api<DomainsPayload>('admin/domains')
  domains.value = res.domains
  runtime.value = res.runtime
}

async function run(work: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    await work()
    confirmDeleteId.value = ''
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
}

function openAdd() {
  newHost.value = ''
  newPrimary.value = false
  addError.value = ''
  addOpen.value = true
}

async function submitAdd() {
  if (busy.value) return
  addError.value = ''
  const host = newHost.value.trim()
  if (!host) {
    addError.value = '请输入要绑定的域名。'
    return
  }
  busy.value = true
  try {
    await api<{ domain: DomainItem }>('admin/domains', { host, setPrimary: newPrimary.value })
    addOpen.value = false
    notice.value = `域名 ${host} 已绑定。`
  } catch (err) {
    addError.value = message(err)
  } finally {
    busy.value = false
  }
  if (!addOpen.value) await refreshList().catch(() => {})
}

function checkDns(d: DomainItem) {
  return run(async () => {
    const res = await api<{ domain: DomainItem }>(`admin/domains/${encodeURIComponent(d.id)}/check-dns`, {})
    notice.value = res.domain.dnsStatus === 'ok'
      ? `域名 ${d.displayHost} 的解析已生效。`
      : `已完成域名 ${d.displayHost} 的 DNS 检查，请核对结果。`
    await refreshList()
  })
}

function makePrimary(d: DomainItem) {
  return run(async () => {
    await api(`admin/domains/${encodeURIComponent(d.id)}/primary`, {})
    notice.value = `已将 ${d.displayHost} 设为主域名。`
    await refreshList()
  })
}

function issueCert(d: DomainItem) {
  return run(async () => {
    const res = await api<{ domain: DomainItem }>(`admin/domains/${encodeURIComponent(d.id)}/issue-cert`, {})
    notice.value = res.domain.certStatus === 'valid'
      ? `域名 ${d.displayHost} 的证书已签发。`
      : `已提交域名 ${d.displayHost} 的证书申请。`
    await refreshList()
  })
}

function removeDomain(d: DomainItem) {
  return run(async () => {
    await api(`admin/domains/${encodeURIComponent(d.id)}`, undefined, undefined, 'DELETE')
    notice.value = `已删除域名 ${d.displayHost}。`
    await refreshList()
  })
}

function openUpload(d: DomainItem) {
  uploadTarget.value = d
  certPem.value = ''
  keyPem.value = ''
  uploadError.value = ''
  uploadOpen.value = true
}

async function submitUpload() {
  const target = uploadTarget.value
  if (!target || busy.value) return
  uploadError.value = ''
  if (!certPem.value.trim() || !keyPem.value.trim()) {
    uploadError.value = '请填写完整的证书链和私钥 PEM。'
    return
  }
  busy.value = true
  try {
    await api<{ domain: DomainItem }>(`admin/domains/${encodeURIComponent(target.id)}/upload-cert`, {
      certPem: certPem.value.trim(),
      keyPem: keyPem.value.trim(),
    })
    uploadOpen.value = false
    certPem.value = keyPem.value = ''
    notice.value = `域名 ${target.displayHost} 的自有证书已上传并生效。`
  } catch (err) {
    uploadError.value = message(err)
  } finally {
    busy.value = false
  }
  if (!uploadOpen.value) await refreshList().catch(() => {})
}

async function saveSettings() {
  if (busy.value || !settingsLoaded.value) return
  error.value = notice.value = ''
  const maxAge = Number(hstsMaxAge.value)
  if (!/^\d+$/.test(hstsMaxAge.value.trim()) || !Number.isSafeInteger(maxAge)) {
    error.value = message(new Error('bad_hsts_max_age'))
    return
  }
  busy.value = true
  try {
    const payload: DomainSettings = {
      acmeEmail: settingsForm.acmeEmail.trim(),
      acmeStaging: settingsForm.acmeStaging,
      forceHttps: settingsForm.forceHttps,
      redirectToPrimary: settingsForm.redirectToPrimary,
      hstsEnabled: settingsForm.hstsEnabled,
      hstsMaxAge: maxAge,
    }
    const res = await api<{ settings: DomainSettings }>('admin/domains/settings', payload, undefined, 'PUT')
    applySettings(res.settings)
    notice.value = 'HTTPS 与 ACME 设置已保存。'
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page stack domains-page">
    <PageHeader title="域名与证书" subtitle="绑定站点域名，检查 DNS 解析并管理自动或自有 HTTPS 证书。">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
        <PillButton icon="plus" :disabled="!loaded || busy" @click="openAdd">添加域名</PillButton>
      </template>
    </PageHeader>

    <p v-if="notice" role="status" class="notice">{{ notice }}</p>
    <p v-if="error" role="alert" class="error-box">{{ error }}</p>

    <Card v-if="!loaded">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>

    <template v-else>
      <Card class="runtime-card">
        <template #title>
          <Icon name="monitor" module />运行状态
          <HintIcon label="运行模式说明" text="自动 HTTPS 模式下由服务直接监听 80/443 端口并自动签发证书；反代或仅 HTTP 模式下由外层反向代理终止 TLS。" />
        </template>
        <div class="runtime-grid">
          <div class="runtime-item stack">
            <span class="form-help">监听模式</span>
            <strong>{{ runtime?.tlsMode === 'auto' ? '自动 HTTPS (:80/:443)' : '反代 / 仅 HTTP' }}</strong>
          </div>
          <div class="runtime-item stack">
            <span class="form-help">监听地址</span>
            <span class="mono">HTTP {{ runtime?.httpListen || '—' }} · HTTPS {{ runtime?.httpsListen || '—' }}</span>
          </div>
          <div class="runtime-item stack">
            <div class="row label-line">
              <span class="form-help">服务器公网 IP</span>
              <HintIcon label="公网 IP 说明" text="将域名 A 或 AAAA 记录指向上述公网地址后点击重新检查。若服务部署在 CDN 或云负载均衡之后，公网入口地址可能与这里探测的结果不同。" />
            </div>
            <span class="mono">{{ runtime?.publicIps?.length ? runtime.publicIps.join('、') : '未检测到' }}</span>
          </div>
        </div>
      </Card>

      <section class="stack domains-section" aria-label="已绑定域名">
        <div class="row section-heading">
          <h2>已绑定域名（{{ domains?.length ?? 0 }}）</h2>
          <HintIcon label="域名绑定说明" text="域名需先完成 A / AAAA 记录解析并通过 DNS 检查，才能申请自动 ACME 证书。非主域名可配置 301 跳转到主域名。" />
        </div>
        <p v-if="failure" role="alert" class="error-box">{{ failure }} <a href="#" @click.prevent="load">重试</a></p>
        <Card v-if="!domains?.length">
          <LoadState state="empty" title="尚未绑定域名" description="添加第一个站点域名，开启 HTTPS 访问。"
            action="添加域名" @action="openAdd" />
        </Card>
        <div v-else class="domain-list">
          <Card v-for="(d, i) in domains" :key="d.id" class="domain-card" :entrance="i">
            <template #title>
              <Icon name="globe" module />
              <span class="domain-title">{{ d.displayHost }}</span>
            </template>
            <template #action>
              <StatusBadge v-if="d.isPrimary" status="checking" icon="pin" label="主域名" />
            </template>

            <p v-if="d.displayHost !== d.host" class="form-help mono">解析域名：{{ d.host }}</p>

            <div class="domain-panels">
              <div class="panel stack">
                <div class="row spread">
                  <h3>DNS 解析</h3>
                  <StatusBadge :status="dnsBadges[d.dnsStatus].status" :label="dnsBadges[d.dnsStatus].label" />
                </div>
                <p class="small"><span class="secondary">解析 IP：</span><span class="mono">{{ d.dnsIps.length ? d.dnsIps.join('、') : '未返回 IP' }}</span></p>
                <p v-if="d.dnsCheckedAt" class="form-help">检查时间：{{ localDate(d.dnsCheckedAt) }}</p>
                <p v-if="d.dnsError" class="error-text small">{{ d.dnsError }}</p>
                <div class="form-actions panel-actions">
                  <PillButton size="small" variant="secondary" icon="refresh" :disabled="busy" @click="checkDns(d)">重新检查</PillButton>
                </div>
              </div>

              <div class="panel stack">
                <div class="row spread">
                  <div class="row cert-heading">
                    <h3>HTTPS 证书</h3>
                    <HintIcon label="证书申请说明" text="自动证书使用 ACME HTTP-01 挑战签发，要求域名解析已生效且公网可访问本机 80 端口。也可上传自有证书，上传后优先使用自有证书。" />
                  </div>
                  <StatusBadge v-bind="certBadge(d)" />
                </div>
                <p class="small"><span class="secondary">证书来源：</span>{{ d.certSource === 'custom' ? '自有证书' : '自动 ACME' }}</p>
                <p v-if="d.certIssuer" class="small secondary">签发机构：{{ d.certIssuer }}</p>
                <p v-if="d.certError" class="error-text small">{{ d.certStatus === 'failed' ? '失败原因：' : '' }}{{ d.certError }}</p>
                <p v-if="d.dnsStatus !== 'ok'" class="form-help">解析生效后即可申请自动证书。</p>
                <div class="form-actions panel-actions">
                  <PillButton size="small" :disabled="busy || d.dnsStatus !== 'ok'" @click="issueCert(d)">申请证书</PillButton>
                  <PillButton size="small" variant="secondary" icon="upload" :disabled="busy" @click="openUpload(d)">上传证书</PillButton>
                </div>
              </div>
            </div>

            <template #footer>
              <div class="row">
                <PillButton v-if="!d.isPrimary" size="small" variant="secondary" :disabled="busy" @click="makePrimary(d)">设为主域名</PillButton>
              </div>
              <div class="row">
                <template v-if="confirmDeleteId === d.id">
                  <span class="form-help">确认解绑？</span>
                  <PillButton size="small" variant="danger" :disabled="busy" @click="removeDomain(d)">确认删除</PillButton>
                  <PillButton size="small" variant="secondary" :disabled="busy" @click="confirmDeleteId = ''">取消</PillButton>
                </template>
                <PillButton v-else size="small" variant="ghost" icon="trash" :disabled="busy" @click="confirmDeleteId = d.id">删除</PillButton>
              </div>
            </template>
          </Card>
        </div>
      </section>

      <Card v-if="settingsLoaded" class="settings-card">
        <template #title>
          <Icon name="sliders" module />HTTPS 与 ACME 设置
          <HintIcon label="HTTPS 设置说明" text="证书与跳转设置保存后立即生效。请确保至少一个域名证书有效后再开启强制 HTTPS 跳转或 HSTS。" />
        </template>
        <form class="stack settings-form" @submit.prevent="saveSettings">
          <div class="row email-row">
            <Field v-model="settingsForm.acmeEmail" class="email-field" label="ACME 联系邮箱" placeholder="admin@example.com"
              inputmode="email" autocomplete="off" spellcheck="false" />
            <HintIcon label="ACME 邮箱说明" text="用于注册 Let's Encrypt 账户并接收证书到期与安全通知，不会对外公开。" />
          </div>

          <div class="settings-options stack">
            <div class="setting-row">
              <label class="check-label"><input v-model="settingsForm.acmeStaging" type="checkbox" /><span>Let's Encrypt 测试环境</span></label>
              <HintIcon label="Staging 环境说明" text="使用 Let's Encrypt Staging 测试环境申请证书，不受正式速率限制，但签发的证书不被浏览器信任。调试完成后请关闭并重新申请证书。" />
            </div>
            <div class="setting-row">
              <label class="check-label"><input v-model="settingsForm.forceHttps" type="checkbox" /><span>HTTP 自动跳转 HTTPS</span></label>
              <HintIcon label="强制 HTTPS 说明" text="开启后所有 HTTP 访问将跳转到 HTTPS 地址。请确认证书已签发有效且 HTTPS 可正常访问后再开启。" />
            </div>
            <div class="setting-row">
              <label class="check-label"><input v-model="settingsForm.redirectToPrimary" type="checkbox" /><span>非主域名 301 跳转主域名</span></label>
              <HintIcon label="主域名跳转说明" text="开启后，访问其他已绑定域名会永久重定向（301）到主域名，避免搜索引擎重复收录。" />
            </div>
            <div class="setting-row hsts-row">
              <div class="row hsts-toggle">
                <label class="check-label"><input v-model="settingsForm.hstsEnabled" type="checkbox" /><span>启用 HSTS</span></label>
                <HintIcon label="HSTS 说明" text="开启后浏览器会在 max-age 指定的秒数内强制仅通过 HTTPS 访问本站。请确认所有域名均已配置有效证书后再开启，生产环境建议 max-age 不小于 31536000（一年）。" />
              </div>
              <div class="max-age-field">
                <Field v-model="hstsMaxAge" label="HSTS max-age（秒）" inputmode="numeric" pattern="[0-9]+"
                  :disabled="!settingsForm.hstsEnabled" />
              </div>
            </div>
          </div>

          <div class="form-actions">
            <PillButton type="submit" icon="check" :loading="busy" :disabled="!settingsLoaded">保存设置</PillButton>
          </div>
        </form>
      </Card>
    </template>

    <Sheet v-model="addOpen" title="添加域名">
      <form class="trade stack sheet-form" @submit.prevent="submitAdd">
        <div class="row">
          <span class="field-caption">绑定新站点域名</span>
          <HintIcon label="域名格式说明" text="支持英文域名和中文域名（自动转换为 Punycode）。请只填写主机名，不要包含 https://、端口或路径。" />
        </div>
        <Field v-model="newHost" label="域名" placeholder="panel.example.com" icon="globe" required
          autocomplete="off" spellcheck="false" autocapitalize="off" />
        <label class="check-label">
          <input v-model="newPrimary" type="checkbox" />
          <span>设为主域名</span>
        </label>
        <p v-if="addError" role="alert" class="error-box">{{ addError }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="addOpen = false">取消</PillButton>
          <PillButton type="submit" icon="plus" :loading="busy" :disabled="!newHost.trim()">确认添加</PillButton>
        </div>
      </form>
    </Sheet>

    <Sheet v-model="uploadOpen" :title="uploadTarget ? `上传证书 · ${uploadTarget.displayHost}` : '上传证书'">
      <form class="trade stack sheet-form" @submit.prevent="submitUpload">
        <div class="row">
          <span class="form-help">私钥加密存储，保存后不再显示</span>
          <HintIcon label="私钥安全说明" text="私钥上传后由服务端加密保存，绝不会在页面或接口中再次展示。请粘贴完整 PEM 内容；证书链建议包含中间证书。" />
        </div>
        <Field v-model="certPem" type="multiline" label="证书链 PEM" rows="6" required
          placeholder="-----BEGIN CERTIFICATE-----&#10;...&#10;-----END CERTIFICATE-----"
          autocomplete="off" spellcheck="false" />
        <Field v-model="keyPem" type="multiline" label="私钥 PEM" rows="6" required
          placeholder="-----BEGIN PRIVATE KEY-----&#10;...&#10;-----END PRIVATE KEY-----"
          autocomplete="off" spellcheck="false" />
        <p v-if="uploadError" role="alert" class="error-box">{{ uploadError }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="uploadOpen = false">取消</PillButton>
          <PillButton type="submit" icon="upload" :loading="busy" :disabled="!certPem.trim() || !keyPem.trim()">上传并应用</PillButton>
        </div>
      </form>
    </Sheet>
  </div>
</template>

<style scoped>
.notice { color: var(--success); font: var(--body-strong) }
.error-box {
  margin: 0;
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  color: var(--danger);
  font: var(--body-small);
}
.error-box a { color: var(--link); margin-left: var(--space-sm) }
.error-text { margin: 0; color: var(--danger) }
.small { font: var(--body-small) }
p.small { margin: 0 }

.runtime-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 13rem), 1fr));
  gap: var(--space-lg);
}
.runtime-item strong { font: var(--body-strong) }
.label-line { gap: 0 }

.domains-section { gap: var(--space-md) }
.section-heading h2 { font: var(--section-title) }
.domain-list { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--grid-gap) }
.domain-title { font: var(--section-title); overflow-wrap: anywhere }
.domain-panels {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 17rem), 1fr));
  gap: var(--space-md);
}
.panel {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-module);
  background: var(--well);
  border: 1px solid var(--border);
  min-width: 0;
}
.panel h3 { font: var(--body-strong) }
.panel .spread { justify-content: space-between }
.cert-heading { gap: 0 }
.panel-actions { justify-content: flex-start; margin-top: auto }

.settings-form { gap: var(--space-lg) }
.email-row { align-items: flex-end; flex-wrap: nowrap; gap: var(--space-xs) }
.email-field { flex: 1; min-width: 0 }
.email-row .hint-icon { margin-bottom: calc((var(--control-height) - 24px) / 2) }
.settings-options { gap: var(--space-xs) }
.setting-row {
  display: flex;
  align-items: center;
  gap: var(--space-xs);
  flex-wrap: wrap;
  min-height: var(--control-height);
}
.check-label {
  display: inline-flex;
  align-items: center;
  gap: var(--space-sm);
  min-height: var(--touch);
  font: var(--label);
  cursor: pointer;
}
.check-label input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
.hsts-row { justify-content: space-between; gap: var(--space-md) }
.hsts-toggle { gap: 0 }
.max-age-field { width: min(100%, 220px); flex: 1 1 200px }
.max-age-field :deep(label) { font: var(--body-small) }

.field-caption { font: var(--label) }
.sheet-form .check-label { align-self: flex-start }
</style>

<style src="../ui/admin-layout.css"></style>
