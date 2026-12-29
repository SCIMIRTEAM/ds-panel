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
  <div class="row spread">
    <h1>商品管理</h1>
    <div class="row">
      <a v-if="session?.account.permissions.includes('order.summary')" class="orders" href="/admin/orders">
        <Icon name="order" :size="16" />订单管理
      </a>
      <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load">刷新</PillButton>
      <PillButton icon="shop" @click="edit('product')">新增商品</PillButton>
    </div>
  </div>
  <p v-if="notice" role="status">{{ notice }}</p>
  <Card v-if="failure || !catalog">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load" />
  </Card>
  <template v-else>
    <Card>
      <template #title><Icon name="layers" module />上游账号</template>
      <template #action>
        <div class="row">
          <a href="/admin/upstreams">适配器与演练</a>
          <PillButton variant="secondary" @click="edit('account')">新增账号</PillButton>
        </div>
      </template>
      <p class="secondary small">占位账号仅用于保存映射关系；演示环境可在上游管理中配置 Mock 适配器进行闭环演练。</p>
      <div v-for="a in accounts" :key="a.id" class="detail row spread">
        <div class="row">
          <strong>{{ a.name }}</strong>
          <span class="secondary small">{{ a.pluginId === 'mock' ? 'Mock 演示' : '占位' }}</span>
        </div>
        <div class="row">
          <StatusBadge :status="a.status === 'enabled' ? 'normal' : 'suspended'" :label="a.status === 'enabled' ? '已启用' : '已停用'" />
          <PillButton variant="ghost" @click="edit('account', undefined, a)">编辑账号</PillButton>
        </div>
      </div>
    </Card>
    <Card v-if="!catalog.products.length"><LoadState state="empty" title="暂无商品" description="新建草稿，设置商品可选项、价格和映射。" /></Card>
    <div class="pair">
      <Card v-for="(p, i) in catalog.products" :key="p.id" :entrance="i">
        <template #title><Icon name="server" module />{{ p.name }}</template>
        <template #action>
          <StatusBadge :status="p.status === 'published' ? 'normal' : 'suspended'" :label="publications[p.status]" />
        </template>
        <div class="row spread">
          <span class="mono">{{ p.sku }}</span>
          <span class="small secondary">{{ p.purchaseLimit ? '限购 ' + p.purchaseLimit + ' 份' : '不限购' }}</span>
        </div>
        <p v-for="(values, k) in p.optionsSchema" :key="k">{{ k }} · {{ values.join(' / ') }}</p>
        <details class="detail">
          <summary>价格修订（{{ p.prices.length }}）</summary>
          <div v-for="price in p.prices" :key="price.cycle + price.revision" class="stack detail">
            <strong>{{ cycles[price.cycle] }} · 修订 {{ price.revision }}</strong>
            <span class="secondary small">{{ localDate(price.validFrom) }} 生效 · {{ session?.timezone }}</span>
            <div class="row spread"><span>新购</span><span class="amount">{{ money(price.amountMinor, currency) }}</span></div>
            <div class="row spread"><span>续费</span><span class="amount">{{ money(price.renewMinor, currency) }}</span></div>
          </div>
        </details>
        <details class="detail">
          <summary>映射修订（{{ p.mappings?.length ?? 0 }}）</summary>
          <div v-for="m in p.mappings" :key="m.revision" class="stack detail">
            <strong>修订 {{ m.revision }} · {{ accounts.find(a => a.id === m.accountId)?.name }}</strong>
            <span class="mono">{{ m.remoteSku }}</span>
            <span v-for="(to, from) in m.optionMap" :key="from">{{ from }} → {{ to }}</span>
          </div>
        </details>
        <template v-if="p.status !== 'archived'">
          <div class="row">
            <PillButton variant="secondary" @click="edit('product', p)">编辑商品</PillButton>
            <PillButton variant="secondary" @click="edit('price', p)">追加价格</PillButton>
            <PillButton variant="secondary" @click="edit('mapping', p)">追加映射</PillButton>
          </div>
          <div class="row spread">
            <PillButton variant="outline" @click="transition(p, 'archived')">归档</PillButton>
            <PillButton v-if="p.status === 'published'" variant="secondary" @click="transition(p, 'offline')">下架</PillButton>
            <PillButton v-else @click="transition(p, 'published')">上架</PillButton>
          </div>
        </template>
      </Card>
    </div>
  </template>
  <Sheet v-model="open" :title="forms[form]">
    <form class="trade stack" @submit.prevent="save">
      <h3 v-if="selected">{{ selected.name }} · {{ selected.sku }}</h3>
      <template v-if="form === 'product'">
        <Field v-model="name" label="商品名称" required maxlength="96" />
        <Field v-model="sku" label="商品编码 SKU" required pattern="[A-Za-z0-9][A-Za-z0-9._\-]{0,47}" />
        <Field v-model="limit" label="每人限购（0 表示不限）" inputmode="numeric" required pattern="[0-9]{1,7}" />
        <p class="secondary small">同一周期的所有可选配置同价。修改已上架商品的选项会自动下架，请核对映射后重新上架。</p>
        <div v-for="(o, i) in options" :key="i" class="stack">
          <Field v-model="o.key" label="配置名称" required placeholder="例如区域" maxlength="40" />
          <Field v-model="o.values" label="可选值（逗号分隔）" required placeholder="一区，二区" />
          <PillButton variant="ghost" @click="options.splice(i, 1)">移除选项</PillButton>
        </div>
        <PillButton variant="secondary" :disabled="options.length >= 12" @click="options.push({ key: '', values: '' })">添加选项</PillButton>
      </template>
      <template v-else-if="form === 'account' && account">
        <Field v-model="account.name" required maxlength="64" label="账号名称" />
        <label class="stack">账号状态
          <select v-model="account.status"><option value="enabled">启用</option><option value="disabled">停用</option></select>
        </label>
      </template>
      <template v-else-if="form === 'price'">
        <label class="stack">计费周期<select v-model="cycle"><option v-for="(label, value) in cycles" :key="value" :value="value">{{ label }}</option></select></label>
        <p>按 {{ currency }} 最小单位填写非负整数，已有订单金额不变。</p>
        <Field v-model="amount" required inputmode="numeric" maxlength="19" pattern="0|[1-9][0-9]{0,18}" label="新购金额" />
        <Field v-model="renew" required inputmode="numeric" maxlength="19" pattern="0|[1-9][0-9]{0,18}" label="续费金额" />
        <p v-if="amount && renew" class="amount">{{ money(amount, currency) }} / {{ money(renew, currency) }}</p>
        <label class="stack">生效时间（本机时区，留空立即生效）<input v-model="validFrom" type="datetime-local" /></label>
      </template>
      <template v-else-if="form === 'mapping'">
        <label v-if="enabled.length" class="stack">选择上游账号
          <select v-model="accountId" required><option v-for="a in enabled" :key="a.id" :value="a.id">{{ a.name }}</option></select>
        </label>
        <p v-else role="alert">请先新增或启用上游账号。</p>
        <Field v-model="remoteSku" required maxlength="96" label="远端 SKU" />
        <Field v-for="(_, key) in optionMap" :key="key" v-model="optionMap[key]" required maxlength="40" :label="key + '的远端字段'" />
      </template>
      <template v-else-if="form === 'status'">
        <p v-if="status === 'archived'">归档后商品不可再次编辑或上架，历史订单仍会保留。</p>
        <p v-else-if="status === 'offline'">下架后商城将隐藏该商品，未提交的报价会失效。历史订单不受影响。</p>
        <p v-else>确认上架后，所有已登录用户都可以购买该商品。</p>
      </template>
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton :loading="busy" type="submit" :disabled="form === 'mapping' && !accountId"
        :variant="form === 'status' && status === 'archived' ? 'danger' : 'primary'">
        {{ form === 'status' ? '确认' + publications[status].slice(1) : '保存' }}
      </PillButton>
    </form>
  </Sheet>
</template>

<style scoped>
.orders { gap: 6px }
@media (min-width: 768px) { .account .orders { display: none } }
summary { min-height: var(--touch); cursor: pointer; font: var(--button); color: var(--link) }
details .stack { padding-block: var(--space-md) }
input[type=datetime-local] {
  min-height: 46px; width: 100%; padding-inline: var(--space-md); background: var(--well);
  border-radius: var(--radius-control); border: var(--line) solid var(--field-edge);
}
</style>
