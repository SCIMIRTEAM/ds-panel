<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import type { ThemeArea } from '../portal/adminPath'
import { api, message, session } from '../portal/api'
import Reauth from '../portal/Reauth.vue'
import { announceAppearance } from '../themes/appearance'
import { areaLabels, formatThemeAreas, themeAreas } from '../themes/defaults'
import Card from '../ui/Card.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'

export type ThemePluginSummary = {
  pluginId: string
  name: string
  publisher: string
  license: string
  state: string
  activeVersion?: string
  themeAreas?: string[]
  supportedAreas?: string[]
  versions: { version: string; revoked?: boolean; signatureVerified: boolean }[]
}

const props = defineProps<{
  themes: ThemePluginSummary[]
  bindings: Record<ThemeArea, string>
  parentBusy?: boolean
}>()

const emit = defineEmits<{
  changed: []
  preview: [pluginId: string, version: string]
  manage: [pluginId: string]
  import: []
  market: []
}>()

const draft = reactive<Record<ThemeArea, string>>({
  home: props.bindings.home || '',
  portal: props.bindings.portal || '',
  admin: props.bindings.admin || '',
})
const savingArea = ref<ThemeArea | ''>('')
const error = ref('')
const notice = ref('')

watch(() => props.bindings, next => {
  draft.home = next.home || ''
  draft.portal = next.portal || ''
  draft.admin = next.admin || ''
}, { deep: true })

function themeById(id: string) {
  return props.themes.find(t => t.pluginId === id)
}

function targetVersion(t: ThemePluginSummary) {
  return t.activeVersion || t.versions[0]?.version || ''
}

function isRevoked(t: ThemePluginSummary) {
  const v = targetVersion(t)
  return Boolean(t.versions.find(item => item.version === v)?.revoked)
}

function supportsArea(t: ThemePluginSummary, area: ThemeArea) {
  const list = t.supportedAreas
  return !list?.length || list.includes(area)
}

function optionLabel(t: ThemePluginSummary, area: ThemeArea) {
  const ver = targetVersion(t)
  if (t.state === 'isolated') return `${t.name}（已隔离）`
  if (isRevoked(t)) return `${t.name}（已撤销）`
  if (!supportsArea(t, area)) return `${t.name}（仅适用：${formatThemeAreas(t.supportedAreas)}）`
  return ver ? `${t.name}（${ver}）` : t.name
}

function previewSelected(area: ThemeArea) {
  const t = themeById(draft[area])
  if (!t) return
  const ver = targetVersion(t)
  if (ver) emit('preview', t.pluginId, ver)
}

async function applyArea(area: ThemeArea, pluginId: string) {
  if (savingArea.value || props.parentBusy) return
  savingArea.value = area
  error.value = notice.value = ''
  try {
    const t = pluginId ? themeById(pluginId) : undefined
    await api<{ bindings: Record<ThemeArea, string> }>('admin/themes/bind', {
      area,
      pluginId,
      version: t ? targetVersion(t) : '',
    })
    await announceAppearance()
    emit('changed')
    notice.value = pluginId
      ? `已将「${areaLabels[area]}」切换为主题「${t?.name || pluginId}」。`
      : `已将「${areaLabels[area]}」恢复为内置默认主题。`
  } catch (err) {
    error.value = message(err)
  } finally {
    savingArea.value = ''
  }
}
</script>

<template>
  <div class="stack theme-manager">
    <p v-if="notice" role="status" class="notice small">{{ notice }}</p>
    <p v-if="error" role="alert" class="alert-box">{{ error }}</p>
    <Reauth v-if="!session?.account.recent" />

    <div class="card-grid area-grid">
      <Card v-for="(area, idx) in themeAreas" :key="area.key" :entrance="idx" class="area-card" :data-theme-area="area.key">
        <template #title>
          <Icon :name="area.icon" module />
          <span>{{ area.label }}</span>
          <HintIcon :label="area.label + '说明'" :text="area.hint" />
        </template>
        <template #action>
          <StatusBadge :status="bindings[area.key] ? 'normal' : 'suspended'"
            :label="bindings[area.key] ? '自定义主题' : '内置默认'" />
        </template>

        <div class="stack area-body">
          <dl class="kv-list">
            <div>
              <dt>当前生效</dt>
              <dd><strong>{{ themeById(bindings[area.key])?.name || '内置默认' }}</strong></dd>
            </div>
            <div>
              <dt>{{ bindings[area.key] ? '版本 / 发布者' : '默认外观' }}</dt>
              <dd class="secondary">
                <template v-if="themeById(bindings[area.key])">
                  {{ targetVersion(themeById(bindings[area.key])!) }} · {{ themeById(bindings[area.key])!.publisher }}
                </template>
                <template v-else>{{ area.defaultSummary }}</template>
              </dd>
            </div>
          </dl>

          <label class="stack area-select">
            <span>选择主题</span>
            <select v-model="draft[area.key]" :aria-label="area.label + '选择'" :disabled="!!savingArea || parentBusy">
              <option value="">内置默认</option>
              <option v-for="t in themes" :key="t.pluginId" :value="t.pluginId" :disabled="t.state === 'isolated'">
                {{ optionLabel(t, area.key) }}
              </option>
            </select>
          </label>
        </div>

        <template #footer>
          <div class="row">
            <PillButton v-if="draft[area.key]" variant="ghost" size="small" icon="eye"
              :disabled="!!savingArea || parentBusy" @click="previewSelected(area.key)">预览</PillButton>
          </div>
          <div class="row">
            <PillButton v-if="bindings[area.key]" variant="secondary" size="small" icon="refresh"
              :disabled="!!savingArea || parentBusy || !session?.account.recent"
              @click="applyArea(area.key, '')">恢复默认</PillButton>
            <PillButton size="small" icon="check" :loading="savingArea === area.key"
              :disabled="!!savingArea || parentBusy || !session?.account.recent || draft[area.key] === bindings[area.key]"
              @click="applyArea(area.key, draft[area.key])">应用</PillButton>
          </div>
        </template>
      </Card>
    </div>

    <Card :entrance="3">
      <template #title>
        <Icon name="sliders" module />
        <span>已安装主题</span>
        <HintIcon label="安装主题说明" text="主题包复用签名插件包机制导入或从市场安装；停用、隔离或密钥撤销后将自动恢复内置默认主题。" />
      </template>
      <template #action>
        <div class="row">
          <PillButton variant="secondary" size="small" icon="upload" :disabled="!!savingArea || parentBusy" @click="$emit('import')">离线导入</PillButton>
          <PillButton variant="ghost" size="small" icon="shop" :disabled="!!savingArea || parentBusy" @click="$emit('market')">前往市场</PillButton>
        </div>
      </template>

      <LoadState v-if="!themes.length" state="empty" title="尚未安装自定义主题" description="当前三个区域均使用内置默认主题。" />
      <div v-else class="theme-list">
        <div v-for="t in themes" :key="t.pluginId" class="theme-row">
          <div class="stack theme-info">
            <div class="row">
              <strong>{{ t.name }}</strong>
              <StatusBadge v-if="isRevoked(t)" status="terminated" label="已撤销" />
              <StatusBadge v-else-if="t.themeAreas?.length" status="normal" :label="'已应用：' + t.themeAreas.map(a => areaLabels[a as ThemeArea] ?? a).join('、')" />
              <StatusBadge v-else status="suspended" label="未应用" />
            </div>
            <div class="row small secondary">
              <span>适用区域：{{ formatThemeAreas(t.supportedAreas) }}</span>
              <span>版本 {{ targetVersion(t) }} · {{ t.publisher }}</span>
            </div>
          </div>
          <div class="row theme-actions">
            <PillButton variant="ghost" size="small" icon="eye" :disabled="!!savingArea || parentBusy"
              @click="$emit('preview', t.pluginId, targetVersion(t))">安全预览</PillButton>
            <PillButton variant="secondary" size="small" icon="sliders" :disabled="!!savingArea || parentBusy"
              @click="$emit('manage', t.pluginId)">管理</PillButton>
          </div>
        </div>
      </div>
    </Card>
  </div>
</template>

<style scoped>
.notice { color: var(--success) }
.alert-box {
  padding: var(--space-md) var(--space-lg);
  border-radius: var(--radius-control);
  background: var(--danger-soft);
  font: var(--body-small);
}
.area-card { grid-template-rows: auto 1fr auto }
.area-body { gap: var(--space-md) }
.area-select { gap: var(--field-gap); font: var(--label) }
.area-select select {
  min-width: 0;
  max-width: 100%;
  width: 100%;
  min-height: var(--control-height);
  padding: var(--space-sm) var(--field-padding);
  border: var(--line) solid var(--field-border);
  border-radius: var(--radius-control);
  color: inherit;
  background: var(--well);
  font: var(--body);
}
.kv-list { margin: 0; display: grid; gap: var(--space-sm); font: var(--body-small) }
.kv-list > div {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  flex-wrap: wrap;
  gap: var(--space-xs) var(--space-md);
  padding-bottom: var(--space-sm);
  border-bottom: var(--line) solid var(--divider);
}
.kv-list > div:last-child { border-bottom: 0; padding-bottom: 0 }
.kv-list dt { color: var(--text-secondary); flex: none }
.kv-list dd { margin: 0; text-align: right; min-width: 0; overflow-wrap: anywhere }
.theme-list { display: grid; gap: var(--space-sm) }
.theme-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-md);
  padding: var(--space-md);
  border-radius: var(--radius-control);
  background: var(--well);
  border: var(--line) solid var(--border);
}
.theme-info { gap: var(--space-xs); flex: 1 1 14rem }
.theme-actions { flex: none }
</style>
