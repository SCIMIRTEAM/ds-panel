<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Reauth from '../portal/Reauth.vue'
import { api, message, session } from '../portal/api'
import {
  localDate, mockModes,
  type AuthorizedEndpoint, type RestConfig, type UpstreamSummary,
} from '../portal/commerce'

const upstreams = ref<UpstreamSummary[]>()
const endpoints = ref<AuthorizedEndpoint[]>([])
const mockAllowed = ref(false)
const localAllowed = ref(false)
const canManageEndpoints = ref(false)
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

const open = ref(false)
const sheetMode = ref<'account' | 'mock' | 'endpoint'>('account')
const editID = ref('')
const editVersion = ref(0)
const name = ref('')
const pluginId = ref<'placeholder' | 'mock' | 'generic-rest'>('placeholder')
const status = ref<'enabled' | 'disabled'>('enabled')
const syncMinutes = ref('15')

// Generic REST account fields (strict whitelist only, no script/template execution).
const restEndpointID = ref('')
const restSecret = ref('')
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

const needsReauth = computed(() =>
  sheetMode.value === 'endpoint' || (sheetMode.value === 'account' && pluginId.value === 'generic-rest' && restSecret.value.trim().length > 0)
)

const pluginLabel = (id: string) =>
  id === 'mock' ? 'Mock 演示适配器' : id === 'generic-rest' ? '通用 REST 适配器' : '占位账号'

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
      upstreams: UpstreamSummary[]; endpoints: AuthorizedEndpoint[]
      mockAllowed: boolean; localAllowed: boolean; canManageEndpoints: boolean
    }>('admin/upstreams')
    upstreams.value = res.upstreams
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
  pluginId.value = item?.pluginId === 'mock' ? 'mock' : item?.pluginId === 'generic-rest' ? 'generic-rest' : 'placeholder'
  status.value = item?.status ?? 'enabled'
  syncMinutes.value = String(item?.syncMinutes ?? 15)

  const rc = item?.rest?.config
  restEndpointID.value = item?.rest?.endpointId ?? endpoints.value.find(e => e.status === 'enabled')?.id ?? ''
  restSecret.value = ''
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

async function save() {
  if (busy.value) return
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
      const body: Record<string, unknown> = {
        id: editID.value || undefined,
        version: editVersion.value || undefined,
        name: name.value.trim(),
        pluginId: pluginId.value,
        status: status.value,
        syncMinutes: parseInt(syncMinutes.value, 10) || 15,
      }
      if (pluginId.value === 'generic-rest') {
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
      await api('admin/upstreams', body)
      restSecret.value = ''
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
      notice.value = 'Mock 演练配置与虚拟时钟已更新。'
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
  <header class="page-header">
    <div>
      <h1>上游账号管理</h1>
      <p>管理交付适配器、受控出站端点与无网络演练参数</p>
    </div>
    <div class="action-row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      <PillButton v-if="canManageEndpoints" variant="secondary" icon="monitor" @click="openEndpoint()">新增出站端点</PillButton>
      <PillButton icon="plus" @click="openAccount()">新增上游账号</PillButton>
    </div>
  </header>

  <section class="boundary-card" :class="{ blocked: !mockAllowed }" aria-label="环境与受限出站边界">
    <div class="boundary-head">
      <div class="boundary-title"><Icon name="monitor" module /><h2>环境与受限出站边界</h2></div>
      <StatusBadge :status="mockAllowed ? 'checking' : 'terminated'" :label="mockAllowed ? '演示环境 · 允许 Mock' : '正式环境 · 禁止 Mock'" />
    </div>
    <div v-if="mockAllowed" class="boundary-note ok-note">
      <Icon name="info" :size="18" />
      <p>当前站点为隔离演示环境，支持无网络 Mock 适配器与通用 REST 适配器（可登记受控本地回环测试端点），禁止访问内网或云元数据地址并禁用重定向。</p>
    </div>
    <div v-else role="alert" class="boundary-note danger-note">
      <Icon name="alert" :size="18" />
      <p>正式站严禁启用 Mock 适配器或本地/非 HTTPS 出站目标。通用 REST 仅允许访问经所有者批准的公网 HTTPS 端点，连接阶段校验解析 IP 防御 SSRF 与 DNS 重绑定。</p>
    </div>
  </section>

  <Card v-if="endpoints.length" :entrance="1">
    <template #title><Icon name="sliders" module />已授权出站端点（{{ endpoints.length }}）</template>
    <div class="endpoint-list">
      <div v-for="ep in endpoints" :key="ep.id" class="endpoint-item">
        <div class="stack endpoint-info">
          <strong>{{ ep.name }} <span class="mono secondary">({{ ep.id }})</span></strong>
          <span class="mono small secondary endpoint-url">{{ ep.baseUrl }}</span>
        </div>
        <div class="row wrap">
          <StatusBadge v-if="ep.allowLocal" status="checking" label="受控本地目标" />
          <StatusBadge :status="ep.status === 'enabled' ? 'normal' : 'suspended'" :label="ep.status === 'enabled' ? '已启用' : '已停用'" />
          <PillButton v-if="canManageEndpoints" variant="ghost" size="small" icon="edit" @click="openEndpoint(ep)">编辑</PillButton>
        </div>
      </div>
    </div>
  </Card>

  <p v-if="notice" role="status" class="notice-banner">{{ notice }}</p>

  <Card v-if="failure || !upstreams">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>
  <Card v-else-if="!upstreams.length">
    <LoadState state="empty" title="暂无上游账号" description="新增上游账号后，可在商品管理中为商品绑定映射。" />
  </Card>

  <div v-else class="card-grid">
    <Card v-for="(u, i) in upstreams" :key="u.id" :entrance="i + 1">
      <template #title><Icon name="layers" module />{{ u.name }}</template>
      <template #action>
        <StatusBadge :status="u.status === 'enabled' ? 'normal' : 'suspended'" :label="u.status === 'enabled' ? '已启用' : '已停用'" />
      </template>

      <div class="kv-row small">
        <span class="secondary">适配器类型</span>
        <strong>{{ pluginLabel(u.pluginId) }}</strong>
      </div>
      <div class="kv-row small">
        <span class="secondary">同步周期</span>
        <span>每 {{ u.syncMinutes }} 分钟 · 关联 {{ u.serviceCount }} 台实例</span>
      </div>

      <template v-if="u.capabilities">
        <div class="row wrap small">
          <StatusBadge status="normal" label="开通/续费/终止" />
          <StatusBadge :status="u.capabilities.resume ? 'normal' : 'unpaid'" :label="u.capabilities.resume ? '支持恢复' : '不支持恢复'" />
          <StatusBadge :status="u.capabilities.asyncQuery ? 'normal' : 'unpaid'" :label="u.capabilities.asyncQuery ? '支持对查' : '不支持对查'" />
        </div>
      </template>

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
          <div class="kv-row small"><span class="secondary">持久化状态</span><span>{{ u.mock.instanceCount }} 实例 · {{ u.mock.operationCount }} 操作</span></div>
          <div class="row wrap clock-actions">
            <PillButton variant="secondary" size="small" icon="clock" :disabled="busy" @click="quickAdvance(u, 10)">+10 秒</PillButton>
            <PillButton variant="secondary" size="small" :disabled="busy" @click="quickAdvance(u, 86400)">+1 天</PillButton>
            <PillButton variant="secondary" size="small" :disabled="busy" @click="quickAdvance(u, 30 * 86400)">+30 天</PillButton>
          </div>
        </div>
      </template>

      <template #footer>
        <PillButton variant="secondary" size="small" icon="edit" @click="openAccount(u)">编辑账号</PillButton>
        <PillButton v-if="u.pluginId === 'mock' && mockAllowed" size="small" icon="sliders" @click="openMock(u)">配置演练</PillButton>
      </template>
    </Card>
  </div>

  <Sheet v-model="open" :title="sheetMode === 'endpoint' ? '授权出站端点' : sheetMode === 'account' ? '上游账号' : 'Mock 适配器演练设置'">
    <form class="trade stack" @submit.prevent="save">
      <template v-if="sheetMode === 'endpoint'">
        <div class="form-grid">
          <Field v-model="epID" label="端点标识" required maxlength="64" placeholder="例如 rest-local-1" />
          <Field v-model="epName" label="端点名称" required maxlength="96" placeholder="例如 本地契约测试服务" />
        </div>
        <Field v-model="epBaseURL" label="基础地址" required maxlength="256" placeholder="https://api.example.invalid" />
        <label class="stack field-label">端点状态
          <select v-model="epStatus">
            <option value="enabled">启用</option>
            <option value="disabled">停用</option>
          </select>
        </label>
        <label v-if="localAllowed" class="check-line">
          <input v-model="epAllowLocal" type="checkbox" /><span>受控本地回环测试目标（仅演示环境允许 127.0.0.1 / localhost）</span>
        </label>
        <p v-else class="secondary small">正式环境强制使用公网 HTTPS，已禁用本地回环目标。</p>
        <Reauth />
      </template>

      <template v-else-if="sheetMode === 'account'">
        <div class="form-grid">
          <Field v-model="name" label="账号名称" required maxlength="64" />
          <label class="stack field-label">适配器类型
            <select v-model="pluginId">
              <option value="placeholder">占位账号（无外部调用）</option>
              <option value="generic-rest">通用 REST 适配器（受限出站代理）</option>
              <option v-if="mockAllowed" value="mock">Mock 演示适配器（仅演示环境）</option>
            </select>
          </label>
          <label class="stack field-label">账号状态
            <select v-model="status">
              <option value="enabled">启用</option>
              <option value="disabled">停用</option>
            </select>
          </label>
          <Field v-model="syncMinutes" label="定期同步间隔（分钟，5 至 1440）" inputmode="numeric" required pattern="[0-9]{1,4}" />
        </div>
        <p v-if="!mockAllowed" class="secondary small">正式站仅允许受信任的非演示适配器，已拦截 Mock 选项。</p>

        <template v-if="pluginId === 'generic-rest'">
          <div class="section-divider"><span class="section-label">REST 代理与凭据配置</span></div>
          <label class="stack field-label">已授权出站端点
            <select v-model="restEndpointID" required>
              <option value="">请选择已授权端点</option>
              <option v-for="ep in endpoints.filter(e => e.status === 'enabled')" :key="ep.id" :value="ep.id">
                {{ ep.name }}（{{ ep.baseUrl }}）
              </option>
            </select>
          </label>
          <div class="form-grid">
            <label class="stack field-label">认证方式
              <select v-model="restAuthScheme">
                <option value="bearer">Bearer Token（Authorization 头）</option>
                <option value="header">自定义请求头（如 X-API-Key）</option>
              </select>
            </label>
            <Field v-if="restAuthScheme === 'header'" v-model="restAuthHeader" label="认证请求头名称" maxlength="32" />
          </div>
          <Field v-model="restSecret" label="认证凭据（Vault 加密存储，留空保留现有凭据）" type="password" autocomplete="new-password" maxlength="512" />
          <div class="form-grid">
            <Field v-model="restTimeout" label="单次请求超时（秒，2 至 15）" inputmode="numeric" pattern="[0-9]{1,2}" />
            <label class="stack field-label">区域模式
              <select v-model="restRegionMode">
                <option value="mapped">按产品映射传参（mapped）</option>
                <option value="fixed">固定区域代码（fixed）</option>
              </select>
            </label>
            <Field v-if="restRegionMode === 'fixed'" v-model="restRegionCode" label="固定区域代码" maxlength="32" required />
          </div>
          <Field v-model="restAllowedFields" label="允许转发的选项字段白名单（逗号分隔，留空沿用产品映射）" maxlength="256" placeholder="region, cpu, os" />
          <div class="cycle-grid">
            <Field v-model="restCycleMonth" label="月付远端单位" maxlength="40" />
            <Field v-model="restCycleQuarter" label="季付远端单位" maxlength="40" />
            <Field v-model="restCycleYear" label="年付远端单位" maxlength="40" />
          </div>
          <label class="stack field-label">状态枚举映射白名单（每行 远端状态=规范状态）
            <textarea v-model="restStatusLines" rows="4" />
          </label>
          <label class="check-line"><input v-model="restSupportsResume" type="checkbox" /><span>远端支持恢复操作（Resume）</span></label>
          <label class="check-line"><input v-model="restSupportsLookup" type="checkbox" /><span>远端支持操作对查（GET /operations/{key}）</span></label>
          <Reauth v-if="restSecret.trim().length > 0" />
        </template>
      </template>

      <template v-else>
        <label class="stack field-label">演练行为模式
          <select v-model="mockMode">
            <option v-for="(label, key) in mockModes" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
        <div class="form-grid">
          <Field v-model="delaySeconds" label="延迟完成秒数（delayed 模式）" inputmode="numeric" pattern="[0-9]{1,4}" />
          <Field v-model="advanceSeconds" label="推进虚拟时钟（秒，0 表示不推进）" inputmode="numeric" pattern="[0-9]{1,8}" />
        </div>
        <label class="check-line"><input v-model="supportsResume" type="checkbox" /><span>支持恢复操作（关闭后验证能力不足返回）</span></label>
        <label class="check-line"><input v-model="supportsLookup" type="checkbox" /><span>支持操作对查（关闭后断连直接转人工）</span></label>
        <label class="check-line"><input v-model="unknownStatus" type="checkbox" /><span>同步返回未识别远端状态（验证“待核对”）</span></label>
      </template>

      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div><PillButton type="submit" :loading="busy" :disabled="needsReauth && !session?.account.recent">保存配置</PillButton></div>
    </form>
  </Sheet>
</template>

<style scoped>
.boundary-card {
  display: grid; gap: var(--space-md); min-width: 0;
  padding: var(--card-padding); border-radius: var(--radius-card);
  background: var(--surface); border: var(--line) solid var(--border);
}
.boundary-card.blocked { border-color: color-mix(in srgb, var(--danger) 30%, var(--border)) }
.boundary-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--space-md) }
.boundary-title { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; min-width: 0 }
.boundary-title h2 { font: var(--section-title) }
.boundary-note {
  display: flex; align-items: flex-start; gap: var(--space-sm); min-width: 0;
  padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
}
.boundary-note p { line-height: 1.65; min-width: 0 }
.boundary-note svg { margin-top: 3px }
.ok-note { background: var(--info-soft); color: var(--info) }
.ok-note p { color: var(--text-secondary) }
.danger-note {
  background: var(--danger-soft); color: var(--danger);
  border: var(--line) solid color-mix(in srgb, var(--danger) 26%, transparent);
}

.endpoint-list { display: grid; min-width: 0 }
.endpoint-item {
  display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between;
  gap: var(--space-md); padding-block: var(--space-md); border-top: var(--line) solid var(--divider); min-width: 0;
}
.endpoint-info { gap: 4px; min-width: 0; flex: 1 1 200px }
.endpoint-url { overflow-wrap: anywhere }

.kv-row { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: var(--space-xs) var(--space-md); min-width: 0 }
.kv-row > * { min-width: 0 }
.info-panel { padding: var(--space-md); border-radius: var(--radius-control); background: var(--surface-subtle); border: var(--line) solid var(--border) }
.clock-actions { margin-top: var(--space-xs) }
.wrap { flex-wrap: wrap }

.notice-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--success-soft); color: var(--success);
  border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border)); font: var(--body);
}
.alert-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--danger-soft); color: var(--danger); font: var(--body);
}

.form-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md); min-width: 0 }
@media (min-width: 540px) { .form-grid { grid-template-columns: repeat(2, minmax(0, 1fr)) } }
.field-label { min-width: 0; font: var(--label) }
.section-divider { padding-top: var(--space-sm); border-top: var(--line) solid var(--divider) }
.cycle-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-sm) }
@media (min-width: 480px) { .cycle-grid { grid-template-columns: repeat(3, minmax(0, 1fr)) } }
.check-line {
  display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-sm);
  min-height: var(--touch); font: var(--label); cursor: pointer; min-width: 0;
}
.check-line input { width: 20px; height: 20px; flex: none; accent-color: var(--brand-primary) }
textarea {
  width: 100%; max-width: 100%; min-height: 96px; padding: var(--space-md); color: inherit; background: var(--well);
  border-radius: var(--radius-control); border: var(--line) solid var(--field-edge);
  font: var(--code); resize: vertical;
}
</style>
