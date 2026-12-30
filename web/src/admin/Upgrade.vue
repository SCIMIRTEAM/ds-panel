<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge, { type Status } from '../ui/StatusBadge.vue'
import ReleaseNotes from './ReleaseNotes.vue'
import type { NoteBlock } from './releaseNotes'
import { api, message } from '../portal/api'
import { localDate } from '../portal/commerce'

type BuildInfo = {
  version: string
  commit: string
  buildTime: string
  goVersion: string
  os: string
  arch: string
}

type UpgradeRuntime = {
  deployMode: 'docker' | 'systemd' | 'standalone'
  canSelfUpgrade: boolean
  blockReason?: string
  manualGuidance?: string
  hasPublicKey: boolean
  hasBackupKey: boolean
  hasMigrationCreds: boolean
  binaryDirWritable: boolean
  canRollback: boolean
  rollbackVersion?: string
}

type UpgradeSettings = {
  enabled: boolean
  sourceUrl: string
  channel: 'stable' | 'prerelease'
  extraPublicKeys: string[]
}

type ReleaseItem = {
  tag: string
  version: string
  name: string
  body: string
  blocks?: NoteBlock[]
  prerelease: boolean
  publishedAt: string
  htmlUrl?: string
  hasAsset: boolean
  assetName?: string
  assetSize?: number
  hasChecksums: boolean
  hasSignature: boolean
  isCurrent: boolean
  isDowngrade: boolean
}

type CheckResult = {
  checkedAt?: string
  cached: boolean
  disabled: boolean
  latest?: ReleaseItem
  hasUpdate: boolean
  releases: ReleaseItem[]
  error?: string
}

type StepStatus = {
  key: string
  label: string
  state: 'pending' | 'running' | 'done' | 'skipped' | 'failed' | 'rolled_back'
  message?: string
  startedAt?: string
  finishedAt?: string
}

type LogEntry = {
  at: string
  level: 'info' | 'warn' | 'error'
  step?: string
  message: string
}

type JobStatus = {
  id: string
  action: 'upgrade' | 'rollback'
  state: 'idle' | 'running' | 'succeeded' | 'rolled_back' | 'migration_required' | 'failed'
  fromVersion: string
  toVersion: string
  allowDowngrade?: boolean
  currentStep?: string
  steps: StepStatus[]
  logs: LogEntry[]
  backupArchive?: string
  error?: string
  guidance?: string
  startedAt: string
  updatedAt: string
  finishedAt?: string
}

type HistoryEntry = {
  id: string
  action: 'upgrade' | 'rollback'
  fromVersion: string
  toVersion: string
  state: string
  backupArchive?: string
  error?: string
  guidance?: string
  actor?: string
  startedAt: string
  finishedAt: string
  durationMs: number
}

type OverviewPayload = {
  current: BuildInfo
  runtime: UpgradeRuntime
  settings: UpgradeSettings
  check: CheckResult
  status?: JobStatus | null
  history: HistoryEntry[]
}

type StatusPayload = {
  current: BuildInfo
  runtime: UpgradeRuntime
  status?: JobStatus | null
  history: HistoryEntry[]
}

const deployLabels: Record<UpgradeRuntime['deployMode'], string> = {
  systemd: 'systemd 服务',
  standalone: '独立进程',
  docker: 'Docker 容器',
}

const channelOptions = [
  { value: 'stable', label: '稳定版' },
  { value: 'prerelease', label: '预发布版' },
] as const

const current = ref<BuildInfo>()
const runtime = ref<UpgradeRuntime>()
const check = ref<CheckResult>()
const status = ref<JobStatus | null>(null)
const history = ref<HistoryEntry[]>([])

const settingsLoaded = ref(false)
const settingsForm = reactive({
  enabled: true,
  sourceUrl: 'https://api.github.com/repos/SCIMIRTEAM/ds-panel/releases',
  channel: 'stable' as 'stable' | 'prerelease',
  extraKeysText: '',
})

const loaded = ref(false)
const busy = ref(false)
const checking = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')
const reconnecting = ref(false)

const confirmOpen = ref(false)
const confirmTarget = ref<ReleaseItem>()
const confirmDowngrade = ref(false)
const confirmError = ref('')

const rollbackOpen = ref(false)
const rollbackError = ref('')

let pollTimer: number | undefined
let pollFailures = 0

const isRunning = computed(() => status.value?.state === 'running')

const latestUpgradeTarget = computed(() => {
  const latest = check.value?.latest
  if (!latest || !check.value?.hasUpdate || !latest.hasAsset) return undefined
  return latest
})

function jobBadge(state?: string): { status: Status; label: string } {
  switch (state) {
    case 'running': return { status: 'checking', label: '执行中' }
    case 'succeeded': return { status: 'normal', label: '已完成' }
    case 'rolled_back': return { status: 'unpaid', label: '已自动回滚' }
    case 'migration_required': return { status: 'unpaid', label: '待执行迁移' }
    case 'failed': return { status: 'terminated', label: '失败' }
    default: return { status: 'suspended', label: '空闲' }
  }
}

function stepBadge(state: StepStatus['state']): { status: Status; label: string } {
  switch (state) {
    case 'done': return { status: 'normal', label: '完成' }
    case 'running': return { status: 'checking', label: '进行中' }
    case 'skipped': return { status: 'suspended', label: '跳过' }
    case 'rolled_back': return { status: 'unpaid', label: '已回滚' }
    case 'failed': return { status: 'terminated', label: '失败' }
    default: return { status: 'suspended', label: '待执行' }
  }
}

function formatBytes(size?: number) {
  if (!size || size <= 0) return '—'
  if (size >= 1024 * 1024) return (size / (1024 * 1024)).toFixed(1) + ' MB'
  if (size >= 1024) return (size / 1024).toFixed(1) + ' KB'
  return size + ' B'
}

function formatLogTime(value: string) {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return d.toLocaleTimeString('zh-CN', { hour12: false })
}

function applySettings(s: UpgradeSettings) {
  settingsForm.enabled = s.enabled
  settingsForm.sourceUrl = s.sourceUrl
  settingsForm.channel = s.channel
  settingsForm.extraKeysText = (s.extraPublicKeys ?? []).join('\n')
  settingsLoaded.value = true
}

function stopPolling() {
  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer)
    pollTimer = undefined
  }
}

function schedulePoll() {
  stopPolling()
  pollTimer = window.setTimeout(pollStatus, 1500)
}

async function pollStatus() {
  try {
    const res = await api<StatusPayload>('admin/upgrade/status')
    pollFailures = 0
    reconnecting.value = false
    current.value = res.current
    runtime.value = res.runtime
    status.value = res.status ?? null
    history.value = res.history ?? []
    if (status.value?.state === 'running') {
      schedulePoll()
    } else {
      stopPolling()
      if (status.value?.state === 'succeeded') {
        notice.value = status.value.action === 'rollback'
          ? `已回滚至 ${status.value.toVersion}，服务运行正常。`
          : `已成功升级至 ${status.value.toVersion}，服务运行正常。`
        await refreshOverview().catch(() => {})
      } else if (status.value) {
        await refreshOverview().catch(() => {})
      }
    }
  } catch {
    pollFailures += 1
    if (status.value?.state === 'running' && pollFailures <= 40) {
      reconnecting.value = true
      schedulePoll()
    } else {
      reconnecting.value = false
      stopPolling()
    }
  }
}

async function refreshOverview() {
  const res = await api<OverviewPayload>('admin/upgrade')
  current.value = res.current
  runtime.value = res.runtime
  check.value = res.check
  status.value = res.status ?? null
  history.value = res.history ?? []
  applySettings(res.settings)
}

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    await refreshOverview()
    loaded.value = true
    if (status.value?.state === 'running') schedulePoll()
  } catch (err) {
    failure.value = message(err)
  } finally {
    busy.value = false
  }
}

async function checkUpdates() {
  if (checking.value || busy.value) return
  checking.value = true
  error.value = notice.value = ''
  try {
    const res = await api<{ check: CheckResult }>('admin/upgrade/check', {})
    check.value = res.check
    notice.value = res.check.hasUpdate && res.check.latest
      ? `发现新版本 ${res.check.latest.tag}。`
      : '当前已是最新版本。'
  } catch (err) {
    error.value = message(err)
  } finally {
    checking.value = false
  }
}

function openUpgradeConfirm(release: ReleaseItem) {
  confirmTarget.value = release
  confirmDowngrade.value = false
  confirmError.value = ''
  confirmOpen.value = true
}

async function submitUpgrade() {
  const target = confirmTarget.value
  if (!target || busy.value) return
  if (target.isDowngrade && !confirmDowngrade.value) {
    confirmError.value = '降级操作须显式勾选确认。'
    return
  }
  busy.value = true
  confirmError.value = error.value = notice.value = ''
  try {
    const res = await api<{ status: JobStatus }>('admin/upgrade/apply', {
      version: target.tag,
      allowDowngrade: target.isDowngrade && confirmDowngrade.value,
    })
    status.value = res.status
    confirmOpen.value = false
    notice.value = `已启动升级任务（${target.tag}），正在实时获取进度。`
    schedulePoll()
  } catch (err) {
    confirmError.value = message(err)
  } finally {
    busy.value = false
  }
}

async function submitRollback() {
  if (busy.value) return
  busy.value = true
  rollbackError.value = error.value = notice.value = ''
  try {
    const res = await api<{ status: JobStatus }>('admin/upgrade/rollback', {})
    status.value = res.status
    rollbackOpen.value = false
    notice.value = '已启动回滚任务，正在实时获取进度。'
    schedulePoll()
  } catch (err) {
    rollbackError.value = message(err)
  } finally {
    busy.value = false
  }
}

async function saveSettings() {
  if (busy.value || !settingsLoaded.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const extraPublicKeys = settingsForm.extraKeysText
      .split(/[\n,;]+/)
      .map(s => s.trim())
      .filter(Boolean)
    const res = await api<{ settings: UpgradeSettings; runtime: UpgradeRuntime }>('admin/upgrade/settings', {
      enabled: settingsForm.enabled,
      sourceUrl: settingsForm.sourceUrl.trim(),
      channel: settingsForm.channel,
      extraPublicKeys,
    }, undefined, 'PUT')
    applySettings(res.settings)
    runtime.value = res.runtime
    notice.value = '更新设置已保存。'
    if (res.settings.enabled) {
      await refreshOverview().catch(() => {})
    }
  } catch (err) {
    error.value = message(err)
  } finally {
    busy.value = false
  }
}

onMounted(load)
onBeforeUnmount(stopPolling)
</script>

<template>
  <div class="page stack upgrade-page">
    <PageHeader title="系统升级">
      <template #actions>
        <PillButton variant="secondary" icon="refresh" :loading="checking"
          :disabled="!loaded || busy || isRunning || !settingsForm.enabled" @click="checkUpdates">
          检查更新
        </PillButton>
        <PillButton v-if="latestUpgradeTarget" icon="download"
          :disabled="busy || isRunning || !runtime?.canSelfUpgrade"
          @click="openUpgradeConfirm(latestUpgradeTarget)">
          一键升级
        </PillButton>
      </template>
    </PageHeader>

    <p v-if="notice" role="status" class="notice">{{ notice }}</p>
    <p v-if="error" role="alert" class="error-box">{{ error }}</p>

    <Card v-if="!loaded">
      <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
    </Card>

    <template v-else>
      <div v-if="runtime && !runtime.canSelfUpgrade" role="alert" class="warn-box stack">
        <div class="row warn-head">
          <Icon name="alert" :size="18" />
          <strong>当前环境不支持在线替换升级</strong>
        </div>
        <p class="small">{{ runtime.manualGuidance }}</p>
      </div>

      <div v-if="status && (status.state === 'failed' || status.state === 'rolled_back' || status.state === 'migration_required') && (status.error || status.guidance)"
        role="alert" class="warn-box stack">
        <div class="row warn-head">
          <Icon name="alert" :size="18" />
          <strong>{{ status.state === 'migration_required' ? '需要执行数据库迁移' : status.state === 'rolled_back' ? '已触发自动回滚' : '上次升级未完成' }}</strong>
        </div>
        <p v-if="status.error" class="small">{{ status.error }}</p>
        <p v-if="status.guidance" class="small mono">{{ status.guidance }}</p>
      </div>

      <Card class="version-card">
        <template #title>
          <Icon name="monitor" module />当前版本与环境
          <HintIcon label="升级环境说明" text="升级前自动执行加密备份并校验 Ed25519 签名与 SHA256。运行服务通常不含独立迁移凭据；如新版本包含新迁移，重启后会自动进入维护模式等待执行 ds-panel migrate。" />
        </template>
        <template #action>
          <StatusBadge v-if="check?.hasUpdate && check?.latest" status="checking" icon="download"
            :label="`可升级至 ${check.latest.tag}`" />
          <StatusBadge v-else-if="check?.disabled" status="suspended" label="已关闭检查" />
          <StatusBadge v-else status="normal" label="已是最新" />
        </template>

        <div class="runtime-grid">
          <div class="runtime-item stack">
            <span class="form-help">当前版本</span>
            <strong class="mono">{{ current?.version }}</strong>
            <span class="form-help mono">{{ current?.os }}/{{ current?.arch }}</span>
          </div>
          <div class="runtime-item stack">
            <span class="form-help">提交与构建时间</span>
            <span class="mono small">{{ current?.commit }}</span>
            <span class="form-help mono">{{ current?.buildTime }}</span>
          </div>
          <div class="runtime-item stack">
            <span class="form-help">最新版本</span>
            <strong class="mono">{{ check?.latest?.tag || (check?.disabled ? '已关闭检查' : '暂无记录') }}</strong>
            <span v-if="check?.checkedAt" class="form-help">检查于 {{ localDate(check.checkedAt) }}</span>
            <span v-else-if="check?.error" class="error-text small">检查失败</span>
          </div>
          <div class="runtime-item stack">
            <span class="form-help">部署方式</span>
            <strong>{{ runtime ? deployLabels[runtime.deployMode] : '—' }}</strong>
            <div class="row badge-line">
              <StatusBadge :status="runtime?.hasPublicKey ? 'normal' : 'terminated'"
                :label="runtime?.hasPublicKey ? '签名公钥就绪' : '缺少公钥'" />
              <StatusBadge :status="runtime?.hasBackupKey ? 'normal' : 'terminated'"
                :label="runtime?.hasBackupKey ? '备份密钥就绪' : '缺少备份密钥'" />
            </div>
          </div>
        </div>

        <template v-if="runtime?.canRollback && !isRunning && runtime.rollbackVersion !== current?.version" #footer>
          <div class="row">
            <span class="form-help">可回滚至上一版本：<strong class="mono">{{ runtime.rollbackVersion }}</strong></span>
          </div>
          <PillButton size="small" variant="secondary" icon="refresh" :disabled="busy"
            @click="rollbackError = ''; rollbackOpen = true">
            回滚上一版本
          </PillButton>
        </template>
      </Card>

      <Card v-if="status" class="progress-card">
        <template #title>
          <Icon name="activity" module />升级进度
          <HintIcon label="升级步骤说明" text="升级由独立辅助进程执行，替换和重启过程不会中断。重启后自动校验 /readyz，失败时自动回滚至上一版本程序。" />
        </template>
        <template #action>
          <StatusBadge v-bind="jobBadge(status.state)" />
        </template>

        <div class="row spread progress-meta">
          <span class="small">
            {{ status.action === 'rollback' ? '回滚' : '升级' }}：<strong class="mono">{{ status.fromVersion }} → {{ status.toVersion }}</strong>
          </span>
          <span v-if="status.backupArchive" class="form-help mono">备份：{{ status.backupArchive }}</span>
          <span v-if="reconnecting" class="small secondary">服务重启中，正在等待恢复…</span>
        </div>

        <ol class="step-list" aria-label="升级步骤">
          <li v-for="step in status.steps" :key="step.key" class="step-item" :data-state="step.state">
            <div class="row spread">
              <strong class="small">{{ step.label }}</strong>
              <StatusBadge v-bind="stepBadge(step.state)" />
            </div>
            <span v-if="step.message" class="form-help">{{ step.message }}</span>
          </li>
        </ol>

        <div v-if="status.logs?.length" class="log-wrap">
          <pre class="upgrade-log"><template v-for="(entry, i) in status.logs" :key="i">[{{ formatLogTime(entry.at) }}] {{ entry.step ? `[${entry.step}] ` : '' }}{{ entry.message }}
</template></pre>
        </div>
      </Card>

      <section class="stack releases-section" aria-label="可用版本">
        <div class="row section-heading">
          <h2>可用版本（{{ check?.releases?.length ?? 0 }}）</h2>
          <HintIcon label="版本校验说明" text="仅安装通过 Ed25519 签名和 SHA256 校验的发布包。默认仅允许升级到更高版本，降级须显式确认。" />
        </div>

        <Card v-if="!check?.releases?.length">
          <LoadState state="empty" :title="check?.disabled ? '已关闭在线检查' : '暂无可用版本'"
            :description="check?.disabled ? '可在下方更新设置中启用在线检查。' : '点击上方「检查更新」获取最新发布列表。'" />
        </Card>

        <div v-else class="release-list">
          <Card v-for="(rel, i) in check.releases" :key="rel.tag" class="release-card" :entrance="i">
            <template #title>
              <Icon name="package" module />
              <span class="mono release-tag">{{ rel.tag }}</span>
            </template>
            <template #action>
              <div class="row">
                <StatusBadge v-if="rel.isCurrent" status="normal" label="当前版本" />
                <StatusBadge v-else-if="i === 0 && !rel.isDowngrade" status="checking" label="最新" />
                <StatusBadge v-if="rel.prerelease" status="unpaid" label="预发布" />
              </div>
            </template>

            <div class="row release-meta">
              <span v-if="rel.publishedAt" class="form-help">发布于 {{ localDate(rel.publishedAt) }}</span>
              <span v-if="rel.hasAsset" class="form-help mono">{{ rel.assetName }}（{{ formatBytes(rel.assetSize) }}）</span>
              <span v-else class="form-help">无匹配架构安装包</span>
            </div>

            <ReleaseNotes :body="rel.body" :blocks="rel.blocks" />

            <template #footer>
              <div class="row">
                <a v-if="rel.htmlUrl" class="small" :href="rel.htmlUrl" target="_blank" rel="noopener noreferrer">
                  查看发布页<Icon name="external" :size="14" />
                </a>
              </div>
              <div class="row">
                <PillButton v-if="!rel.isCurrent && !rel.isDowngrade" size="small" icon="download"
                  :disabled="busy || isRunning || !runtime?.canSelfUpgrade || !rel.hasAsset || !rel.hasChecksums || !rel.hasSignature"
                  @click="openUpgradeConfirm(rel)">
                  升级到此版本
                </PillButton>
                <PillButton v-else-if="rel.isDowngrade" size="small" variant="secondary"
                  :disabled="busy || isRunning || !runtime?.canSelfUpgrade || !rel.hasAsset || !rel.hasChecksums || !rel.hasSignature"
                  @click="openUpgradeConfirm(rel)">
                  降级到此版本
                </PillButton>
              </div>
            </template>
          </Card>
        </div>
      </section>

      <Card class="history-card">
        <template #title><Icon name="clock" module />升级历史</template>
        <LoadState v-if="!history.length" state="empty" title="暂无升级记录" />
        <div v-else class="data-table-wrap admin-card-table">
          <table class="data-table">
            <thead>
              <tr>
                <th>时间</th>
                <th>操作</th>
                <th>版本</th>
                <th>结果</th>
                <th>备份 / 说明</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="item in history" :key="item.id">
                <td data-label="时间" class="admin-nowrap">{{ localDate(item.finishedAt || item.startedAt) }}</td>
                <td data-label="操作">{{ item.action === 'rollback' ? '回滚' : '升级' }}</td>
                <td data-label="版本" class="mono">{{ item.fromVersion }} → {{ item.toVersion }}</td>
                <td data-label="结果"><StatusBadge v-bind="jobBadge(item.state)" /></td>
                <td data-label="备份 / 说明">
                  <div class="cell-stack">
                    <span v-if="item.backupArchive" class="mono small">{{ item.backupArchive }}</span>
                    <span v-if="item.error" class="error-text small">{{ item.error }}</span>
                    <span v-else-if="!item.backupArchive" class="form-help">—</span>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </Card>

      <Card v-if="settingsLoaded" class="settings-card">
        <template #title>
          <Icon name="sliders" module />更新设置
          <HintIcon label="更新设置说明" text="离线或内网环境可关闭在线检查。自定义更新源须使用 HTTPS 且遵循 GitHub Releases API 格式。额外可信公钥用于验证自建源签名，每行填写一个 Base64 编码的 32 字节 Ed25519 公钥。" />
        </template>
        <form class="stack settings-form" @submit.prevent="saveSettings">
          <div class="setting-row">
            <label class="check-label">
              <input v-model="settingsForm.enabled" type="checkbox" />
              <span>启用在线更新检查</span>
            </label>
            <HintIcon label="开关说明" text="关闭后不会主动发起出站更新检查请求，适用于离线或受限内网部署。" />
          </div>

          <div class="setting-row channel-row">
            <span class="field-caption">更新渠道</span>
            <Segments v-model="settingsForm.channel" label="更新渠道" :options="channelOptions" />
          </div>

          <Field v-model="settingsForm.sourceUrl" label="更新源 URL"
            placeholder="https://api.github.com/repos/SCIMIRTEAM/ds-panel/releases"
            autocomplete="off" spellcheck="false" />

          <Field v-model="settingsForm.extraKeysText" type="multiline" label="额外可信公钥（可选）" rows="3"
            placeholder="每行一个 Base64 编码的 Ed25519 公钥" autocomplete="off" spellcheck="false" />

          <div class="form-actions">
            <PillButton type="submit" icon="check" :loading="busy">保存设置</PillButton>
          </div>
        </form>
      </Card>
    </template>

    <Sheet v-model="confirmOpen" :title="confirmTarget?.isDowngrade ? '确认降级' : '确认升级'">
      <form v-if="confirmTarget" class="trade stack sheet-form" @submit.prevent="submitUpgrade">
        <p class="small">
          目标版本：<strong class="mono">{{ current?.version }} → {{ confirmTarget.tag }}</strong>
        </p>
        <div v-if="confirmTarget.isDowngrade" role="alert" class="warn-box stack">
          <div class="row warn-head">
            <Icon name="alert" :size="16" />
            <strong>降级风险提示</strong>
          </div>
          <p class="small">目标版本低于当前版本。若数据库结构已随高版本迁移，降级后旧程序将进入维护模式，需从加密备份恢复。</p>
        </div>
        <label v-if="confirmTarget.isDowngrade" class="check-label">
          <input v-model="confirmDowngrade" type="checkbox" />
          <span>我已知晓降级风险并确认降级</span>
        </label>
        <p v-if="confirmError" role="alert" class="error-box">{{ confirmError }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="confirmOpen = false">取消</PillButton>
          <PillButton type="submit" :variant="confirmTarget.isDowngrade ? 'danger' : 'primary'"
            :icon="confirmTarget.isDowngrade ? 'alert' : 'download'"
            :loading="busy" :disabled="confirmTarget.isDowngrade && !confirmDowngrade">
            {{ confirmTarget.isDowngrade ? '确认降级' : '开始升级' }}
          </PillButton>
        </div>
      </form>
    </Sheet>

    <Sheet v-model="rollbackOpen" title="确认回滚上一版本">
      <form class="trade stack sheet-form" @submit.prevent="submitRollback">
        <p class="small">
          将恢复上一版本程序：<strong class="mono">{{ current?.version }} → {{ runtime?.rollbackVersion }}</strong>
        </p>
        <div role="alert" class="warn-box stack">
          <p class="small">若升级期间数据库已执行新迁移，系统会拒绝仅回退程序并给出加密备份恢复指引。</p>
        </div>
        <p v-if="rollbackError" role="alert" class="error-box">{{ rollbackError }}</p>
        <div class="form-actions">
          <PillButton variant="secondary" :disabled="busy" @click="rollbackOpen = false">取消</PillButton>
          <PillButton type="submit" variant="danger" icon="refresh" :loading="busy">确认回滚</PillButton>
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
.warn-box {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--warning-soft);
  color: var(--warning);
  gap: var(--space-xs);
}
.warn-head { gap: var(--space-xs) }
.warn-box p { margin: 0 }
.error-text { margin: 0; color: var(--danger) }
.small { font: var(--body-small) }
p.small { margin: 0 }

.runtime-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 13rem), 1fr));
  gap: var(--space-lg);
}
.runtime-item strong { font: var(--body-strong) }
.badge-line { gap: var(--space-xs); flex-wrap: wrap }
.label-line { gap: 0 }

.progress-meta { gap: var(--space-sm); flex-wrap: wrap }
.step-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 12rem), 1fr));
  gap: var(--space-sm);
}
.step-item {
  display: grid;
  gap: var(--space-xs);
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-module);
  background: var(--well);
  border: 1px solid var(--border);
  min-width: 0;
}
.step-item strong { white-space: nowrap; flex: none }
.step-item[data-state="running"] { border-color: var(--info) }
.step-item[data-state="done"] { border-color: var(--success) }
.step-item[data-state="failed"] { border-color: var(--danger) }
.step-item[data-state="rolled_back"] { border-color: var(--warning) }

.log-wrap {
  max-height: 220px;
  overflow: auto;
  border-radius: var(--radius-control);
  background: var(--well);
  border: 1px solid var(--border);
}
.upgrade-log {
  margin: 0;
  padding: var(--space-md);
  font: var(--code);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-primary);
}

.releases-section { gap: var(--space-md) }
.section-heading h2 { font: var(--section-title) }
.release-list { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--grid-gap) }
.release-tag { font: var(--section-title) }
.release-meta { gap: var(--space-md); flex-wrap: wrap }

.settings-form { gap: var(--space-lg) }
.setting-row {
  display: flex;
  align-items: center;
  gap: var(--space-sm);
  flex-wrap: wrap;
  min-height: var(--control-height);
}
.channel-row { gap: var(--space-md) }
.check-label {
  display: inline-flex;
  align-items: center;
  gap: var(--space-sm);
  min-height: var(--touch);
  font: var(--label);
  cursor: pointer;
}
.check-label input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
.key-section { gap: var(--space-xs) }
.field-caption { font: var(--label) }
.sheet-form .check-label { align-self: flex-start }
.cell-stack { display: grid; gap: 2px; min-width: 0 }
</style>

<style src="../ui/admin-layout.css"></style>
