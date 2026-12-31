<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import defaultLogo from '../assets/logo.svg?no-inline'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import { ApiError, api, message, session } from '../portal/api'
import {
  ADMIN_API_BASE, applySiteSettings, defaultCurrencySymbol, normalizeSiteSettings,
  siteAssetUrl, type AssetKind, type SiteSettings,
} from '../site/settings'

const writableKeys = [
  'name', 'subtitle', 'description', 'footer', 'icp', 'contactEmail', 'contactQQ',
  'contactTelegram', 'contactPhone', 'seoTitle', 'seoDescription', 'seoKeywords',
  'language', 'timezone', 'currency', 'currencySymbol',
] as const

type FormState = SiteSettings
type MailPreview = { subject: string; text: string; html: string }

const maxAssetBytes = 2 * 1024 * 1024
const allowedExtensions = /\.(png|jpe?g|svg|webp)$/i
const allowedTypes = new Set(['image/png', 'image/jpeg', 'image/svg+xml', 'image/webp'])

const canManage = computed(() => Boolean(session.value?.account.permissions.includes('site.manage')))
const loaded = ref(false)
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')
const confirmReset = ref<AssetKind | ''>('')

const form = reactive<FormState>({
  name: '', subtitle: '', description: '', logoLight: '', logoDark: '', favicon: '',
  footer: '', icp: '', contactEmail: '', contactQQ: '', contactTelegram: '', contactPhone: '',
  seoTitle: '', seoDescription: '', seoKeywords: '', language: 'zh-CN', timezone: 'Asia/Shanghai',
  currency: 'CNY', currencySymbol: '', revision: 1,
})

const inputs: Partial<Record<AssetKind, HTMLInputElement>> = {}
function setAssetInput(kind: AssetKind, el: unknown) {
  if (el instanceof HTMLInputElement) inputs[kind] = el
  else delete inputs[kind]
}

const assetMeta: { kind: AssetKind; title: string; field: 'logoLight' | 'logoDark' | 'favicon'; hint: string }[] = [
  { kind: 'logo-light', title: '浅色标志', field: 'logoLight', hint: '用于浅色界面，未设置时使用默认图形。' },
  { kind: 'logo-dark', title: '深色标志', field: 'logoDark', hint: '用于深色界面，留空时沿用浅色标志。' },
  { kind: 'favicon', title: '网站图标', field: 'favicon', hint: '浏览器标签页图标，建议使用方形图。' },
]

function previewSrc(kind: AssetKind) {
  if (kind === 'logo-light') return siteAssetUrl(kind, form.logoLight, form.revision)
  if (kind === 'logo-dark') {
    return siteAssetUrl('logo-dark', form.logoDark, form.revision) ||
      siteAssetUrl('logo-light', form.logoLight, form.revision)
  }
  return siteAssetUrl(kind, form.favicon, form.revision)
}

function previewUrl(kind: AssetKind) {
  return previewSrc(kind) || (kind === 'favicon' ? '/mark.svg' : defaultLogo)
}

function isCustomPreview(kind: AssetKind) {
  return Boolean(previewSrc(kind))
}

const currencyNames: Record<string, string> = {
  CNY: '人民币', USD: '美元', EUR: '欧元', HKD: '港元', JPY: '日元',
  KRW: '韩元', SGD: '新加坡元', GBP: '英镑', TWD: '新台币',
}
const currencyDisplay = computed(() => currencyNames[form.currency] || form.currency)
const currencyPreview = computed(() =>
  (form.currencySymbol.trim() || defaultCurrencySymbol(form.currency)) + ' 100.00')

const timezones: { value: string; label: string }[] = [
  { value: 'Asia/Shanghai', label: '北京时间' },
  { value: 'Asia/Hong_Kong', label: '香港' },
  { value: 'Asia/Taipei', label: '台北' },
  { value: 'Asia/Singapore', label: '新加坡' },
  { value: 'Asia/Tokyo', label: '东京' },
  { value: 'Asia/Seoul', label: '首尔' },
  { value: 'UTC', label: '协调世界时' },
  { value: 'Europe/London', label: '伦敦' },
  { value: 'Europe/Berlin', label: '柏林' },
  { value: 'Europe/Paris', label: '巴黎' },
  { value: 'America/New_York', label: '纽约' },
  { value: 'America/Los_Angeles', label: '洛杉矶' },
]
const timezoneOptions = computed(() =>
  timezones.some(item => item.value === form.timezone)
    ? timezones
    : [{ value: form.timezone, label: form.timezone }, ...timezones].filter(item => item.value))

function fillForm(s: SiteSettings) {
  for (const key of writableKeys) form[key] = s[key] ?? (key === 'currency' ? 'CNY' : '')
  form.logoLight = s.logoLight || ''
  form.logoDark = s.logoDark || ''
  form.favicon = s.favicon || ''
  form.revision = typeof s.revision === 'number' ? s.revision : 1
}

function siteError(err: unknown) {
  if (err instanceof ApiError) {
    if (err.message === 'conflict' || err.message === 'settings_conflict' ||
      err.message === 'site_settings_conflict' || err.message === 'revision_conflict') {
      return '设置已被他人修改，请刷新后重试。'
    }
    if (['invalid_asset', 'invalid_image', 'unsupported_asset', 'invalid_format', 'unsafe_svg'].includes(err.message)) {
      return '图片格式不支持或内容不安全，仅支持 PNG、JPG、WebP、SVG。'
    }
    if (['asset_too_large', 'image_too_large', 'attachment_too_large'].includes(err.message)) {
      return '图片大小不能超过 2 MiB。'
    }
    if (err.message === 'bad_timezone') return '展示时区无效，请重新选择。'
    if (err.message === 'bad_name') return '站点名称最多 80 个字符。'
    if (err.message === 'bad_contact_email') return '请填写有效的客服邮箱。'
    if (err.message === 'bad_currency_symbol') return '币种符号最多 16 个字符。'
    if (err.message === 'bad_language') return '默认语言仅支持简体中文或繁体中文。'
    if (err.message.startsWith('bad_')) return '请检查文本内容的长度和格式。'
  }
  return message(err)
}

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = error.value = ''
  try {
    if (!canManage.value) throw new ApiError('forbidden')
    const data = await api<SiteSettings>(ADMIN_API_BASE)
    const next = normalizeSiteSettings(data)
    if (!next) throw new ApiError('invalid_input')
    applySiteSettings(next)
    fillForm(next)
    loaded.value = true
  } catch (err) {
    failure.value = siteError(err)
  } finally {
    busy.value = false
  }
}

async function save() {
  if (busy.value || !loaded.value || !canManage.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const payload: Record<string, string | number> = { revision: form.revision }
    for (const key of writableKeys) payload[key] = form[key]
    const data = await api<SiteSettings>(ADMIN_API_BASE, payload, undefined, 'PUT')
    const next = normalizeSiteSettings(data)
    if (!next) throw new ApiError('invalid_input')
    applySiteSettings(next)
    fillForm(next)
    notice.value = '站点设置已保存。'
  } catch (err) {
    error.value = siteError(err)
  } finally {
    busy.value = false
  }
}

function chooseAsset(kind: AssetKind) {
  if (busy.value || !canManage.value) return
  error.value = notice.value = ''
  inputs[kind]?.click()
}

async function uploadAsset(kind: AssetKind, event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || busy.value || !canManage.value) return
  error.value = notice.value = ''
  const extOk = allowedExtensions.test(file.name)
  const typeOk = !file.type || allowedTypes.has(file.type.toLowerCase())
  if (!extOk || !typeOk) {
    error.value = '仅支持 PNG、JPG、WebP 或 SVG 图片。'
    return
  }
  if (file.size <= 0 || file.size > maxAssetBytes) {
    error.value = '图片大小不能超过 2 MiB。'
    return
  }
  busy.value = true
  try {
    const body = new FormData()
    body.append('file', file)
    const response = await fetch('/api/v1/' + ADMIN_API_BASE + '/assets/' + kind, {
      method: 'POST', credentials: 'same-origin', mode: 'same-origin', cache: 'no-store',
      redirect: 'error', headers: { 'X-CSRF-Token': session.value?.csrf ?? '' }, body,
    })
    const value = await response.json().catch(() => ({}))
    if (!response.ok) {
      if (value.error === 'session_required') location.replace('/login')
      throw new ApiError(value.error || 'request_failed', value)
    }
    if (value.csrf && session.value) session.value.csrf = value.csrf
    const next = normalizeSiteSettings(value)
    if (!next) throw new ApiError('invalid_input')
    applySiteSettings(next)
    form.logoLight = next.logoLight
    form.logoDark = next.logoDark
    form.favicon = next.favicon
    form.revision = next.revision
    notice.value = assetMeta.find(item => item.kind === kind)!.title + '已更新。'
  } catch (err) {
    error.value = siteError(err)
  } finally {
    busy.value = false
  }
}

async function resetAsset(kind: AssetKind) {
  if (busy.value || !canManage.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const data = await api<SiteSettings>(ADMIN_API_BASE + '/assets/' + kind, undefined, undefined, 'DELETE')
    const next = normalizeSiteSettings(data)
    if (!next) throw new ApiError('invalid_input')
    applySiteSettings(next)
    form.logoLight = next.logoLight
    form.logoDark = next.logoDark
    form.favicon = next.favicon
    form.revision = next.revision
    confirmReset.value = ''
    notice.value = assetMeta.find(item => item.kind === kind)!.title + '已恢复默认。'
  } catch (err) {
    error.value = siteError(err)
  } finally {
    busy.value = false
  }
}

const previewOpen = ref(false)
const previewBusy = ref(false)
const previewError = ref('')
const mail = ref<MailPreview>()
const mailTemplate = ref('welcome')

async function loadMailPreview() {
  if (previewBusy.value) return
  previewBusy.value = true
  previewError.value = ''
  try {
    mail.value = await api<MailPreview>(ADMIN_API_BASE + '/mail-preview?template=' + encodeURIComponent(mailTemplate.value))
  } catch (err) {
    mail.value = undefined
    previewError.value = siteError(err)
  } finally {
    previewBusy.value = false
  }
}

function openMailPreview() {
  previewOpen.value = true
  void loadMailPreview()
}

onMounted(load)
</script>

<template>
  <div class="page stack site-settings-page">
    <PageHeader title="站点设置">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
        <PillButton variant="secondary" icon="mail" :disabled="!loaded" @click="openMailPreview">邮件预览</PillButton>
      </template>
    </PageHeader>

    <p v-if="notice" role="status" class="notice">{{ notice }}</p>
    <p v-if="error" role="alert" class="error-box">{{ error }}</p>

    <Card v-if="!loaded">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>

    <form v-else class="page stack settings-form" @submit.prevent="save">
      <Card :entrance="0">
        <template #title>
          <Icon name="layers" module />基本信息
          <HintIcon label="基本信息说明" text="站点名称留空时默认显示为 DS-Panel。" />
        </template>
        <div class="form-grid">
          <Field v-model="form.name" label="站点名称" placeholder="留空使用默认名称" maxlength="80" />
          <Field v-model="form.subtitle" label="副标题" placeholder="云服务控制台" maxlength="160" />
          <Field v-model="form.description" class="full" type="multiline" label="站点简介"
            placeholder="简短介绍站点服务" maxlength="500" rows="2" />
          <Field v-model="form.footer" label="页脚文字" placeholder="版权或站点说明" maxlength="500" />
          <Field v-model="form.icp" label="备案号" placeholder="示例：备案号" maxlength="120" />
        </div>
      </Card>

      <Card :entrance="1">
        <template #title>
          <Icon name="monitor" module />品牌图片
          <HintIcon label="品牌图片说明" text="支持常见网页图片格式（PNG、JPG、WebP、SVG），单张最大 2 MiB。" />
        </template>
        <div class="asset-grid">
          <section v-for="item in assetMeta" :key="item.kind" class="asset-panel stack">
            <div class="row spread label-line">
              <strong>{{ item.title }}</strong>
              <HintIcon :label="item.title + '说明'" :text="item.hint" />
            </div>
            <div class="asset-preview" :class="{ dark: item.kind === 'logo-dark' }">
              <img :src="previewUrl(item.kind)" :alt="item.title + '预览'" />
            </div>
            <p class="form-help asset-state">
              <template v-if="item.kind === 'logo-dark'">
                {{ form.logoDark ? '当前：自定义深色标志' : form.logoLight ? '当前：沿用浅色标志' : '当前：默认图形' }}
              </template>
              <template v-else>{{ isCustomPreview(item.kind) ? '当前：自定义图片' : '当前：默认图形' }}</template>
            </p>
            <input :ref="el => setAssetInput(item.kind, el)" hidden type="file"
              :aria-label="item.title + '文件'" accept=".png,.jpg,.jpeg,.svg,.webp,image/png,image/jpeg,image/svg+xml,image/webp"
              :disabled="!canManage" @change="uploadAsset(item.kind, $event)" />
            <div class="form-actions asset-actions">
              <PillButton size="small" variant="secondary" icon="upload" :disabled="busy || !canManage"
                @click="chooseAsset(item.kind)">{{ isCustomPreview(item.kind) ? '替换' : '上传' }}</PillButton>
              <template v-if="item.kind === 'logo-light' ? form.logoLight : item.kind === 'logo-dark' ? form.logoDark : form.favicon">
                <PillButton v-if="confirmReset !== item.kind" size="small" variant="ghost" :disabled="busy"
                  @click="confirmReset = item.kind">恢复默认</PillButton>
                <template v-else>
                  <PillButton size="small" variant="secondary" :disabled="busy" @click="resetAsset(item.kind)">确认恢复</PillButton>
                  <PillButton size="small" variant="ghost" :disabled="busy" @click="confirmReset = ''">取消</PillButton>
                </template>
              </template>
            </div>
          </section>
        </div>
      </Card>

      <Card :entrance="2">
        <template #title>
          <Icon name="user" module />联系方式（选填）
          <HintIcon label="联系方式说明" text="填写后展示在首页与登录页页脚。" />
        </template>
        <div class="form-grid">
          <Field v-model.trim="form.contactEmail" label="客服邮箱" inputmode="email" maxlength="120" />
          <Field v-model.trim="form.contactQQ" label="QQ群" inputmode="numeric" maxlength="64" placeholder="群号" />
          <Field v-model.trim="form.contactTelegram" label="Telegram" maxlength="120" />
          <Field v-model.trim="form.contactPhone" label="联系电话" maxlength="64" placeholder="电话或其他联系方式" />
        </div>
      </Card>

      <Card :entrance="3">
        <template #title>
          <Icon name="search" module />搜索信息
          <HintIcon label="搜索信息说明" text="用于网页标题与搜索摘要，不影响站点功能。" />
        </template>
        <div class="form-grid">
          <Field v-model="form.seoTitle" class="full" label="搜索标题" maxlength="120" placeholder="留空使用站点名称" />
          <Field v-model="form.seoDescription" class="full" type="multiline" label="搜索描述" maxlength="300" rows="2" />
          <Field v-model="form.seoKeywords" class="full" label="搜索关键词" maxlength="300" placeholder="多个关键词用逗号分隔" />
        </div>
      </Card>

      <Card>
        <template #title>
          <Icon name="globe" module />语言、时区与币种
        </template>
        <div class="form-grid">
          <label class="select-field">默认语言
            <select v-model="form.language" aria-label="默认语言">
              <option value="zh-CN">简体中文</option>
              <option value="zh-TW">繁体中文</option>
            </select>
          </label>
          <label class="select-field">展示时区
            <select v-model="form.timezone" aria-label="展示时区">
              <option v-for="tz in timezoneOptions" :key="tz.value" :value="tz.value">{{ tz.label }}</option>
            </select>
          </label>
          <Field :model-value="currencyDisplay" label="结算币种" disabled />
          <div class="symbol-row">
            <Field v-model="form.currencySymbol" label="币种符号" :placeholder="defaultCurrencySymbol(form.currency)" maxlength="16" />
            <HintIcon label="币种符号说明" text="只改显示符号，结算币种不变；留空用默认符号。" />
          </div>
        </div>
        <p class="form-help">金额示例：{{ currencyPreview }}</p>
      </Card>

      <div class="form-actions page-actions">
        <PillButton type="submit" icon="check" :loading="busy" :disabled="!canManage">保存设置</PillButton>
      </div>
    </form>

    <Sheet v-model="previewOpen" title="邮件预览" wide>
      <div class="stack mail-preview">
        <div class="row spread mail-tools">
          <label class="select-field mail-select">邮件模板
            <select v-model="mailTemplate" aria-label="邮件模板" @change="loadMailPreview">
              <option value="welcome">欢迎邮件</option>
              <option value="password_reset">找回密码</option>
              <option value="order_notice">订单通知</option>
            </select>
          </label>
          <PillButton size="small" variant="secondary" icon="refresh" :loading="previewBusy" @click="loadMailPreview">刷新预览</PillButton>
        </div>
        <p v-if="previewError" role="alert" class="error-box">{{ previewError }}</p>
        <template v-if="mail">
          <p class="mail-subject"><strong>主题：</strong>{{ mail.subject }}</p>
          <iframe class="mail-html" title="邮件页面预览" sandbox="" :srcdoc="mail.html" />
          <details class="mail-text">
            <summary>纯文本版本</summary>
            <pre>{{ mail.text }}</pre>
          </details>
        </template>
      </div>
    </Sheet>
  </div>
</template>

<style scoped>
.notice { margin: 0; color: var(--success); font: var(--body-strong) }
.error-box {
  margin: 0;
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  color: var(--danger);
  font: var(--body-small);
}
.site-settings-page, .settings-form { max-width: 100% }
.asset-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 14rem), 1fr));
  gap: var(--space-md);
}
.asset-panel {
  padding: var(--space-md);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-module);
  background: var(--surface-subtle);
  min-width: 0;
}
.label-line { justify-content: space-between; flex-wrap: nowrap }
.asset-preview {
  display: grid;
  place-items: center;
  min-height: 96px;
  padding: var(--space-md);
  border: var(--line) dashed var(--border);
  border-radius: var(--radius-control);
  background: var(--surface);
  overflow: hidden;
}
.asset-preview img { max-width: 100%; max-height: 64px; width: auto; height: auto; object-fit: contain }
.asset-state { margin: 0 }
.asset-actions { justify-content: flex-start }
.select-field { display: grid; gap: var(--field-gap); font: var(--label); min-width: 0 }
.select-field select {
  width: 100%;
  max-width: 100%;
  min-height: var(--control-height);
  padding: var(--space-sm) var(--field-padding);
  border: var(--line) solid var(--field-border);
  border-radius: var(--radius-control);
  background: var(--well);
  color: inherit;
  font: var(--body);
}
.symbol-row { display: flex; align-items: flex-end; gap: var(--space-xs) }
.symbol-row > :first-child { flex: 1; min-width: 0 }
.symbol-row .hint-icon { margin-bottom: calc((var(--control-height) - 24px) / 2) }
.page-actions { justify-content: flex-start }
.mail-tools { justify-content: space-between }
.mail-select { width: min(100%, 220px) }
.mail-subject { margin: 0; font: var(--body) }
.mail-html {
  width: 100%;
  min-height: 360px;
  border: var(--line) solid var(--border);
  border-radius: var(--radius-control);
  background: #fff;
}
.mail-text pre {
  margin: var(--space-sm) 0 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: var(--body-small);
}
</style>

<style src="../ui/admin-layout.css"></style>
