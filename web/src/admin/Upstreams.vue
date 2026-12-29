<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message } from '../portal/api'
import { localDate, mockModes, type UpstreamSummary } from '../portal/commerce'

const upstreams = ref<UpstreamSummary[]>()
const mockAllowed = ref(false)
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

const open = ref(false)
const sheetMode = ref<'account' | 'mock'>('account')
const editID = ref('')
const editVersion = ref(0)
const name = ref('')
const pluginId = ref<'placeholder' | 'mock'>('placeholder')
const status = ref<'enabled' | 'disabled'>('enabled')
const syncMinutes = ref('15')

const mockTarget = ref<UpstreamSummary>()
const mockMode = ref<keyof typeof mockModes>('immediate')
const delaySeconds = ref('5')
const supportsResume = ref(true)
const supportsLookup = ref(true)
const unknownStatus = ref(false)
const advanceSeconds = ref('0')

async function load() {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    const res = await api<{ upstreams: UpstreamSummary[]; mockAllowed: boolean }>('admin/upstreams')
    upstreams.value = res.upstreams
    mockAllowed.value = res.mockAllowed
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}

function openAccount(item?: UpstreamSummary) {
  sheetMode.value = 'account'
  editID.value = item?.id ?? ''
  editVersion.value = item?.version ?? 0
  name.value = item?.name ?? ''
  pluginId.value = (item?.pluginId === 'mock' ? 'mock' : 'placeholder')
  status.value = item?.status ?? 'enabled'
  syncMinutes.value = String(item?.syncMinutes ?? 15)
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
    if (sheetMode.value === 'account') {
      await api('admin/upstreams', {
        id: editID.value || undefined,
        version: editVersion.value || undefined,
        name: name.value.trim(),
        pluginId: pluginId.value,
        status: status.value,
        syncMinutes: parseInt(syncMinutes.value, 10) || 15,
      })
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
  <div class="row spread">
    <h1>上游账号管理</h1>
    <div class="row">
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      <PillButton icon="layers" @click="openAccount()">新增上游账号</PillButton>
    </div>
  </div>
  <Card :entrance="0">
    <template #title><Icon name="monitor" module />环境与适配器边界</template>
    <template #action>
      <StatusBadge :status="mockAllowed ? 'checking' : 'terminated'" :label="mockAllowed ? '演示环境 · 允许 Mock' : '正式环境 · 禁止 Mock'" />
    </template>
    <p v-if="mockAllowed" class="secondary">
      当前站点为隔离演示环境，可配置无网络的持久化 Mock 适配器，演练立即成功、延迟完成、额度不足、断连对查与乱序同步。
    </p>
    <p v-else role="alert">
      正式站严禁启用 Mock / 演示适配器。即使尝试提交 Mock 配置，服务端与数据库约束层均会明确拒绝。
    </p>
  </Card>
  <p v-if="notice" role="status">{{ notice }}</p>
  <Card v-if="failure || !upstreams">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>
  <Card v-else-if="!upstreams.length">
    <LoadState state="empty" title="暂无上游账号" description="新增上游账号后，可在商品管理中为商品绑定映射。" />
  </Card>
  <div v-else class="pair">
    <Card v-for="(u, i) in upstreams" :key="u.id" :entrance="i + 1">
      <template #title><Icon name="layers" module />{{ u.name }}</template>
      <template #action>
        <StatusBadge :status="u.status === 'enabled' ? 'normal' : 'suspended'" :label="u.status === 'enabled' ? '已启用' : '已停用'" />
      </template>
      <div class="row spread small">
        <span class="secondary">适配器类型</span>
        <strong>{{ u.pluginId === 'mock' ? 'Mock 演示适配器' : '占位账号' }}</strong>
      </div>
      <div class="row spread small">
        <span class="secondary">同步周期</span>
        <span>每 {{ u.syncMinutes }} 分钟 · 关联 {{ u.serviceCount }} 台实例</span>
      </div>
      <template v-if="u.capabilities">
        <div class="row small">
          <StatusBadge status="normal" label="开通/续费/终止" />
          <StatusBadge :status="u.capabilities.resume ? 'normal' : 'unpaid'" :label="u.capabilities.resume ? '支持恢复' : '不支持恢复'" />
          <StatusBadge :status="u.capabilities.asyncQuery ? 'normal' : 'unpaid'" :label="u.capabilities.asyncQuery ? '支持对查' : '不支持对查'" />
        </div>
      </template>
      <template v-if="u.mock">
        <div class="detail stack small">
          <div class="row spread"><span class="secondary">演练模式</span><strong>{{ mockModes[u.mock.mode] }}</strong></div>
          <div class="row spread"><span class="secondary">虚拟时钟</span><span class="mono">{{ localDate(u.mock.virtualNow) }}</span></div>
          <div class="row spread"><span class="secondary">持久化状态</span><span>{{ u.mock.instanceCount }} 实例 · {{ u.mock.operationCount }} 操作</span></div>
          <div class="row">
            <PillButton variant="secondary" size="small" :disabled="busy" @click="quickAdvance(u, 10)">+10 秒</PillButton>
            <PillButton variant="secondary" size="small" :disabled="busy" @click="quickAdvance(u, 86400)">+1 天</PillButton>
            <PillButton variant="secondary" size="small" :disabled="busy" @click="quickAdvance(u, 30 * 86400)">+30 天</PillButton>
          </div>
        </div>
      </template>
      <template #footer>
        <PillButton variant="secondary" @click="openAccount(u)">编辑账号</PillButton>
        <PillButton v-if="u.pluginId === 'mock' && mockAllowed" icon="sliders" @click="openMock(u)">配置演练</PillButton>
      </template>
    </Card>
  </div>

  <Sheet v-model="open" :title="sheetMode === 'account' ? '上游账号' : 'Mock 适配器演练设置'">
    <form class="trade stack" @submit.prevent="save">
      <template v-if="sheetMode === 'account'">
        <Field v-model="name" label="账号名称" required maxlength="64" />
        <label class="stack">适配器类型
          <select v-model="pluginId">
            <option value="placeholder">占位账号（无外部调用）</option>
            <option v-if="mockAllowed" value="mock">Mock 演示适配器（仅演示环境）</option>
          </select>
        </label>
        <p v-if="!mockAllowed" class="secondary small">正式站仅允许受信任的非演示适配器，已拦截 Mock 选项。</p>
        <label class="stack">账号状态
          <select v-model="status">
            <option value="enabled">启用</option>
            <option value="disabled">停用</option>
          </select>
        </label>
        <Field v-model="syncMinutes" label="定期同步间隔（分钟，5 至 1440）" inputmode="numeric" required pattern="[0-9]{1,4}" />
      </template>
      <template v-else>
        <label class="stack">演练行为模式
          <select v-model="mockMode">
            <option v-for="(label, key) in mockModes" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
        <Field v-model="delaySeconds" label="延迟完成秒数（delayed 模式）" inputmode="numeric" pattern="[0-9]{1,4}" />
        <label class="row"><input v-model="supportsResume" type="checkbox" />支持恢复操作（关闭后验证能力不足返回）</label>
        <label class="row"><input v-model="supportsLookup" type="checkbox" />支持操作对查（关闭后断连直接转人工）</label>
        <label class="row"><input v-model="unknownStatus" type="checkbox" />同步返回未识别远端状态（验证“待核对”）</label>
        <Field v-model="advanceSeconds" label="推进虚拟时钟（秒，0 表示不推进）" inputmode="numeric" pattern="[0-9]{1,8}" />
      </template>
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" :loading="busy">保存配置</PillButton>
    </form>
  </Sheet>
</template>

<style scoped>
input[type=checkbox] { width: 20px; height: 20px; accent-color: var(--brand-primary) }
</style>
