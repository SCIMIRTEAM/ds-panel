<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import CatalogImport from './CatalogImport.vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Reauth from '../portal/Reauth.vue'
import { api, message, session } from '../portal/api'
import {
  adapterNames, localDate, mockModes, syncErrorLabels,
  type AuthorizedEndpoint, type RestConfig, type UpstreamSummary,
} from '../portal/commerce'

const upstreams = ref<UpstreamSummary[]>()
const endpoints = ref<AuthorizedEndpoint[]>([])
const mockAllowed = ref(false)
const localAllowed = ref(false)
const canManageEndpoints = ref(false)
const busy = ref(false)
const testing = ref(false)
const testResult = ref('')
const testOK = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')
const importer = ref<InstanceType<typeof CatalogImport>>()
function imported(text: string) {
  notice.value = text
  void load()
}

const open = ref(false)
const sheetMode = ref<'account' | 'mock' | 'endpoint'>('account')
const editID = ref('')
const editVersion = ref(0)
const name = ref('')
const pluginId = ref('placeholder')
const plugins = ref<{ id: string; name: string }[]>([])
const status = ref<'enabled' | 'disabled'>('enabled')
const syncMinutes = ref('15')

// Generic REST account fields (strict whitelist only, no script/template execution).
const restEndpointID = ref('')
const restSecret = ref('')
const mofang = computed(() => ['mofang-finance', 'mofang-v10'].includes(pluginId.value))
const finance = computed(() => pluginId.value === 'mofang-finance')
const username = ref('')
const apiMode = ref('auto')
const mofangTimeout = ref('15')
const gateway = ref('')
const operatePassword = ref('')
const hasSecret = ref(false)
function clearCredentials() {
  restSecret.value = ''
  operatePassword.value = ''
  testResult.value = ''
}
const restAuthScheme = ref<'bearer' | 'header'>('bearer')
const restAuthHeader = ref('X-API-Key')
const restTimeout = ref('8')
const restSupportsResume = ref(true)
const restSupportsLookup = ref(true)
const restRegionMode = ref<'mapped' | 'fixed'>('mapped')
const restRegionCode = ref('')
const restAllowedFields = ref('')
const restCycleMonth = ref('month')
const restCycleQuarter = ref('quarter')
const restCycleYear = ref('year')
const restStatusLines = ref('running=active\npaused=suspended\ndestroyed=terminated')

// Authorized endpoint fields.
const epID = ref('')
const epName = ref('')
const epBaseURL = ref('')
const epStatus = ref<'enabled' | 'disabled'>('enabled')
const epAllowLocal = ref(false)

// Mock control fields.
const mockTarget = ref<UpstreamSummary>()
const mockMode = ref<keyof typeof mockModes>('immediate')
const delaySeconds = ref('5')
const supportsResume = ref(true)
const supportsLookup = ref(true)
const unknownStatus = ref(false)
const advanceSeconds = ref('0')

const needsReauth = computed(() => sheetMode.value === 'endpoint' ||
  (sheetMode.value === 'account' && !!(restSecret.value.trim() || operatePassword.value.trim())))

const pluginLabel = (id: string) => adapterNames[id] || plugins.value.find(p => p.id === id)?.name || '上游插件'

function formatStatusMap(m?: Record<string, string>) {
  if (!m || !Object.keys(m).length) return 'running=active\npaused=suspended\ndestroyed=terminated'
  return Object.entries(m).sort(([a], [b]) => a.localeCompare(b)).map(([k, v]) => k + '=' + v).join('\n')
}

function parseStatusMap(text: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const rawLine of text.split(/[\n,]+/)) {
    const line = rawLine.trim()
    if (!line) continue
    const idx = line.indexOf('=')
    if (idx <= 0 || idx === line.length - 1) throw new Error('invalid_catalog')
    out[line.slice(0, idx).trim()] = line.slice(idx + 1).trim()
  }
  return out
}

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    const res = await api<{
      upstreams: UpstreamSummary[]; plugins?: { id: string; name: string }[]; endpoints: AuthorizedEndpoint[]
      mockAllowed: boolean; localAllowed: boolean; canManageEndpoints: boolean
    }>('admin/upstreams')
    upstreams.value = res.upstreams
    plugins.value = res.plugins ?? []
    endpoints.value = res.endpoints ?? []
    mockAllowed.value = res.mockAllowed
    localAllowed.value = res.localAllowed
    canManageEndpoints.value = res.canManageEndpoints
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

function openEndpoint(item?: AuthorizedEndpoint) {
  sheetMode.value = 'endpoint'
  epID.value = item?.id ?? ''
  epName.value = item?.name ?? ''
  epBaseURL.value = item?.baseUrl ?? ''
  epStatus.value = item?.status ?? 'enabled'
  epAllowLocal.value = item?.allowLocal ?? false
  error.value = ''
  open.value = true
}

function openAccount(item?: UpstreamSummary) {
  sheetMode.value = 'account'
  editID.value = item?.id ?? ''
  editVersion.value = item?.version ?? 0
  name.value = item?.name ?? ''
  pluginId.value = item?.pluginId ?? 'placeholder'
  status.value = item?.status ?? 'enabled'
  syncMinutes.value = String(item?.syncMinutes ?? 15)

  const rc = item?.rest?.config
  username.value = item?.mofang?.username ?? ''
  gateway.value = item?.mofang?.gateway ?? ''
  apiMode.value = item?.mofang?.apiMode ?? 'auto'
  mofangTimeout.value = String(item?.mofang?.timeoutSeconds ?? 15)
  hasSecret.value = !!(item?.rest?.secretConfigured || item?.mofang?.secretConfigured)
  restEndpointID.value = item?.mofang?.endpointId ?? item?.rest?.endpointId ?? endpoints.value.find(e => e.status === 'enabled')?.id ?? ''
  clearCredentials()
  restAuthScheme.value = rc?.authScheme === 'header' ? 'header' : 'bearer'
  restAuthHeader.value = rc?.authHeader || 'X-API-Key'
  restTimeout.value = String(rc?.timeoutSeconds ?? 8)
  restSupportsResume.value = rc?.supportsResume ?? true
  restSupportsLookup.value = rc?.supportsLookup ?? true
  restRegionMode.value = rc?.regionMode === 'fixed' ? 'fixed' : 'mapped'
  restRegionCode.value = rc?.regionCode ?? ''
  restAllowedFields.value = (rc?.allowedOptionFields ?? []).join(', ')
  restCycleMonth.value = rc?.cycleMap?.month ?? 'month'
  restCycleQuarter.value = rc?.cycleMap?.quarter ?? 'quarter'
  restCycleYear.value = rc?.cycleMap?.year ?? 'year'
  restStatusLines.value = formatStatusMap(rc?.statusMap)

  error.value = ''
  testResult.value = ''
  testOK.value = false
  open.value = true
}

function openMock(item: UpstreamSummary) {
  sheetMode.value = 'mock'
  mockTarget.value = item
  mockMode.value = item.mock?.mode ?? 'immediate'
  delaySeconds.value = String(item.mock?.delaySeconds ?? 5)
  supportsResume.value = item.mock?.supportsResume ?? true
  supportsLookup.value = item.mock?.supportsLookup ?? true
  unknownStatus.value = item.mock?.unknownStatus ?? false
  advanceSeconds.value = '0'
  error.value = ''
  open.value = true
}

function accountBody(): Record<string, unknown> {
  const body: Record<string, unknown> = {
    id: editID.value || undefined,
    version: editVersion.value || undefined,
    name: name.value.trim(),
    pluginId: pluginId.value,
    status: status.value,
    syncMinutes: parseInt(syncMinutes.value, 10) || 15,
  }
  if (mofang.value) {
    body.endpointId = restEndpointID.value
    body.username = username.value.trim()
    body.timeoutSeconds = Number(mofangTimeout.value)
    if (finance.value) body.apiMode = apiMode.value
    else {
      body.gateway = gateway.value.trim()
      if (operatePassword.value.trim()) body.operatePassword = operatePassword.value
    }
    if (restSecret.value.trim()) body.apiSecret = restSecret.value
  } else if (pluginId.value === 'generic-rest') {
    const allowedOptionFields = restAllowedFields.value
      .split(/[\s,]+/)
      .map(s => s.trim())
      .filter(Boolean)
    const restCfg: RestConfig = {
      timeoutSeconds: parseInt(restTimeout.value, 10) || 8,
      authScheme: restAuthScheme.value,
      authHeader: restAuthScheme.value === 'header' ? restAuthHeader.value.trim() : undefined,
      supportsResume: restSupportsResume.value,
      supportsLookup: restSupportsLookup.value,
      regionMode: restRegionMode.value,
      regionCode: restRegionMode.value === 'fixed' ? restRegionCode.value.trim() : undefined,
      allowedOptionFields,
      cycleMap: {
        month: restCycleMonth.value.trim() || 'month',
        quarter: restCycleQuarter.value.trim() || 'quarter',
        year: restCycleYear.value.trim() || 'year',
      },
      statusMap: parseStatusMap(restStatusLines.value),
    }
    body.endpointId = restEndpointID.value
    body.rest = restCfg
    if (restSecret.value.trim()) body.apiSecret = restSecret.value.trim()
  }
  return body
}

async function testConnection() {
  if (busy.value || testing.value) return
  testing.value = true
  testResult.value = ''
  error.value = ''
  try {
    const res = await api<{ ok: boolean; groups?: number; products?: number; message?: string }>('admin/upstreams/test', accountBody())
    testOK.value = !!res.ok
    testResult.value = res.ok ? `连接成功：${res.groups ?? 0} 个分组，${res.products ?? 0} 件商品` : (res.message || '连接失败，请核对配置')
  } catch (err) {
    testOK.value = false
    testResult.value = message(err)
  } finally {
    testing.value = false
  }
}

async function save() {
  if (busy.value || testing.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    if (sheetMode.value === 'endpoint') {
      await api('admin/upstreams/endpoints', {
        id: epID.value.trim(),
        name: epName.value.trim(),
        baseUrl: epBaseURL.value.trim(),
        status: epStatus.value,
        allowLocal: localAllowed.value && epAllowLocal.value,
      })
      notice.value = '授权出站端点已保存。'
    } else if (sheetMode.value === 'account') {
      await api('admin/upstreams', accountBody())
      clearCredentials()
      notice.value = '上游账号已保存。'
    } else if (mockTarget.value) {
      await api('admin/upstreams/mock', {
        accountId: mockTarget.value.id,
        mode: mockMode.value,
        delaySeconds: parseInt(delaySeconds.value, 10) || 0,
        supportsResume: supportsResume.value,
        supportsLookup: supportsLookup.value,
        unknownStatus: unknownStatus.value,
        advanceSeconds: parseInt(advanceSeconds.value, 10) || 0,
      })
      notice.value = '演练设置已更新'
    }
    open.value = false
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}

async function quickAdvance(item: UpstreamSummary, secs: number) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    await api('admin/upstreams/mock', { accountId: item.id, advanceSeconds: secs })
    notice.value = '虚拟时钟已推进。'
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
  await load()
}

onMounted(load)
</script>

<template>
  <PageHeader title="上游账号管理" subtitle="管理交付适配器与出站端点">
    <template #actions>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      <PillButton v-if="canManageEndpoints" variant="secondary" icon="monitor" @click="openEndpoint()">新增端点</PillButton>
      <PillButton icon="plus" @click="openAccount()">新增账号</PillButton>
    </template>
  </PageHeader>

  <Card v-if="upstreams && !failure">
    <template #title>
      <Icon name="monitor" module />出站限制
      <HintIcon label="出站限制说明" :text="mockAllowed
        ? '模拟交付无需联网，其他适配器可使用授权的本地回环端点，禁止访问内网和云元数据。'
        : '连接时会校验目标地址，禁止重定向及访问内网和云元数据。'" />
    </template>
    <template #action>
      <StatusBadge :status="mockAllowed ? 'checking' : 'suspended'" :label="mockAllowed ? '演示环境' : '正式环境'" />
    </template>
    <p v-if="!mockAllowed" role="alert" class="alert-banner">正式站禁用模拟适配器，仅允许访问已授权的公网加密端点。</p>
  </Card>

  <Card v-if="endpoints.length" :entrance="1">
    <template #title><Icon name="sliders" module />已授权出站端点（{{ endpoints.length }}）</template>
    <div class="endpoint-list">
      <div v-for="ep in endpoints" :key="ep.id" class="endpoint-item">
        <div class="stack endpoint-info">
          <strong>{{ ep.name }} <span class="mono secondary">({{ ep.id }})</span></strong>
          <span class="mono small secondary endpoint-url">{{ ep.baseUrl }}</span>
        </div>
        <div class="row">
          <StatusBadge v-if="ep.allowLocal" status="checking" label="本地回环" />
          <StatusBadge :status="ep.status === 'enabled' ? 'normal' : 'suspended'" :label="ep.status === 'enabled' ? '已启用' : '已停用'" />
          <PillButton v-if="canManageEndpoints" variant="ghost" size="small" icon="edit" @click="openEndpoint(ep)">编辑</PillButton>
        </div>
      </div>
    </div>
  </Card>

  <p v-if="notice" role="status" class="notice small">{{ notice }}</p>

  <Card v-if="failure || !upstreams">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>
  <Card v-else-if="!upstreams.length">
    <LoadState state="empty" title="暂无上游账号" />
  </Card>

  <div v-else class="card-grid">
    <Card v-for="(u, i) in upstreams" :key="u.id" class="upstream-card" :entrance="i + 1">
      <template #title><Icon name="layers" module />{{ u.name }}</template>
      <template #action>
        <StatusBadge :status="u.status === 'enabled' ? 'normal' : 'suspended'" :label="u.status === 'enabled' ? '已启用' : '已停用'" />
      </template>

      <div class="stack">
        <div class="kv-row small">
          <span class="secondary">适配器类型</span>
          <strong>{{ pluginLabel(u.pluginId) }}</strong>
        </div>
        <div class="kv-row small">
          <span class="secondary">同步周期</span>
          <span>每 {{ u.syncMinutes }} 分钟 · {{ u.serviceCount }} 台实例</span>
        </div>
        <p v-if="u.lastCatalogError" class="small last-error">上次拉取失败：{{ u.lastCatalogError.message }}</p>
        <div class="kv-row small">
          <span class="secondary">最近同步</span>
          <span>{{ u.lastSyncAt ? localDate(u.lastSyncAt) : '尚未同步' }}</span>
        </div>
        <div class="kv-row small">
          <span class="secondary">下次同步</span>
          <span>{{ u.nextSyncAt ? localDate(u.nextSyncAt) : '—' }}</span>
        </div>
        <div v-if="u.lastSyncError" class="kv-row small">
          <span class="secondary">失败原因</span>
          <span class="sync-error-text">{{ syncErrorLabels[u.lastSyncError] ?? '同步失败，请检查上游配置' }}</span>
        </div>
        <div v-else-if="u.lastSyncStatus === 'ok'" class="kv-row small">
          <span class="secondary">同步结果</span>
          <span>同步成功</span>
        </div>

        <template v-if="u.capabilities">
          <div class="row small">
            <StatusBadge status="normal" :label="u.capabilities.terminate ? '开通/续费/终止' : '开通/续费'" />
            <StatusBadge v-if="u.capabilities.terminationRequest" status="normal" label="申请停用" />
            <StatusBadge v-else-if="u.pluginId === 'mofang-finance'" status="suspended" icon="close" label="不支持删除" />
            <StatusBadge v-if="u.capabilities.power" status="normal" label="电源控制" />
            <StatusBadge v-if="u.capabilities.reinstall" status="normal" label="重装系统" />
            <StatusBadge v-if="!u.mofang" :status="u.capabilities.resume ? 'normal' : 'unpaid'" :label="u.capabilities.resume ? '支持恢复' : '不支持恢复'" />
            <StatusBadge v-if="!u.mofang" :status="u.capabilities.asyncQuery ? 'normal' : 'unpaid'" :label="u.capabilities.asyncQuery ? '支持对查' : '不支持对查'" />
          </div>
        </template>

        <div v-if="u.mofang" class="info-panel stack">
          <div class="kv-row small"><span class="secondary">授权端点</span>{{ u.mofang.endpointName }}</div>
          <div class="kv-row small"><span class="secondary">加密凭据</span>{{ u.mofang.secretConfigured ? '已加密保存' : '未配置' }}</div>
        </div>
        <template v-if="u.rest">
          <div class="info-panel stack">
            <div class="kv-row small"><span class="secondary">授权端点</span><span class="mono">{{ u.rest.endpointName || u.rest.endpointId }}</span></div>
            <span v-if="u.rest.endpointBaseUrl" class="mono small endpoint-url">{{ u.rest.endpointBaseUrl }}</span>
            <div class="kv-row small">
              <span class="secondary">加密凭据</span>
              <span>{{ u.rest.secretConfigured ? '已加密保存' + (u.rest.secretRotatedAt ? '（' + localDate(u.rest.secretRotatedAt) + '）' : '') : '未配置' }}</span>
            </div>
            <div class="kv-row small">
              <span class="secondary">超时 / 区域</span>
              <span>{{ u.rest.config.timeoutSeconds }} 秒 · {{ u.rest.config.regionMode === 'fixed' ? '固定 ' + u.rest.config.regionCode : '按映射' }}</span>
            </div>
          </div>
        </template>

        <template v-if="u.mock">
          <div class="info-panel stack">
            <div class="kv-row small"><span class="secondary">演练模式</span><strong>{{ mockModes[u.mock.mode] }}</strong></div>
            <div class="kv-row small"><span class="secondary">虚拟时钟</span><span class="mono">{{ localDate(u.mock.virtualNow) }}</span></div>
            <div class="kv-row small"><span class="secondary">演练记录</span><span>{{ u.mock.instanceCount }} 实例 · {{ u.mock.operationCount }} 操作</span></div>
            <div class="row">
              <PillButton variant="secondary" size="small" icon="clock" :disabled="busy" @click="quickAdvance(u, 10)">+10 秒</PillButton>
              <PillButton variant="secondary" size="small" :disabled="busy" @click="quickAdvance(u, 86400)">+1 天</PillButton>
              <PillButton variant="secondary" size="small" :disabled="busy" @click="quickAdvance(u, 30 * 86400)">+30 天</PillButton>
            </div>
          </div>
        </template>
      </div>

      <template #footer>
        <PillButton v-if="u.status === 'enabled'" size="small" icon="upstream" @click="importer?.show(u.id)">拉取商品</PillButton>
        <PillButton v-if="u.status === 'enabled' && u.pluginId !== 'placeholder'" variant="secondary" size="small" icon="refresh" @click="importer?.show(u.id, true)">立即同步</PillButton>
        <PillButton variant="secondary" size="small" icon="edit" @click="openAccount(u)">编辑账号</PillButton>
        <PillButton v-if="u.pluginId === 'mock' && mockAllowed" size="small" icon="sliders" @click="openMock(u)">配置演练</PillButton>
      </template>
    </Card>
  </div>

  <CatalogImport ref="importer" :accounts="upstreams ?? []" @changed="imported" />
  <Sheet v-model="open" :title="sheetMode === 'endpoint' ? '授权出站端点' : sheetMode === 'account' ? '上游账号' : '演练设置'">
    <form class="trade stack" @submit.prevent="save">
      <template v-if="sheetMode === 'endpoint'">
        <div class="form-grid">
          <Field v-model="epID" label="端点标识" required maxlength="64" />
          <Field v-model="epName" label="端点名称" required maxlength="96" />
          <Field v-model="epBaseURL" label="基础地址" required maxlength="256" />
          <label>端点状态
            <select v-model="epStatus">
              <option value="enabled">启用</option>
              <option value="disabled">停用</option>
            </select>
          </label>
        </div>
        <label v-if="localAllowed" class="check-line">
          <input v-model="epAllowLocal" type="checkbox" /><span>允许本地回环测试</span>
        </label>
        <p v-else role="alert" class="alert-banner">仅允许公网加密地址。</p>
        <Reauth />
      </template>

      <template v-else-if="sheetMode === 'account'">
        <div class="form-grid">
          <Field v-model="name" label="账号名称" required maxlength="64" />
          <label>适配器类型
            <select v-model="pluginId" aria-label="适配器类型" @change="clearCredentials">
              <option value="placeholder">占位账号</option>
              <option value="generic-rest">通用接口适配器</option>
              <option value="mofang-finance">魔方财务</option>
              <option value="mofang-v10">魔方 V10</option>
              <option v-if="mockAllowed" value="mock">模拟适配器</option>
              <option v-for="p in plugins" :key="p.id" :value="p.id">{{ p.name }}</option>
            </select>
          </label>
          <label>账号状态
            <select v-model="status">
              <option value="enabled">启用</option>
              <option value="disabled">停用</option>
            </select>
          </label>
          <Field v-model="syncMinutes" label="同步间隔（5 至 1440 分钟）" inputmode="numeric" required pattern="[0-9]{1,4}" />
        </div>

        <template v-if="mofang">
          <div class="row section-divider">
            <h3>{{ pluginLabel(pluginId) }}</h3>
            <HintIcon label="接口配置说明" :text="finance
              ? '超时可设为 3 至 60 秒。选择站点根地址。自动识别会先尝试标准前端接口，找不到时切换到 V1 接口。密钥留空不修改，修改需复核身份。'
              : '超时可设为 3 至 60 秒。选择站点根地址。操作密码用于续费等敏感操作，可选填。令牌和密码留空不修改，修改需复核身份。'" />
          </div>
          <div class="form-grid">
            <label class="full">已授权出站端点
              <select v-model="restEndpointID" required>
                <option value="">请选择已授权端点</option>
                <option v-for="ep in endpoints.filter(e => e.status === 'enabled')" :key="ep.id" :value="ep.id">{{ ep.name }}</option>
              </select>
            </label>
            <Field v-model="username" :label="finance ? '接口账号' : '会员账号'" required maxlength="256" autocomplete="off" />
            <Field v-model="restSecret" :label="finance ? '接口密钥' : '接口令牌'" :required="!hasSecret"
              :placeholder="hasSecret ? '留空不修改' : ''" type="password" autocomplete="new-password" maxlength="512" />
            <label v-if="finance">接口模式
              <select v-model="apiMode">
                <option value="auto">自动识别</option>
                <option value="legacy">标准前端接口</option>
                <option value="v1">V1 接口</option>
              </select>
            </label>
            <Field v-else v-model="operatePassword" label="操作密码" placeholder="选填，留空不修改" type="password" autocomplete="new-password" maxlength="512" />
            <div v-if="!finance" class="gateway-field">
              <div class="row">
                <label for="payment-gateway">支付网关</label>
                <HintIcon label="支付网关说明" text="开通和续费用于支付上游订单。留空默认使用余额（credit），仅支持字母、数字、下划线和短横线。" />
              </div>
              <input id="payment-gateway" v-model="gateway" placeholder="默认余额" maxlength="64" pattern="[A-Za-z0-9_\-]{1,64}" autocomplete="off" />
            </div>
            <Field v-model="mofangTimeout" label="请求超时（秒）" required inputmode="numeric" pattern="[3-9]|[1-5][0-9]|60" />
          </div>
          <Reauth v-if="needsReauth" />
        </template>
        <template v-else-if="pluginId === 'generic-rest'">
          <div class="row section-divider">
            <h3>通用接口配置</h3>
            <HintIcon label="认证与转发说明" text="上游需实现本面板的标准接口，包括商品目录和实例生命周期接口。对接魔方财务或魔方 V10，请直接选择对应的内置适配器。凭据留空不修改。" />
          </div>
          <div class="form-grid">
            <label class="full">已授权出站端点
              <select v-model="restEndpointID" required>
                <option value="">请选择已授权端点</option>
                <option v-for="ep in endpoints.filter(e => e.status === 'enabled')" :key="ep.id" :value="ep.id">
                  {{ ep.name }}（{{ ep.baseUrl }}）
                </option>
              </select>
            </label>
            <label>认证方式
              <select v-model="restAuthScheme">
                <option value="bearer">持有者令牌</option>
                <option value="header">自定义请求头</option>
              </select>
            </label>
            <Field v-model="restSecret" label="认证凭据" placeholder="留空保留原值" type="password" autocomplete="new-password" maxlength="512" />
            <Field v-if="restAuthScheme === 'header'" v-model="restAuthHeader" label="认证请求头名称" maxlength="32" />
            <Field v-model="restTimeout" label="请求超时（2 至 15 秒）" inputmode="numeric" pattern="[0-9]{1,2}" />
            <label>区域模式
              <select v-model="restRegionMode">
                <option value="mapped">按商品映射</option>
                <option value="fixed">固定区域</option>
              </select>
            </label>
            <Field v-if="restRegionMode === 'fixed'" v-model="restRegionCode" label="固定区域代码" maxlength="32" required />
            <Field v-model="restAllowedFields" label="允许转发的字段" maxlength="256" placeholder="用英文逗号分隔" />
          </div>
          <div class="form-grid cycle-grid">
            <Field v-model="restCycleMonth" label="月付远端单位" maxlength="40" />
            <Field v-model="restCycleQuarter" label="季付远端单位" maxlength="40" />
            <Field v-model="restCycleYear" label="年付远端单位" maxlength="40" />
          </div>
          <Field v-model="restStatusLines" type="multiline" label="状态映射（每行一个远端状态=本地状态）" rows="4" />
          <label class="check-line"><input v-model="restSupportsResume" type="checkbox" />支持恢复</label>
          <label class="check-line"><input v-model="restSupportsLookup" type="checkbox" />支持操作对查</label>
          <Reauth v-if="restSecret.trim().length > 0" />
        </template>
      </template>

      <template v-else>
        <div class="form-grid">
          <label class="full">演练模式
            <select v-model="mockMode">
              <option v-for="(label, key) in mockModes" :key="key" :value="key">{{ label }}</option>
            </select>
          </label>
          <Field v-model="delaySeconds" label="完成延迟（秒）" inputmode="numeric" pattern="[0-9]{1,4}" />
          <Field v-model="advanceSeconds" label="推进虚拟时钟（秒）" inputmode="numeric" pattern="[0-9]{1,8}" />
        </div>
        <label class="check-line"><input v-model="supportsResume" type="checkbox" />支持恢复</label>
        <div class="row">
          <label class="check-line"><input v-model="supportsLookup" type="checkbox" />支持操作对查</label>
          <HintIcon label="操作对查说明" text="关闭后，断连的操作直接转人工处置。" />
        </div>
        <label class="check-line"><input v-model="unknownStatus" type="checkbox" />模拟未知远端状态</label>
      </template>

      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <p v-if="sheetMode === 'account' && testResult" :role="testOK ? 'status' : 'alert'" class="small test-result">{{ testResult }}</p>
      <div class="form-actions">
        <PillButton v-if="sheetMode === 'account' && (mofang || pluginId === 'generic-rest')" variant="secondary" icon="monitor" :loading="testing" :disabled="busy || (needsReauth && !session?.account.recent)" @click="testConnection">测试连接</PillButton>
        <PillButton type="submit" :loading="busy" :disabled="testing || (needsReauth && !session?.account.recent)">保存配置</PillButton>
      </div>
    </form>
  </Sheet>
</template>

<style scoped>
.sync-error-text { color: var(--danger); text-align: right }
.endpoint-list { display: grid; min-width: 0 }
.endpoint-item {
  display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between;
  gap: var(--space-md); padding-block: var(--space-md); border-top: var(--line) solid var(--divider); min-width: 0;
}
.endpoint-info { gap: 4px; min-width: 0; flex: 1 1 200px }
.endpoint-url { overflow-wrap: anywhere }

.upstream-card { grid-template-rows: auto 1fr auto }
.kv-row { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: var(--space-xs) var(--space-md); min-width: 0 }
.kv-row > * { min-width: 0 }
.info-panel { padding: var(--space-md); border-radius: var(--radius-control); background: var(--surface-subtle); border: var(--line) solid var(--border) }

.notice { color: var(--success) }
.last-error, .test-result { color: var(--link); margin: 0; overflow-wrap: anywhere }
.form-actions { display: flex; flex-wrap: wrap; gap: var(--space-sm) }
.alert-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--danger-soft); color: var(--danger); font: var(--body);
}

.section-divider { padding-top: var(--space-sm); border-top: var(--line) solid var(--divider) }
.gateway-field { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--field-gap); min-width: 0 }
.gateway-field label { font: var(--label) }
@media (min-width: 640px) { .cycle-grid { grid-template-columns: repeat(3, minmax(0, 1fr)) } }
.check-line {
  display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-sm);
  min-height: var(--touch); font: var(--label); cursor: pointer; min-width: 0;
}
.check-line input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
</style>
