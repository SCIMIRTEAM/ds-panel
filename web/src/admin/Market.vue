<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { api, date, message, session } from '../portal/api'
import Reauth from '../portal/Reauth.vue'
import Card from '../ui/Card.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'

type Config = { mode: 'off' | 'offline' | 'remote'; endpointId: string; catalogKey: string }
type Item = {
  id: string; name: string; version: string; publisher: string; license: string; kind: string
  api: string; core: string; compatible: boolean; installed: boolean; revoked: boolean
  packageDigest: string; size: number; publishedAt: string; source: string; keyId: string
  changelog: string; dataDestination: string; disableImpact: string; capabilities: string[]
  updateFrom?: string; canUpgrade: boolean; added: string[]; removed: string[]
}
type Market = { config: Config; entries: Item[]; invalidKey?: boolean; core: string; api: string }
const props = defineProps<{
  updates: boolean; kinds: Record<string, string>; capLabels: Record<string, string>; revision: number
  parentBusy?: boolean
  keys: { keyId: string; publisher: string; status: string }[]
  endpoints: { id: string; name: string; status: string }[]
}>()
const emit = defineEmits<{ changed: []; upgrade: [id: string, version: string] }>()
const path = 'admin/plugins/market'
const data = ref<Market>()
const config = ref<Config>({ mode: 'off', endpointId: '', catalogKey: '' })
const busy = ref(false)
const error = ref('')
const notice = ref('')
const catalog = ref<File>()
const catalogInput = ref<HTMLInputElement>()
const zipInput = ref<HTMLInputElement>()
const kind = ref('')
const publisher = ref('')
const license = ref('')
const compatible = ref('')
const selected = ref<Item>()
const open = ref(false)
const zip = ref<File>()
const reviewed = ref('')
const entries = computed(() => data.value?.entries ?? [])
const filtered = computed(() => entries.value.filter(e =>
  (!props.updates || e.updateFrom) && (!kind.value || kind.value === e.kind)
  && (!publisher.value || publisher.value === e.publisher) && (!license.value || license.value === e.license)
  && (!compatible.value || compatible.value === String(e.compatible))))
const unsaved = computed(() => config.value.mode !== data.value?.config.mode ||
  config.value.catalogKey !== data.value?.config.catalogKey || config.value.endpointId !== data.value?.config.endpointId)

async function run(fn: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try { await fn() }
  catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
async function load() {
  data.value = await api<Market>(path)
  config.value = { ...data.value.config }
}
onMounted(() => run(load))
watch(() => props.revision, () => run(load))
watch(() => props.updates, () => { error.value = notice.value = '' })
watch(open, v => { if (!v) { reviewed.value = ''; zip.value = undefined; selected.value = undefined; error.value = '' } })
function save() {
  run(async () => {
    const { mode, endpointId, catalogKey } = config.value
    await api(path + '/config', { mode, endpointId: mode === 'remote' ? endpointId : '', catalogKey: mode === 'off' ? '' : catalogKey })
    await load()
    notice.value = '市场设置已保存。'
  })
}
function refresh() {
  run(async () => {
    let payload = {}
    if (config.value.mode === 'offline') {
      if (!catalog.value || catalog.value.size > 1024 * 1024) throw new Error('catalog_invalid')
      // Preserve the original bytes for the server's strict UTF-8 and duplicate-key checks.
      payload = { catalogBase64: await readBase64(catalog.value) }
    }
    const result = await api<{ count: number }>(path + '/refresh', payload)
    await load()
    emit('changed')
    notice.value = '目录签名已核验，共 ' + result.count + ' 个版本。'
  })
}
function capabilities(list: string[]) {
  return list.map(c => props.capLabels[c] ?? c).join('、') || '无'
}
function file(event: Event) { return (event.target as HTMLInputElement).files?.[0] }
function readBase64(f: File) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(new Error('package_invalid'))
    reader.onload = () => resolve(String(reader.result).split(',')[1])
    reader.readAsDataURL(f)
  })
}
function process(item: Item, install: boolean) {
  run(async () => {
    let packageBase64 = reviewed.value
    if (!install && data.value?.config.mode === 'offline') {
      if (!zip.value || zip.value.size > 10 * 1024 * 1024) throw new Error('package_invalid')
      packageBase64 = await readBase64(zip.value)
    }
    const { id, publisher, version } = item
    const payload = { id, publisher, version, packageBase64 }
    if (install) {
      await api(path + '/install', payload)
      await load()
      open.value = false
      emit('changed')
      notice.value = version + ' 已安装，尚未启用。'
    } else {
      const result = await api<{ packageBase64: string; packageDigest: string }>(path + '/review', payload)
      if (result.packageDigest !== item.packageDigest) throw new Error('catalog_invalid')
      if (open.value && selected.value === item) reviewed.value = result.packageBase64
    }
  })
}
function inspect(item: Item) {
  selected.value = item
  reviewed.value = error.value = ''
  zip.value = undefined
  open.value = true
}
</script>

<template>
  <div class="page stack">
    <Card v-if="!data">
      <LoadState v-if="error" state="error" :title="error" @retry="run(load)" />
      <LoadState v-else state="loading" />
    </Card>
    <template v-else>
      <Card v-if="!updates">
        <template #title>
          <Icon name="layers" module />签名目录
          <HintIcon label="签名目录说明" text="仅手动刷新时读取目录。关闭市场后仍可离线安装，已撤销的版本仍受限制。" />
        </template>
        <template #action><StatusBadge :status="data.config.mode === 'off' ? 'suspended' : 'normal'"
          :label="({ off: '已关闭', offline: '本地目录', remote: '远端目录' })[data.config.mode]" /></template>
        <div class="form-grid">
          <label>目录来源
            <select v-model="config.mode">
              <option value="off">关闭市场</option><option value="offline">本地签名 JSON</option><option value="remote">远端授权目录</option>
            </select>
          </label>
          <label v-if="config.mode !== 'off'">目录签名密钥
            <select v-model="config.catalogKey">
              <option value="">请选择信任根</option>
              <option v-for="k in keys.filter(k => k.status === 'active')" :key="k.keyId" :value="k.keyId">{{ k.publisher }} · {{ k.keyId }}</option>
            </select>
          </label>
          <label v-if="config.mode === 'remote'" class="full">授权端点
            <select v-model="config.endpointId">
              <option value="">请选择端点</option>
              <option v-for="ep in endpoints.filter(ep => ep.status === 'enabled')" :key="ep.id" :value="ep.id">{{ ep.name }}</option>
            </select>
          </label>
        </div>
        <Reauth v-if="!session?.account.recent" />
        <div v-if="!unsaved && config.mode === 'offline'" class="row">
          <input ref="catalogInput" hidden type="file" aria-label="选择目录 JSON" accept=".json" @change="catalog = file($event)" />
          <PillButton variant="secondary" icon="upload" @click="catalogInput?.click()">选择目录 JSON</PillButton>
          <span class="form-help" aria-live="polite">{{ catalog?.name || '未选择文件' }}</span>
        </div>
        <div class="form-actions">
          <PillButton :variant="!unsaved && config.mode !== 'off' ? 'secondary' : 'primary'"
            :disabled="busy || !session?.account.recent || !unsaved || (config.mode !== 'off' && !config.catalogKey) || (config.mode === 'remote' && !config.endpointId)"
            @click="save">保存市场设置</PillButton>
          <PillButton v-if="!unsaved && config.mode !== 'off'" icon="refresh" :loading="busy"
            :disabled="!session?.account.recent || (config.mode === 'offline' && !catalog)" @click="refresh">核验并刷新目录</PillButton>
        </div>
      </Card>
      <p v-if="error && !open" role="alert">{{ error }}</p>
      <p v-if="notice" role="status" class="notice small">{{ notice }}</p>
      <p v-if="data.invalidKey" role="alert">目录密钥已失效，请更换信任根。</p>
      <div v-if="entries.length" class="filter-bar">
        <label>插件类型<select v-model="kind"><option value="">全部类型</option>
          <option v-for="(label, key) in kinds" :key="key" :value="key">{{ label }}</option></select></label>
        <label>版本兼容性<select v-model="compatible"><option value="">全部版本</option>
          <option value="true">兼容核心 {{ data.core }} / API {{ data.api }}</option><option value="false">不兼容</option></select></label>
        <label>发布者<select v-model="publisher"><option value="">全部发布者</option>
          <option v-for="p in new Set(entries.map(e => e.publisher))" :key="p">{{ p }}</option></select></label>
        <label>许可<select v-model="license"><option value="">全部许可</option>
          <option v-for="l in new Set(entries.map(e => e.license))" :key="l">{{ l }}</option></select></label>
      </div>
      <Card v-if="!filtered.length">
        <LoadState state="empty" :title="updates ? '暂无待处理更新' : '暂无匹配的版本'" />
      </Card>
      <div v-else class="card-grid">
        <Card v-for="e in filtered" :key="e.id + e.version" class="market-card">
          <template #title><Icon name="layers" module />{{ e.name }}</template>
          <template #action>
            <StatusBadge v-if="e.revoked" status="terminated" label="已撤销" />
            <StatusBadge v-else-if="!e.compatible" status="suspended" label="不兼容" />
            <StatusBadge v-else status="normal" :label="e.installed ? '已安装' : '签名有效'" />
          </template>
          <div class="stack">
            <span class="mono small">{{ e.id }}</span>
            <span class="small">{{ kinds[e.kind] }} · {{ e.version }} · 密钥 {{ e.keyId }}</span>
            <span class="secondary small">{{ e.publisher }} · {{ e.license }}</span>
            <span class="secondary small">{{ e.changelog }}</span>
            <div v-if="e.updateFrom" class="stack small detail">
              <strong class="mono">{{ e.updateFrom }} → {{ e.version }}</strong>
              <span>新增权限　{{ capabilities(e.added) }}</span><span>移除权限　{{ capabilities(e.removed) }}</span>
            </div>
          </div>
          <template #footer>
            <PillButton variant="secondary" icon="search" :disabled="busy || parentBusy" @click="inspect(e)">市场详情</PillButton>
            <HintIcon v-if="e.installed && e.updateFrom && !e.canUpgrade" label="升级说明" text="插件未启用，请在「已安装」中审核版本和权限。" />
            <PillButton v-if="e.installed && e.updateFrom && e.canUpgrade" :disabled="busy || parentBusy" @click="emit('upgrade', e.id, e.version)">审核升级</PillButton>
          </template>
        </Card>
      </div>
    </template>
    <Sheet v-model="open" :title="selected?.name || '市场详情'">
      <div v-if="selected" class="trade stack">
        <dl class="facts">
          <dt>来源</dt><dd>{{ data?.config.mode === 'offline' ? '本地签名目录' : selected.source }}</dd>
          <dt>发布者</dt><dd>{{ selected.publisher }} · {{ selected.keyId }}</dd>
          <dt>版本</dt><dd>{{ selected.id }} @ {{ selected.version }}</dd>
          <dt>发布于</dt><dd>{{ date(selected.publishedAt) }}</dd>
          <dt>许可</dt><dd>{{ selected.license }}</dd>
          <dt>兼容范围</dt><dd>核心 {{ selected.core }} · API {{ selected.api }}</dd>
          <dt>更新记录</dt><dd>{{ selected.changelog }}</dd>
          <dt>所需权限</dt><dd>{{ capabilities(selected.capabilities) }}</dd>
          <dt>数据去向</dt><dd>{{ selected.dataDestination }}</dd>
          <dt>停用影响</dt><dd>{{ selected.disableImpact }}</dd>
          <dt>包大小</dt><dd>{{ selected.size.toLocaleString() }} 字节</dd>
          <dt>SHA-256</dt><dd class="mono">{{ selected.packageDigest }}</dd>
        </dl>
        <p v-if="selected.revoked" role="alert">该版本已撤销，禁止安装和升级。</p>
        <p v-else-if="!selected.compatible" role="alert">当前核心或 API 版本不兼容。</p>
        <template v-else-if="!selected.installed">
          <Reauth v-if="!session?.account.recent" />
          <div v-if="!reviewed && data?.config.mode === 'offline'" class="row">
            <input ref="zipInput" hidden type="file" aria-label="选择市场 ZIP" accept=".zip" @change="zip = file($event)" />
            <PillButton variant="secondary" icon="upload" @click="zipInput?.click()">选择市场 ZIP</PillButton>
            <span class="form-help" aria-live="polite">{{ zip?.name || '未选择文件' }}</span>
          </div>
          <p v-if="reviewed" role="status" class="small">核验通过，尚未安装，关闭后将丢弃。</p>
          <div class="form-actions">
            <PillButton v-if="!reviewed" :loading="busy" :disabled="!session?.account.recent || (data?.config.mode === 'offline' && !zip)"
              @click="process(selected, false)">{{ data?.config.mode === 'offline' ? '核验本地包' : '下载并核验' }}</PillButton>
            <PillButton v-else :loading="busy" :disabled="!session?.account.recent" @click="process(selected, true)">确认安装此版本</PillButton>
          </div>
        </template>
        <p v-if="error" role="alert">{{ error }}</p>
      </div>
    </Sheet>
  </div>
</template>

<style scoped>
.notice { color: var(--success) }
[role=alert] { padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control); background: var(--danger-soft) }
@media (min-width: 640px) {
  .filter-bar { grid-template-columns: repeat(2, minmax(0, 1fr)) }
  @container (min-width: 42rem) {
    .filter-bar { grid-template-columns: repeat(4, minmax(0, 1fr)) }
  }
}
.market-card { grid-template-rows: auto 1fr auto }
.facts { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: var(--space-md); margin: 0; font: var(--body-small) }
dt { color: var(--text-secondary) }
dd { margin: 0; text-align: right; font-variant-numeric: tabular-nums }
</style>
