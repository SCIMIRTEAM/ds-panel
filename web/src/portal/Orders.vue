<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import Reauth from './Reauth.vue'
import SnapshotInfo from './SnapshotInfo.vue'
import { api, message, session } from './api'
import { deliveryStates, localDate, money, states, type Order, type Wallet } from './commerce'

const props = defineProps<{ admin: boolean }>()
const path = props.admin ? 'admin/orders' : 'orders'
const has = (perm: string) => session.value?.account.permissions.includes(perm)
const canCancel = computed(() => !props.admin || has('orders.cancel'))
const list = ref<Order[]>()
const status = ref('')
const user = ref('')
const orderNo = ref('')
const offset = ref(0)
const current = ref<Order>()
const open = ref(false)
const confirm = ref<'' | 'cancel' | 'balance' | 'refund'>('')
const titles = { cancel: '确认取消订单', balance: '余额支付', refund: '整单冲正' }
const reason = ref('')
const wallet = ref<Wallet>()
const canRefund = computed(() => props.admin && has('refund.review') && current.value?.payState === 'paid')
const badge = (o: Order) => o.payState === 'paid' ? 'normal' : o.payState === 'unpaid' ? 'unpaid' : 'suspended'
const shortage = computed(() => {
  if (!wallet.value || !current.value) return ''
  const delta = BigInt(current.value.amountMinor) - BigInt(wallet.value.availableMinor)
  return delta > 0n ? money(delta.toString(), current.value.currency) : ''
})
const busy = ref(false)
const failure = ref('')
const error = ref('')
const notice = ref('')

function detail(item: Order) {
  current.value = item
  error.value = ''
  confirm.value = ''
  reason.value = ''
  wallet.value = undefined
  open.value = true
}
async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  const q = new URLSearchParams({ status: status.value, offset: String(start) })
  if (user.value) q.set('user', user.value.trim())
  if (orderNo.value) q.set('orderNo', orderNo.value.trim())
  try {
    list.value = (await api<{ orders: Order[] }>(path + '?' + q)).orders
    offset.value = start
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}
async function checkBalance() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    wallet.value = (await api<{ wallet: Wallet }>('me/wallet')).wallet
    confirm.value = 'balance'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
async function change(action: 'cancel' | 'pay' | 'balance' | 'refund') {
  const o = current.value
  if (!o || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const body = { id: o.id, version: o.version, ...(action === 'refund' ? { reason: reason.value } : {}) }
    await api(path + '/' + action, body, action + '-' + o.id + '-' + o.version)
    open.value = false
    notice.value = action === 'refund' ? '整单冲正已入账' : action === 'cancel' ? '订单已取消' : '余额支付成功'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load(offset.value)
}
onMounted(async () => {
  await load()
  if (!props.admin && location.hash) {
    const order = list.value?.find(o => o.id === location.hash.slice(1))
    if (order) detail(order)
    history.replaceState(null, '', location.pathname)
  }
})
</script>

<template>
  <div class="row spread">
    <h1>{{ admin ? '订单管理' : '我的订单' }}</h1>
    <PillButton variant="ghost" icon="refresh" :disabled="busy" @click="load(offset)">刷新订单</PillButton>
  </div>
  <form class="order-filters" @submit.prevent="load()">
    <Field v-if="admin" v-model="orderNo" label="订单号" />
    <Field v-if="admin && has('orders.read')" v-model="user" label="用户编号" />
    <label class="stack">订单状态
      <select v-model="status">
        <option value="">全部状态</option>
        <option v-for="(label, key) in states" :key="key" :value="key">{{ label }}</option>
      </select>
    </label>
    <PillButton type="submit" variant="secondary" :disabled="busy">筛选订单</PillButton>
  </form>
  <p v-if="notice" role="status">{{ notice }}</p>
  <Card v-if="failure || !list">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load()" />
  </Card>
  <Card v-else-if="!list.length">
    <LoadState state="empty" title="暂无匹配订单" :description="admin ? '请检查筛选条件。' : '可以调整筛选条件，或前往商城选择商品。'" />
  </Card>
  <div v-else class="commerce-grid">
    <Card v-for="(o, i) in list" :key="o.id" :entrance="i">
      <template #title><Icon name="order" module />{{ o.name }}</template>
      <template #action><StatusBadge :status="badge(o)" :label="states[o.payState]" /></template>
      <span class="mono">{{ o.orderNo }}</span>
      <p v-if="admin && o.userId" class="mono secondary">用户 {{ o.userId }}</p>
      <p class="small secondary">{{ localDate(o.createdAt) }}</p>
      <template #footer>
        <PillButton variant="secondary" icon="right" @click="detail(o)">查看详情</PillButton>
        <span class="amount">{{ money(o.amountMinor, o.currency) }}</span>
      </template>
    </Card>
  </div>
  <div v-if="offset || list?.length === 30" class="row spread">
    <PillButton variant="secondary" :disabled="!offset || busy" @click="load(offset - 30)">上一页</PillButton>
    <PillButton variant="secondary" :disabled="list?.length !== 30 || busy" @click="load(offset + 30)">下一页</PillButton>
  </div>
  <Sheet v-model="open" :title="confirm ? titles[confirm] : '订单详情'">
    <div v-if="current" class="trade stack">
      <StatusBadge :status="badge(current)" :label="states[current.payState]" />
      <p class="mono">{{ current.orderNo }}</p>
      <SnapshotInfo v-if="current.snapshot" :item="current.snapshot" />
      <p v-else>{{ current.name }} · {{ money(current.amountMinor, current.currency) }}</p>
      <p v-if="current.payState === 'unpaid'" class="secondary">支付截止 {{ localDate(current.expiresAt) }} · {{ session?.timezone }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-if="current.payState === 'paid' && current.kind !== 'topup'" class="secondary">
        已付款 · {{ deliveryStates[current.deliveryState] ?? current.deliveryState }}
      </p>
      <template v-if="confirm === 'balance' && wallet">
        <div class="row spread"><span>可用余额</span><span class="amount">{{ money(wallet.availableMinor, wallet.currency) }}</span></div>
        <p v-if="wallet.frozen" role="alert">对账发现差异，资金操作已暂停。</p>
        <p v-else-if="shortage" role="alert">余额不足，还差 {{ shortage }}</p>
        <PillButton :disabled="wallet.frozen || !!shortage" :loading="busy" @click="change('balance')">确认余额支付</PillButton>
        <PillButton variant="secondary" :disabled="busy" @click="confirm = ''">返回详情</PillButton>
      </template>
      <template v-else-if="confirm === 'refund'">
        <p>{{ current.kind === 'topup' ? '将从用户钱包扣回全部充值金额。可用余额不足时无法冲正。' : '全部实付金额将退回原用户钱包，订单将停止等待交付。' }}</p>
        <p>用户编号 {{ current.userId }}</p>
        <label class="stack">冲正原因
          <select v-model="reason">
            <option value="">请选择</option>
            <option value="undelivered">确认未交付</option><option value="duplicate">重复交易</option>
            <option value="customer_request">用户申请</option><option value="reconciliation">对账核实</option>
          </select>
        </label>
        <Reauth />
        <PillButton variant="danger" :loading="busy" :disabled="!reason || !session?.account.recent" @click="change('refund')">确认整单冲正</PillButton>
        <PillButton variant="secondary" :disabled="busy" @click="confirm = ''">返回详情</PillButton>
      </template>
      <template v-else-if="confirm === 'cancel'">
        <p>取消后此订单无法恢复，重新购买时需要获取新报价。</p>
        <PillButton variant="danger" :loading="busy" @click="change('cancel')">确认取消</PillButton>
        <PillButton variant="secondary" :disabled="busy" @click="confirm = ''">保留订单</PillButton>
      </template>
      <template v-else-if="current.payState === 'unpaid'">
        <PillButton v-if="!admin && current.kind !== 'topup'" :loading="busy" @click="checkBalance">余额支付</PillButton>
        <PillButton v-if="!admin" variant="secondary" :loading="busy" @click="change('pay')">发起付款</PillButton>
        <PillButton v-if="canCancel" variant="outline" :disabled="busy" @click="confirm = 'cancel'; error = ''">取消未付订单</PillButton>
      </template>
      <PillButton v-else-if="canRefund" variant="outline" @click="confirm = 'refund'; error = ''">整单冲正</PillButton>
    </div>
  </Sheet>
</template>

<style scoped>
.order-filters { display: flex; flex-wrap: wrap; align-items: end; gap: var(--space-sm) }
.order-filters > :not(button) { flex: 1 1 190px; min-width: 0 }
</style>
