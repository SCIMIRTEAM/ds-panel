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
import { api, message, session } from '../portal/api'
import { adminHref } from '../shared/adminPath'
import { adapterNames, amountText, currencyUnit, cycles, inventory, specs, localDate, money, publications, type Catalog, type Product, type Upstream } from '../portal/commerce'

const catalog = ref<Catalog>()
const accounts = computed(() => catalog.value?.accounts ?? [])
const enabled = computed(() => accounts.value.filter(a => a.status === 'enabled'))
const selected = ref<Product>()
const currency = session.value!.currency
const failure = ref('')
const error = ref('')
const notice = ref('')
const importer = ref<InstanceType<typeof CatalogImport>>()
function imported(text: string) {
  notice.value = text
  void load()
}
const open = ref(false)
const busy = ref(false)
const forms = { product: '商品资料', price: '追加价格', account: '上游账号', mapping: '追加映射', status: '变更商品状态' }
const form = ref<keyof typeof forms>('product')
const status = ref<Product['status']>('published')
const name = ref('')
const sku = ref('')
const limit = ref('0')
const options = ref<{ key: string; values: string }[]>([])
const cycle = ref<keyof typeof cycles>('month')
const amount = ref('')
const renew = ref('')
const validFrom = ref('')
const account = ref<Upstream>()
const accountId = ref('')
const remoteSku = ref('')
const optionMap = ref<Record<string, string>>({})

async function fetchCatalog() {
  failure.value = ''
  try { catalog.value = (await api<{ catalog: Catalog }>('admin/products')).catalog }
  catch (err) { failure.value = message(err) }
}
async function load() {
  if (busy.value) return
  busy.value = true
  try { await fetchCatalog() }
  finally { busy.value = false }
}
function edit(view: keyof typeof forms, product?: Product, upstream?: Upstream) {
  if (busy.value) return
  selected.value = product
  form.value = view
  const previous = product?.mappings?.[0]
  sku.value = product?.sku ?? ''
  name.value = product?.name ?? ''
  limit.value = String(product?.purchaseLimit ?? 0)
  options.value = Object.entries(product?.optionsSchema ?? {}).map(([key, values]) => ({ key, values: values.join('，') }))
  amount.value = renew.value = validFrom.value = ''
  cycle.value = 'month'
  account.value = upstream ? { ...upstream } : { name: '', status: 'enabled', version: 0, id: '' }
  accountId.value = enabled.value.find(a => a.id === previous?.accountId)?.id ?? enabled.value[0]?.id ?? ''
  remoteSku.value = previous?.remoteSku ?? ''
  optionMap.value = Object.fromEntries(options.value.map(({ key }) => [key, previous?.optionMap[key] ?? key]))
  error.value = notice.value = ''
  open.value = true
}
function transition(p: Product, next: Product['status']) {
  status.value = next
  edit('status', p)
}
async function save() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  const p = selected.value
  try {
    let nextNotice = ''
    switch (form.value) {
      case 'product': {
        const schema = Object.fromEntries(options.value.map(o => [o.key.trim(), o.values.split(/[,，]/).map(v => v.trim())]))
        if (Object.keys(schema).length !== options.value.length) {
          error.value = '配置名称不能重复。'
          return
        }
        await api('admin/products', { id: p?.id, version: p?.version, name: name.value, sku: sku.value,
          purchaseLimit: parseInt(limit.value, 10), optionsSchema: schema })
        nextNotice = p ? '商品资料已更新' : '草稿已保存'
        break
      }
      case 'account':
        await api('admin/upstreams', account.value)
        nextNotice = '上游账号已保存'
        break
      case 'price':
        await api('admin/prices', { productId: p!.id, cycle: cycle.value, currency, amountMinor: amount.value,
          renewMinor: renew.value, validFrom: validFrom.value ? new Date(validFrom.value).toISOString() : undefined })
        nextNotice = '价格已更新'
        break
      case 'mapping':
        await api('admin/mappings', { productId: p!.id, accountId: accountId.value, remoteSku: remoteSku.value, optionMap: optionMap.value })
        nextNotice = '映射已更新'
        break
      case 'status':
        await api('admin/products/status', { id: p!.id, version: p!.version, status: status.value })
        nextNotice = '商品' + publications[status.value]
    }
    await fetchCatalog()
    open.value = false
    notice.value = nextNotice
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
onMounted(load)
</script>

<template>
  <PageHeader title="商品管理" subtitle="管理商品、价格与上游映射">
    <template #actions>
      <a v-if="session?.account.permissions.includes('order.summary')" class="pill-link" :href="adminHref('/orders')">
        <Icon name="order" :size="16" />订单管理
      </a>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      <PillButton icon="upstream" variant="secondary" :disabled="busy" @click="importer?.show()">从上游导入</PillButton>
      <PillButton icon="plus" :disabled="busy" @click="edit('product')">新增商品</PillButton>
    </template>
  </PageHeader>

  <p v-if="notice" role="status" class="notice small">{{ notice }}</p>

  <Card v-if="failure || !catalog">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>

  <template v-else>
    <Card :entrance="0">
      <template #title>
        <Icon name="layers" module />上游账号
        <HintIcon label="上游账号说明" text="占位账号仅保存商品映射，演示站可在上游管理中配置模拟交付。" />
      </template>
      <template #action>
        <div class="action-row">
          <a class="pill-link" :href="adminHref('/upstreams')">上游管理</a>
          <PillButton variant="secondary" icon="plus" :disabled="busy" @click="edit('account')">新增账号</PillButton>
        </div>
      </template>
      <div v-if="accounts.length" class="account-list">
        <div v-for="a in accounts" :key="a.id" class="account-item">
          <div class="row">
            <strong>{{ a.name }}</strong>
            <StatusBadge status="checking" icon="layers" :label="adapterNames[a.pluginId ?? ''] || '上游插件'" />
          </div>
          <div class="row">
            <StatusBadge :status="a.status === 'enabled' ? 'normal' : 'suspended'" :label="a.status === 'enabled' ? '已启用' : '已停用'" />
            <PillButton v-if="a.status === 'enabled'" variant="secondary" size="small" :disabled="busy" @click="importer?.show(a.id)">拉取商品</PillButton>
            <a v-if="a.pluginId && a.pluginId !== 'placeholder'" :href="adminHref('/upstreams')">编辑账号</a>
            <PillButton v-else variant="ghost" size="small" icon="edit" :disabled="busy" @click="edit('account', undefined, a)">编辑账号</PillButton>
          </div>
        </div>
      </div>
      <LoadState v-else state="empty" title="暂无上游账号" />
    </Card>

    <Card v-if="!catalog.products.length"><LoadState state="empty" title="暂无商品" /></Card>

    <div v-else class="card-grid">
      <Card v-for="(p, i) in catalog.products" :key="p.id" class="product-card" :entrance="i">
        <template #title><Icon name="package" module />{{ p.name }}</template>
        <template #action>
          <StatusBadge :status="p.status === 'published' ? 'normal' : 'suspended'" :label="publications[p.status]" />
        </template>

        <div class="stack">
          <div class="row spread">
            <span class="mono sku-code">{{ p.sku }}</span>
            <span class="small secondary">{{ p.purchaseLimit ? '限购 ' + p.purchaseLimit + ' 份' : '不限购' }}</span>
          </div>

          <div v-if="p.source" class="stack">
            <div class="row">
              <strong v-if="p.group">{{ p.group }}</strong>
              <span class="option-tag">{{ inventory(p.source) }}</span>
              <StatusBadge v-if="p.costChanged" status="checking" label="成本已变化" />
            </div>
            <span class="small secondary">{{ specs(p.source) }}</span>
            <span v-if="p.source.systems?.length" class="small secondary">系统 · {{ p.source.systems.join('、') }}</span>
            <div class="row">
              <span v-for="(cost, c) in p.source.costs" :key="c" class="small">{{ cycles[c] }}成本 {{ amountText(cost!, currency) + currencyUnit(currency) }}</span>
              <HintIcon v-if="p.source.description" label="上游说明" :text="p.source.description" />
            </div>
          </div>
          <div v-if="Object.keys(p.optionsSchema).length" class="row">
            <span v-for="(values, k) in p.optionsSchema" :key="k" class="option-tag">{{ k }} · {{ values.join(' / ') }}</span>
          </div>

          <details class="spec-details">
            <summary>价格修订（{{ p.prices.length }}）</summary>
            <div class="revision-list">
              <div v-for="price in p.prices" :key="price.cycle + price.revision" class="revision-box stack">
                <strong>{{ cycles[price.cycle] }} · 修订 {{ price.revision }}</strong>
                <span class="secondary small">{{ localDate(price.validFrom) }} 生效 · {{ session?.timezone }}</span>
                <div class="kv-row"><span>新购</span><span class="amount">{{ money(price.amountMinor, currency) }}</span></div>
                <div class="kv-row"><span>续费</span><span class="amount">{{ money(price.renewMinor, currency) }}</span></div>
              </div>
            </div>
          </details>

          <details class="spec-details">
            <summary>映射修订（{{ p.mappings?.length ?? 0 }}）</summary>
            <div class="revision-list">
              <div v-for="m in p.mappings" :key="m.revision" class="revision-box stack">
                <strong>修订 {{ m.revision }} · {{ accounts.find(a => a.id === m.accountId)?.name }}</strong>
                <span class="mono">{{ m.remoteSku }}</span>
                <span v-for="(to, from) in m.optionMap" :key="from" class="small secondary">{{ from }} → {{ to }}</span>
              </div>
            </div>
          </details>
        </div>

        <template v-if="p.status !== 'archived'" #footer>
          <div class="action-row">
            <PillButton variant="secondary" size="small" icon="edit" :disabled="busy" @click="edit('product', p)">编辑商品</PillButton>
            <PillButton variant="secondary" size="small" icon="receipt" :disabled="busy" @click="edit('price', p)">追加价格</PillButton>
            <PillButton variant="secondary" size="small" icon="upstream" :disabled="busy" @click="edit('mapping', p)">追加映射</PillButton>
            <PillButton variant="ghost" size="small" :disabled="busy" @click="transition(p, 'archived')">归档</PillButton>
            <PillButton v-if="p.status === 'published'" variant="secondary" size="small" :disabled="busy" @click="transition(p, 'offline')">下架</PillButton>
            <PillButton v-else size="small" icon="check" :disabled="busy" @click="transition(p, 'published')">上架</PillButton>
          </div>
        </template>
      </Card>
    </div>
  </template>

  <CatalogImport ref="importer" :accounts="accounts" @changed="imported" />
  <Sheet v-model="open" :title="forms[form]">
    <form class="trade stack" @submit.prevent="save">
      <h3 v-if="selected" class="selected-ref">{{ selected.name }} · {{ selected.sku }}</h3>

      <template v-if="form === 'product'">
        <div class="form-grid">
          <Field v-model="name" label="商品名称" required maxlength="96" />
          <Field v-model="sku" label="商品编码 SKU" required pattern="[A-Za-z0-9][A-Za-z0-9._\-]{0,47}" />
          <Field v-model="limit" label="每人限购（0 不限）" inputmode="numeric" required pattern="[0-9]{1,7}" />
        </div>
        <div class="row">
          <h3>可选配置</h3>
          <HintIcon label="配置说明" text="同一计费周期内，各配置价格相同。" />
        </div>
        <p v-if="selected?.status === 'published'" role="alert" class="alert-banner">修改配置会自动下架商品，请核对映射后重新上架。</p>
        <div v-for="(o, i) in options" :key="i" class="option-editor">
          <div class="form-grid">
            <Field v-model="o.key" label="配置名称" required placeholder="例如区域" maxlength="40" />
            <Field v-model="o.values" label="可选值（逗号分隔）" required placeholder="一区，二区" />
          </div>
          <div class="form-actions"><PillButton variant="ghost" icon="trash" @click="options.splice(i, 1)">移除选项</PillButton></div>
        </div>
        <div class="form-actions"><PillButton variant="secondary" icon="plus" :disabled="options.length >= 12" @click="options.push({ key: '', values: '' })">添加选项</PillButton></div>
      </template>

      <template v-else-if="form === 'account' && account">
        <div class="form-grid">
          <Field v-model="account.name" required maxlength="64" label="账号名称" />
          <label>账号状态
            <select v-model="account.status"><option value="enabled">启用</option><option value="disabled">停用</option></select>
          </label>
        </div>
      </template>

      <template v-else-if="form === 'price'">
        <div class="form-grid">
          <label>计费周期<select v-model="cycle"><option v-for="(label, value) in cycles" :key="value" :value="value">{{ label }}</option></select></label>
          <label>生效时间（本机时区）<input v-model="validFrom" type="datetime-local" /></label>
          <Field v-model="amount" required inputmode="numeric" maxlength="19" pattern="0|[1-9][0-9]{0,18}" label="新购金额" />
          <Field v-model="renew" required inputmode="numeric" maxlength="19" pattern="0|[1-9][0-9]{0,18}" label="续费金额" />
        </div>
        <div class="row form-help">
          按 {{ currency }} 最小单位填写
          <HintIcon label="价格说明" text="填写非负整数，时间留空则立即生效，已有订单金额不变。" />
        </div>
        <p v-if="amount && renew" class="price-preview">{{ money(amount, currency) }} / {{ money(renew, currency) }}</p>
      </template>

      <template v-else-if="form === 'mapping'">
        <div class="form-grid">
          <label v-if="enabled.length" class="full">上游账号
            <select v-model="accountId" required><option v-for="a in enabled" :key="a.id" :value="a.id">{{ a.name }}</option></select>
          </label>
          <p v-else role="alert" class="alert-banner full">请先新增或启用上游账号。</p>
          <Field v-model="remoteSku" required maxlength="96" label="远端 SKU" />
          <Field v-for="(_, key) in optionMap" :key="key" v-model="optionMap[key]" required maxlength="40" :label="key + '的远端字段'" />
        </div>
      </template>

      <template v-else-if="form === 'status'">
        <p v-if="status === 'archived'" role="alert" class="alert-banner">归档后无法再编辑或上架，历史订单保留。</p>
        <p v-else-if="status === 'offline'" role="alert" class="alert-banner">下架后商品将隐藏，未提交的报价会失效。</p>
        <p v-else>上架后所有登录用户均可购买。</p>
      </template>

      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div class="form-actions">
        <PillButton :loading="busy" type="submit" :disabled="form === 'mapping' && !accountId"
          :variant="form === 'status' && status === 'archived' ? 'danger' : 'primary'">
          {{ form === 'status' ? '确认' + publications[status].slice(1) : '保存' }}
        </PillButton>
      </div>
    </form>
  </Sheet>
</template>

<style scoped>
.pill-link {
  display: inline-flex; align-items: center; justify-content: center; gap: var(--space-sm);
  min-height: var(--control-height); max-width: 100%; padding-inline: 18px;
  border: var(--line) solid var(--border); border-radius: var(--radius-pill);
  background: var(--surface); color: var(--link); font: var(--button);
  text-decoration: none; transition: background-color var(--selection) ease, border-color var(--selection) ease;
}
.pill-link:hover { background: var(--brand-soft); border-color: var(--border-hover); text-decoration: none }

.notice { color: var(--success) }
.alert-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--danger-soft); color: var(--danger);
  border: var(--line) solid color-mix(in srgb, var(--danger) 24%, var(--border)); font: var(--body);
}

.account-list { display: grid; min-width: 0 }
.account-item {
  display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between;
  gap: var(--space-md); padding-block: var(--space-md); min-width: 0;
  border-top: var(--line) solid var(--divider);
}

.sku-code {
  font: var(--code); background: var(--surface-subtle); color: var(--text-primary);
  padding: 5px 10px; border-radius: var(--radius-small); overflow-wrap: anywhere;
}
.option-tag {
  font: var(--body-small); color: var(--text-secondary);
  background: var(--surface-subtle); padding: 4px 10px; border-radius: var(--radius-pill);
}
.spec-details { border-top: var(--line) solid var(--divider); padding-top: var(--space-sm); min-width: 0 }
summary { min-height: var(--touch); cursor: pointer; font: var(--button); color: var(--link); display: flex; align-items: center }
.revision-list { display: grid; gap: var(--space-sm); padding-bottom: var(--space-sm) }
.revision-box { padding: var(--space-md); border-radius: var(--radius-control); background: var(--surface-subtle); border: var(--line) solid var(--border) }
.kv-row { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: var(--space-sm); font: var(--body-small) }
.kv-row .amount { font-size: .95rem }

.product-card:has(> footer) { grid-template-rows: auto 1fr auto }
.selected-ref { margin: 0; padding: var(--space-sm) var(--space-md); background: var(--surface-subtle); border-radius: var(--radius-control) }
.option-editor {
  display: grid; gap: var(--space-sm); min-width: 0;
  padding: var(--space-md); border: var(--line) solid var(--border); border-radius: var(--radius-control);
}
.price-preview { margin: 0; font: var(--value); color: var(--link) }
</style>
