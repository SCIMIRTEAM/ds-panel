<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Reauth from '../portal/Reauth.vue'
import { api, message, session } from '../portal/api'
import { adminPathErrors, DEFAULT_ADMIN_PATH, getAdminPath, validateAdminPath } from '../shared/adminPath'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'

type AdminPathPayload = {
  adminPath: string
  defaultPath: string
}

const loaded = ref(false)
const busy = ref(false)
const failure = ref('')
const error = ref('')
const copied = ref('')
const currentPath = ref(getAdminPath())
const nextPath = ref('')
const updatedPath = ref('')
const confirming = ref(false)

const origin = computed(() => location.origin)
const currentUrl = computed(() => origin.value + currentPath.value)
const trimmedNext = computed(() => nextPath.value.trim())
const validationCode = computed(() => trimmedNext.value ? validateAdminPath(trimmedNext.value) : '')
const validationError = computed(() => validationCode.value ? adminPathErrors[validationCode.value] : '')
const previewUrl = computed(() => origin.value + (trimmedNext.value.startsWith('/') ? trimmedNext.value : '/' + trimmedNext.value))
const updatedUrl = computed(() => updatedPath.value ? origin.value + updatedPath.value : '')
const isCustomized = computed(() => currentPath.value !== DEFAULT_ADMIN_PATH)
const unchanged = computed(() => trimmedNext.value === currentPath.value)
const canSubmit = computed(() =>
  loaded.value && !busy.value && Boolean(session.value?.account.recent) &&
  Boolean(trimmedNext.value) && !validationCode.value && !unchanged.value,
)

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    const res = await api<AdminPathPayload>('admin/admin-path')
    currentPath.value = res.adminPath || getAdminPath()
    if (!nextPath.value) nextPath.value = currentPath.value
    loaded.value = true
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
}

async function copyText(text: string, tag: string) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = tag
    window.setTimeout(() => { if (copied.value === tag) copied.value = '' }, 2000)
  } catch {
    copied.value = ''
  }
}

function askSave() {
  error.value = ''
  if (!trimmedNext.value) return
  const code = validateAdminPath(trimmedNext.value)
  if (code) {
    error.value = adminPathErrors[code]
    return
  }
  if (unchanged.value) return
  confirming.value = true
}

async function confirmSave() {
  if (busy.value) return
  confirming.value = false
  busy.value = true
  error.value = ''
  try {
    const res = await api<{ adminPath: string }>('admin/admin-path', { adminPath: trimmedNext.value }, undefined, 'PUT')
    currentPath.value = res.adminPath
    updatedPath.value = res.adminPath
    nextPath.value = res.adminPath
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page stack admin-path-page">
    <PageHeader title="后台路径" subtitle="自定义管理后台访问前缀，前后台完全分离。">
      <template #actions>
        <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      </template>
    </PageHeader>

    <Card v-if="!loaded">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>

    <template v-else>
      <aside class="bento-grid">
        <Reauth class="span-6" />
        <Card class="span-6 current-card">
          <template #title>
            <Icon name="globe" module />当前后台入口
            <HintIcon label="后台入口说明" text="管理后台仅通过下方前缀访问，其他未配置路径均返回 404。" />
          </template>
          <template #action>
            <StatusBadge :status="isCustomized ? 'checking' : 'normal'" :label="isCustomized ? '已自定义' : '默认路径'" />
          </template>
          <div class="kv-list">
            <div class="kv-row">
              <span class="secondary">路径前缀</span>
              <code class="mono">{{ currentPath }}</code>
            </div>
            <div class="kv-row">
              <span class="secondary">访问地址</span>
              <code class="mono">{{ currentUrl }}</code>
            </div>
          </div>
          <template #footer>
            <div class="row">
              <PillButton variant="secondary" size="small" icon="copy" @click="copyText(currentUrl, 'current')">
                {{ copied === 'current' ? '已复制' : '复制地址' }}
              </PillButton>
            </div>
          </template>
        </Card>
      </aside>

      <Card v-if="updatedPath" class="updated-card" role="status">
        <template #title><Icon name="check" module />后台路径已更新</template>
        <p>修改已立即生效，旧路径现已返回 404。请妥善保存新的管理后台地址。</p>
        <div class="address-box">
          <span class="secondary small">新管理后台地址</span>
          <code class="mono">{{ updatedUrl }}</code>
        </div>
        <div class="form-actions">
          <PillButton variant="secondary" icon="copy" @click="copyText(updatedUrl, 'updated')">
            {{ copied === 'updated' ? '已复制' : '复制新地址' }}
          </PillButton>
          <a class="pill-link primary-link" :href="updatedPath + '/admin-path'">
            <Icon name="arrow" :size="16" />前往新后台地址
          </a>
        </div>
      </Card>

      <Card>
        <template #title>
          <Icon name="lock" module />修改后台路径
          <HintIcon label="路径规则说明" text="须以 / 开头，不含 / 为 2 至 32 位，仅允许字母、数字、- 和 _，禁止使用系统保留路径。遗忘路径可在主机执行命令行查看或重置。" />
        </template>
        <form class="stack" autocomplete="off" @submit.prevent="askSave">
          <Field v-model.trim="nextPath" label="新后台路径" icon="key" placeholder="/xyz-manage" maxlength="33"
            :error="validationError" autocomplete="off" spellcheck="false" autocapitalize="off" required />
          <div class="preview-line row">
            <span class="secondary small">新入口预览</span>
            <code class="mono">{{ trimmedNext ? previewUrl : '—' }}</code>
          </div>
          <p v-if="error" role="alert" class="error-box">{{ error }}</p>
          <div class="form-actions">
            <HintIcon v-if="!session?.account.recent" label="复核提示" text="请先在上方完成身份复核，再保存新的后台路径。" />
            <PillButton type="submit" icon="check" :disabled="!canSubmit" :loading="busy">保存修改</PillButton>
          </div>
        </form>
      </Card>
    </template>

    <Sheet v-model="confirming" title="确认修改后台路径">
      <div class="stack">
        <p>修改保存后，旧地址会立即失效并返回 404，请确认已记录新地址。</p>
        <div class="kv-list">
          <div class="kv-row">
            <span class="secondary">当前地址</span>
            <code class="mono">{{ currentUrl }}</code>
          </div>
          <div class="kv-row">
            <span class="secondary">修改为</span>
            <code class="mono">{{ previewUrl }}</code>
          </div>
        </div>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="confirming = false">取消</PillButton>
          <PillButton icon="check" :loading="busy" @click="confirmSave">确认修改</PillButton>
        </div>
      </div>
    </Sheet>
  </div>
</template>

<style scoped>
.current-card { grid-template-rows: auto 1fr auto }
.kv-list { display: grid; gap: var(--space-sm) }
.kv-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: baseline;
  gap: var(--space-xs) var(--space-md);
  padding-block: var(--space-sm);
}
.kv-row + .kv-row { border-top: var(--line) solid var(--divider) }
.preview-line {
  justify-content: space-between;
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--well);
  border: var(--line) solid var(--border);
}
.updated-card {
  border-color: var(--brand-primary);
  background: color-mix(in srgb, var(--brand-soft) 42%, var(--surface));
}
.address-box {
  display: grid;
  gap: var(--space-xs);
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--surface);
  border: var(--line) solid var(--border);
}
.primary-link {
  display: inline-flex;
  align-items: center;
  gap: var(--space-sm);
  min-height: var(--control-height);
  padding: 0 var(--space-lg);
  border-radius: var(--radius-pill);
  background: var(--brand-primary);
  color: var(--on-primary);
  text-decoration: none;
  font: var(--button);
}
.primary-link:hover { background: var(--brand-hover); text-decoration: none }
.error-box {
  margin: 0;
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  color: var(--danger);
  font: var(--body-small);
}
</style>

<style src="../ui/admin-layout.css"></style>
