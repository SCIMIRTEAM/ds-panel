<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Field from '../ui/Field.vue'
import HintIcon from '../ui/HintIcon.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import Reauth from '../portal/Reauth.vue'
import { api, message, session } from '../portal/api'
import { amountText, currencyUnit, cycles, inventory, localDate, specs, zeroDecimals, type CatalogItem, type Upstream } from '../portal/commerce'

type Cycle = keyof typeof cycles
type RecordEntry = { at: string; scheduled: boolean; success: boolean; checked: number; changed: number; soldOut: number; error?: string }
type Directory = {
  revision: string; fetchedAt?: string; items: CatalogItem[]; imported: Record<string, string>
  groups: string[]; history: RecordEntry[]; lastError?: { message: string }
}
type Row = {
  item: CatalogItem; group: string; checked: boolean; imported: boolean; updateId?: string
  plans: { cycle: Cycle; cost: string; sale: string }[]
}

const props = defineProps<{ accounts: Upstream[] }>()
const emit = defineEmits<{ changed: [notice: string] }>()
const enabled = computed(() => props.accounts.filter(a => a.status === 'enabled'))
const currency = session.value!.currency
const unit = currencyUnit(currency)
const open = ref(false)
const accountId = ref('')
const directory = ref<Directory>()
const rows = ref<Row[]>([])
const busy = ref(false)
const error = ref('')
const notice = ref('')
const query = ref('')
const filter = ref('')
const mode = ref('percent')
const markup = ref('0')
const status = ref('draft')
const update = ref(false)

function decimal(amount: bigint) {
  return amountText(amount.toString(), currency).replaceAll(',', '')
}
function minor(value: string, percent = false) {
  const whole = !percent && zeroDecimals(currency)
  if (!(whole ? /^\d{1,19}$/ : /^\d{1,19}(?:\.\d{1,2})?$/).test(value)) return
  const [integer, fraction = ''] = value.split('.')
  const n = BigInt(whole ? integer : integer + fraction.padEnd(2, '0'))
  return n <= 9223372036854775807n ? n : undefined
}
function suggest(cost: string) {
  const base = BigInt(cost)
  const amount = minor(markup.value, mode.value === 'percent')
  if (amount === undefined) return ''
  return decimal(base + (mode.value === 'percent' ? (base * amount + 5000n) / 10000n : amount))
}
watch([markup, mode], () => {
  for (const row of rows.value) for (const plan of row.plans) plan.sale = suggest(plan.cost)
})
watch(update, allow => {
  if (!allow) for (const r of rows.value) if (r.imported) r.checked = false
})

const groupOf = (item: CatalogItem) => item.group || '未分组'
const groups = computed(() => [...new Set(rows.value.map(r => groupOf(r.item)))])
const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return rows.value.filter(({ item }) => (!filter.value || filter.value === groupOf(item)) &&
    [item.name, groupOf(item), item.description, specs(item), ...(item.systems ?? [])].join(' ').toLowerCase().includes(q))
})
const sections = computed(() => {
  const map = new Map<string, Row[]>()
  for (const row of filtered.value) {
    const group = groupOf(row.item)
    if (!map.has(group)) map.set(group, [])
    map.get(group)!.push(row)
  }
  return [...map]
})
const eligible = (row: Row) => (!row.imported && row.plans.length > 0) || (update.value && !!row.updateId)
const selectable = computed(() => filtered.value.filter(eligible))
const all = computed(() => !!selectable.value.length && selectable.value.every(r => r.checked))
const selected = computed(() => rows.value.filter(r => r.checked && eligible(r)))
function toggleAll() {
  const check = !all.value
  for (const row of selectable.value) row.checked = check
}

async function read() {
  const { directory: d } = await api<{ directory: Directory }>('admin/catalog?accountId=' + encodeURIComponent(accountId.value))
  directory.value = d
  rows.value = d.items.map(item => ({
    item, group: groupOf(item), checked: false, imported: Object.hasOwn(d.imported, item.remoteSku),
    updateId: d.imported[item.remoteSku],
    plans: (Object.keys(cycles) as Cycle[]).filter(c => item.costs[c] !== undefined).map(cycle => {
      const cost = item.costs[cycle]!
      return { cycle, cost, sale: suggest(cost) }
    }),
  }))
}
async function load(action: 'open' | 'pull' | 'sync') {
  if (busy.value || !accountId.value) return
  busy.value = true
  notice.value = error.value = ''
  if (action === 'open') {
    rows.value = []
    directory.value = undefined
  }
  query.value = filter.value = ''
  update.value = false
  try {
    if (action === 'open') await read()
    if (action !== 'open' || !directory.value?.revision) {
      const sync = action === 'sync'
      await api(sync ? 'admin/catalog/sync' : 'admin/catalog/pull', { accountId: accountId.value })
      await read()
      if (sync) {
        notice.value = '库存与成本已同步'
        emit('changed', notice.value)
      }
    }
  } catch (err) {
    error.value = message(err)
    await read().catch(() => {})
  } finally { busy.value = false }
}
function show(id?: string, sync = false) {
  if (busy.value) {
    open.value = true
    return
  }
  accountId.value = id || enabled.value.find(a => a.pluginId !== 'placeholder')?.id || enabled.value[0]?.id || ''
  mode.value = 'percent'
  markup.value = '0'
  status.value = 'draft'
  directory.value = undefined
  rows.value = []
  notice.value = error.value = ''
  open.value = true
  void load(sync ? 'sync' : 'open')
}
defineExpose({ show })

async function submit() {
  if (busy.value || !selected.value.length || !directory.value) return
  const items = []
  for (const r of selected.value) {
    if (r.imported) {
      items.push({ remoteSku: r.item.remoteSku, updateId: r.updateId })
      continue
    }
    const prices: Record<string, string> = {}
    for (const plan of r.plans) {
      const sale = minor(plan.sale)
      if (sale === undefined) {
        error.value = '请核对「' + r.item.name + '」的' + cycles[plan.cycle] + '售价。'
        return
      }
      prices[plan.cycle] = sale.toString()
    }
    items.push({ remoteSku: r.item.remoteSku, group: r.group.trim(), prices })
  }
  busy.value = true
  error.value = ''
  try {
    const { result } = await api<{ result: { created: number; updated: number; skipped: number } }>('admin/catalog/import', {
      accountId: accountId.value, revision: directory.value.revision, status: status.value, items,
    })
    emit('changed', '导入完成，新增 ' + result.created + ' 件，更新 ' + result.updated + ' 件，跳过 ' + result.skipped + ' 件')
    open.value = false
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
</script>

<template>
  <Sheet v-model="open" wide title="从上游导入">
    <div v-if="enabled.length" class="trade stack">
      <div class="controls form-grid">
        <label>上游账号
          <select v-model="accountId" :disabled="busy" @change="load('open')">
            <option v-for="a in enabled" :key="a.id" :value="a.id">{{ a.name }}</option>
          </select>
        </label>
        <div class="row">
          <span v-if="directory?.fetchedAt" class="small secondary">上次拉取 {{ localDate(directory.fetchedAt) }}</span>
          <PillButton variant="secondary" icon="refresh" :loading="busy" @click="load('pull')">{{ directory?.revision ? '重新拉取' : '拉取商品' }}</PillButton>
          <PillButton v-if="directory?.revision" variant="ghost" :disabled="busy" @click="load('sync')">立即同步</PillButton>
        </div>
      </div>
      <p v-if="notice" role="status" class="small">{{ notice }}</p>
      <p v-if="!error && directory?.lastError" role="alert" class="small failure-note">上次拉取失败：{{ directory.lastError.message }}</p>
      <details v-if="directory?.history.length">
        <summary>最近同步（{{ directory.history.length }}）</summary>
        <p v-for="h in directory.history" :key="h.at" class="small secondary">
          {{ localDate(h.at) }} · {{ h.scheduled ? '定时' : '手动' }} ·
          {{ h.success ? '检查 ' + h.checked + ' 件，成本变化 ' + h.changed + ' 件，售罄 ' + h.soldOut + ' 件' : '同步失败' + (h.error ? '：' + h.error : '') }}
        </p>
      </details>
      <template v-if="directory?.revision && rows.length">
        <div class="form-grid">
          <Field v-model="query" icon="search" label="搜索商品" placeholder="名称、分组或配置" />
          <label>上游分组
            <select v-model="filter"><option value="">全部分组</option><option v-for="g in groups" :key="g">{{ g }}</option></select>
          </label>
        </div>
        <div class="pricing form-grid">
          <label>统一加价<select v-model="mode"><option value="percent">百分比</option><option value="fixed">固定金额</option></select></label>
          <Field v-model="markup" inputmode="decimal" :label="mode === 'percent' ? '加价比例（%）' : '加价金额（' + unit + '）'" />
          <label>新商品状态<select v-model="status"><option value="draft">草稿</option><option value="published">直接上架</option></select></label>
        </div>
        <div class="row spread">
          <label class="row"><input type="checkbox" :checked="all" :disabled="!selectable.length" @change="toggleAll" />选择当前结果（{{ filtered.length }}）</label>
          <div class="row">
            <label class="row"><input v-model="update" type="checkbox" />更新价格/资料</label>
            <HintIcon label="导入说明" text="已有商品仅更新上游成本、库存和资料，保留本站售价与状态。新商品的续费价与售价相同，调整统一加价会重算所有新商品售价。本地分组可选已有名称或填写新名称。" />
          </div>
        </div>
        <datalist id="local-groups"><option v-for="name in directory.groups" :key="name" :value="name" /></datalist>
        <p v-if="!filtered.length" class="secondary">没有匹配的商品</p>
        <section v-for="[group, entries] in sections" :key="group">
          <h3>{{ group }} · {{ entries.length }}</h3>
          <article v-for="r in entries" :key="r.item.remoteSku" :class="{ selected: r.checked }">
            <div class="info">
              <label class="row">
                <input v-model="r.checked" type="checkbox" :disabled="!eligible(r)" :aria-label="r.item.name" />
                <strong>{{ r.item.name }}</strong>
                <span v-if="r.imported" class="tag">已导入</span>
                <span class="small">{{ inventory(r.item) }}</span>
              </label>
              <span class="small secondary">{{ specs(r.item) }}</span>
              <span v-if="r.item.systems?.length" class="small secondary">系统 · {{ r.item.systems.join('、') }}</span>
              <HintIcon v-if="r.item.description" :label="r.item.name + '说明'" :text="r.item.description" />
            </div>
            <Field v-if="!r.imported" v-model="r.group" label="本地分组" list="local-groups" maxlength="64" :placeholder="group" />
            <span v-else class="secondary small">{{ r.updateId ? '保留本站设置' : '已归档或映射重复' }}</span>
            <div class="plans">
              <div v-for="plan in r.plans" :key="plan.cycle" class="plan">
                <span class="small">{{ cycles[plan.cycle] }}成本 {{ amountText(plan.cost, currency) }} {{ unit }}</span>
                <Field v-if="!r.imported" v-model="plan.sale" inputmode="decimal" :label="cycles[plan.cycle] + '售价（' + unit + '）'" />
              </div>
            </div>
          </article>
        </section>
        <Reauth v-if="!session?.account.recent" />
      </template>
      <p v-else-if="directory?.revision" class="secondary">暂无上游商品</p>
      <footer>
        <span v-if="error" role="alert" class="small">{{ error }}</span>
        <div v-if="rows.length" class="row spread">
          <strong>已选 {{ selected.length }} 件</strong>
          <PillButton icon="check" :disabled="busy || !selected.length || !session?.account.recent" @click="submit">一键导入</PillButton>
        </div>
      </footer>
    </div>
    <p v-else>请先新增或启用上游账号。</p>
  </Sheet>
</template>

<style scoped>
.controls { align-items: end }
summary, h3, [role=alert], [role=status] { color: var(--link) }
.failure-note { margin: 0 }
summary, label:has(input[type=checkbox]) { cursor: pointer; font: var(--button) }
input[type=checkbox] { width: 19px; height: 19px; accent-color: var(--primary); flex: none }
section, .info, .plans, .plan { display: grid; gap: var(--space-sm); min-width: 0; overflow-wrap: anywhere }
h3 { font: var(--label); margin-block: var(--space-sm) }
article { display: grid; min-width: 0; grid-template-columns: minmax(0, 1fr); gap: var(--space-md);
  border: var(--line) solid var(--border); border-radius: var(--radius-card); padding: var(--space-md) }
article.selected { background: var(--brand-soft); border-color: var(--primary) }
.tag { font: var(--label); border-radius: var(--radius-pill); color: var(--link); background: var(--brand-soft); padding: 3px 9px }
.plan { grid-template-columns: repeat(2, minmax(0, 1fr)); align-items: center }
footer { position: sticky; bottom: 0; z-index: 1; background: var(--surface); padding-block: var(--space-sm); border-top: var(--line) solid var(--divider) }
@media (min-width: 780px) {
  .pricing { grid-template-columns: repeat(3, minmax(0, 1fr)) }
  .controls { grid-template-columns: minmax(0, 1fr) minmax(0, 2fr) }
  section { gap: 0 }
  article { grid-template-columns: 1.2fr .65fr 1.2fr; align-items: center; border-radius: 0; border-width: var(--line) 0 0 }
  article > * { min-width: 0 }
}
</style>
