<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message, session } from '../portal/api'
import { cycles, localDate, money, publications, type Catalog, type Product, type Upstream } from '../portal/commerce'

const catalog = ref<Catalog>()
const accounts = computed(() => catalog.value?.accounts ?? [])
const enabled = computed(() => accounts.value.filter(a => a.status === 'enabled'))
const selected = ref<Product>()
const currency = session.value!.currency
const failure = ref('')
const error = ref('')
const notice = ref('')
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

async function load() {
  failure.value = ''
  try { catalog.value = (await api<{ catalog: Catalog }>('admin/products')).catalog }
  catch (err) { failure.value = message(err) }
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
    switch (form.value) {
      case 'product': {
        const schema = Object.fromEntries(options.value.map(o => [o.key.trim(), o.values.split(/[,，]/).map(v => v.trim())]))
        if (Object.keys(schema).length !== options.value.length) {
          error.value = '配置名称不能重复。'
          return
        }
        await api('admin/products', { id: p?.id, version: p?.version, name: name.value, sku: sku.value,
          purchaseLimit: parseInt(limit.value, 10), optionsSchema: schema })
        notice.value = p ? '商品资料已更新' : '已保存草稿，请追加价格和映射后上架。'
        break
      }
      case 'account':
        await api('admin/upstreams', account.value)
        notice.value = '上游账号已保存'
        break
      case 'price':
        await api('admin/prices', { productId: p!.id, cycle: cycle.value, currency, amountMinor: amount.value,
          renewMinor: renew.value, validFrom: validFrom.value ? new Date(validFrom.value).toISOString() : undefined })
        notice.value = '已追加价格修订'
        break
      case 'mapping':
        await api('admin/mappings', { productId: p!.id, accountId: accountId.value, remoteSku: remoteSku.value, optionMap: optionMap.value })
        notice.value = '已追加映射修订'
        break
      case 'status':
        await api('admin/products/status', { id: p!.id, version: p!.version, status: status.value })
        notice.value = '商品' + publications[status.value]
    }
    open.value = false
    await load()
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
onMounted(load)
</script>

<template>
  <header class="page-header">
    <div>
      <h1>商品管理</h1>
      <p>维护商品草稿、计费价格、上游账号与映射修订</p>
    </div>
    <div class="action-row">
      <a v-if="session?.account.permissions.includes('order.summary')" class="pill-link orders" href="/admin/orders">
        <Icon name="order" :size="16" />订单管理
      </a>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      <PillButton icon="plus" @click="edit('product')">新增商品</PillButton>
    </div>
  </header>

  <p v-if="notice" role="status" class="notice-banner">{{ notice }}</p>

  <Card v-if="failure || !catalog">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>

  <template v-else>
    <Card :entrance="0">
      <template #title><Icon name="layers" module />上游账号</template>
      <template #action>
        <div class="action-row">
          <a class="pill-link subtle-link" href="/admin/upstreams">适配器与演练</a>
          <PillButton variant="secondary" icon="plus" @click="edit('account')">新增账号</PillButton>
        </div>
      </template>
      <p class="secondary small">占位账号仅用于保存映射关系；演示环境可在上游管理中配置 Mock 适配器进行闭环演练。</p>
      <div v-if="accounts.length" class="account-list">
        <div v-for="a in accounts" :key="a.id" class="account-item">
          <div class="account-info">
            <strong>{{ a.name }}</strong>
            <span class="chip">{{ a.pluginId === 'mock' ? 'Mock 演示' : '占位' }}</span>
          </div>
          <div class="row">
            <StatusBadge :status="a.status === 'enabled' ? 'normal' : 'suspended'" :label="a.status === 'enabled' ? '已启用' : '已停用'" />
            <PillButton variant="ghost" size="small" icon="edit" @click="edit('account', undefined, a)">编辑账号</PillButton>
          </div>
        </div>
      </div>
    </Card>

    <Card v-if="!catalog.products.length"><LoadState state="empty" title="暂无商品" description="新建草稿，设置商品可选项、价格和映射。" /></Card>

    <div v-else class="card-grid">
      <Card v-for="(p, i) in catalog.products" :key="p.id" class="product-card" :entrance="i">
        <template #title><Icon name="package" module />{{ p.name }}</template>
        <template #action>
          <StatusBadge :status="p.status === 'published' ? 'normal' : 'suspended'" :label="publications[p.status]" />
        </template>

        <div class="sku-bar">
          <span class="mono sku-code">{{ p.sku }}</span>
          <span class="small secondary">{{ p.purchaseLimit ? '限购 ' + p.purchaseLimit + ' 份' : '不限购' }}</span>
        </div>

        <div v-if="Object.keys(p.optionsSchema).length" class="option-tags">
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

        <template v-if="p.status !== 'archived'" #footer>
          <div class="product-actions">
            <PillButton variant="secondary" size="small" icon="edit" @click="edit('product', p)">编辑商品</PillButton>
            <PillButton variant="secondary" size="small" icon="receipt" @click="edit('price', p)">追加价格</PillButton>
            <PillButton variant="secondary" size="small" icon="upstream" @click="edit('mapping', p)">追加映射</PillButton>
            <PillButton variant="ghost" size="small" @click="transition(p, 'archived')">归档</PillButton>
            <PillButton v-if="p.status === 'published'" variant="secondary" size="small" @click="transition(p, 'offline')">下架</PillButton>
            <PillButton v-else size="small" icon="check" @click="transition(p, 'published')">上架</PillButton>
          </div>
        </template>
      </Card>
    </div>
  </template>

  <Sheet v-model="open" :title="forms[form]">
    <form class="trade stack" @submit.prevent="save">
      <h3 v-if="selected" class="selected-ref">{{ selected.name }} · {{ selected.sku }}</h3>

      <template v-if="form === 'product'">
        <div class="form-grid">
          <Field v-model="name" label="商品名称" required maxlength="96" />
          <Field v-model="sku" label="商品编码 SKU" required pattern="[A-Za-z0-9][A-Za-z0-9._\-]{0,47}" />
          <Field v-model="limit" label="每人限购（0 表示不限）" inputmode="numeric" required pattern="[0-9]{1,7}" />
        </div>
        <p class="secondary small">同一周期的所有可选配置同价。修改已上架商品的选项会自动下架，请核对映射后重新上架。</p>
        <div v-for="(o, i) in options" :key="i" class="option-editor">
          <div class="form-grid">
            <Field v-model="o.key" label="配置名称" required placeholder="例如区域" maxlength="40" />
            <Field v-model="o.values" label="可选值（逗号分隔）" required placeholder="一区，二区" />
          </div>
          <div><PillButton variant="ghost" size="small" icon="trash" @click="options.splice(i, 1)">移除选项</PillButton></div>
        </div>
        <div><PillButton variant="secondary" icon="plus" :disabled="options.length >= 12" @click="options.push({ key: '', values: '' })">添加选项</PillButton></div>
      </template>

      <template v-else-if="form === 'account' && account">
        <div class="form-grid">
          <Field v-model="account.name" required maxlength="64" label="账号名称" />
          <label class="stack field-label">账号状态
            <select v-model="account.status"><option value="enabled">启用</option><option value="disabled">停用</option></select>
          </label>
        </div>
      </template>

      <template v-else-if="form === 'price'">
        <div class="form-grid">
          <label class="stack field-label">计费周期<select v-model="cycle"><option v-for="(label, value) in cycles" :key="value" :value="value">{{ label }}</option></select></label>
          <label class="stack field-label">生效时间（本机时区，留空立即生效）<input v-model="validFrom" type="datetime-local" /></label>
          <Field v-model="amount" required inputmode="numeric" maxlength="19" pattern="0|[1-9][0-9]{0,18}" label="新购金额" />
          <Field v-model="renew" required inputmode="numeric" maxlength="19" pattern="0|[1-9][0-9]{0,18}" label="续费金额" />
        </div>
        <p class="secondary small">按 {{ currency }} 最小单位填写非负整数，已有订单金额不变。</p>
        <p v-if="amount && renew" class="price-preview">{{ money(amount, currency) }} / {{ money(renew, currency) }}</p>
      </template>

      <template v-else-if="form === 'mapping'">
        <label v-if="enabled.length" class="stack field-label">选择上游账号
          <select v-model="accountId" required><option v-for="a in enabled" :key="a.id" :value="a.id">{{ a.name }}</option></select>
        </label>
        <p v-else role="alert" class="alert-banner">请先新增或启用上游账号。</p>
        <div class="form-grid">
          <Field v-model="remoteSku" required maxlength="96" label="远端 SKU" />
          <Field v-for="(_, key) in optionMap" :key="key" v-model="optionMap[key]" required maxlength="40" :label="key + '的远端字段'" />
        </div>
      </template>

      <template v-else-if="form === 'status'">
        <div class="status-note stack">
          <p v-if="status === 'archived'">归档后商品不可再次编辑或上架，历史订单仍会保留。</p>
          <p v-else-if="status === 'offline'">下架后商城将隐藏该商品，未提交的报价会失效。历史订单不受影响。</p>
          <p v-else>确认上架后，所有已登录用户都可以购买该商品。</p>
        </div>
      </template>

      <p v-if="error" role="alert" class="alert-banner">{{ error }}</p>
      <div><PillButton :loading="busy" type="submit" :disabled="form === 'mapping' && !accountId"
        :variant="form === 'status' && status === 'archived' ? 'danger' : 'primary'">
        {{ form === 'status' ? '确认' + publications[status].slice(1) : '保存' }}
      </PillButton></div>
    </form>
  </Sheet>
</template>

<style scoped>
.pill-link {
  display: inline-flex; align-items: center; justify-content: center; gap: 6px;
  min-height: var(--control-height); max-width: 100%; padding: 0 14px;
  border: var(--line) solid var(--border); border-radius: var(--radius-pill);
  background: var(--surface); color: var(--link); font: var(--button);
  text-decoration: none; transition: background-color var(--selection) ease, border-color var(--selection) ease;
}
.pill-link:hover { background: var(--brand-soft); border-color: var(--border-hover); text-decoration: none }
.subtle-link { min-height: 38px; background: var(--surface-subtle); font: var(--label) }

.notice-banner {
  margin: 0; padding: var(--space-md) var(--space-lg); border-radius: var(--radius-control);
  background: var(--success-soft); color: var(--success);
  border: var(--line) solid color-mix(in srgb, var(--success) 24%, var(--border)); font: var(--body);
}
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
.account-info { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-sm); min-width: 0 }

.sku-bar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--space-sm) }
.sku-code {
  font: var(--code); background: var(--surface-subtle); color: var(--text-primary);
  padding: 5px 10px; border-radius: var(--radius-small); overflow-wrap: anywhere;
}
.option-tags { display: flex; flex-wrap: wrap; gap: 6px }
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

.card-grid .product-card { grid-template-rows: auto 1fr auto; align-content: stretch }
.product-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; width: 100%; min-width: 0 }

.form-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-md); min-width: 0 }
@media (min-width: 540px) { .form-grid { grid-template-columns: repeat(2, minmax(0, 1fr)) } }
.field-label { min-width: 0; font: var(--label) }
.selected-ref { margin: 0; padding: var(--space-sm) var(--space-md); background: var(--surface-subtle); border-radius: var(--radius-control) }
.option-editor {
  display: grid; gap: var(--space-sm); min-width: 0;
  padding: var(--space-md); border: var(--line) solid var(--border); border-radius: var(--radius-control);
}
.price-preview { margin: 0; font: var(--value); color: var(--link) }
.status-note { padding: var(--space-lg); border-radius: var(--radius-control); background: var(--surface-subtle) }
.status-note p { line-height: 1.65 }

input[type=datetime-local] {
  min-height: 46px; width: 100%; max-width: 100%; padding-inline: var(--space-md); color: inherit; font: var(--body);
  background: var(--well); border-radius: var(--radius-control); border: var(--line) solid var(--field-edge);
}
</style>
