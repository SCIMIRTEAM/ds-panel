<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import { api, message, session } from './api'
import { localDate, money, parseAmount, zeroDecimals, type Wallet } from './commerce'

const types = { topup: '演示充值', purchase: '余额支付', renew: '余额续费', reversal: '整单冲正' }
const currency = session.value!.currency
const wallet = ref<Wallet>()
const error = ref('')
const failure = ref('')
const notice = ref('')
const busy = ref(false)
const open = ref(false)
const offset = ref(0)
const value = ref('')
const minor = computed(() => parseAmount(value.value, currency))
let requestKey = ''

async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    wallet.value = (await api<{ wallet: Wallet }>('me/wallet?offset=' + start)).wallet
    offset.value = start
  } catch (err) { failure.value = message(err) }
  finally { busy.value = false }
}
function begin() {
  requestKey = crypto.randomUUID()
  value.value = error.value = notice.value = ''
  open.value = true
}
async function credit() {
  if (busy.value || !minor.value) return
  busy.value = true
  error.value = ''
  try {
    await api('me/wallet/topup', { amountMinor: minor.value }, requestKey)
    open.value = false
    notice.value = '演示充值已入账'
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
  if (!error.value) await load()
}
onMounted(() => load())
</script>

<template>
  <div class="row spread">
    <h1>我的钱包</h1>
    <PillButton variant="ghost" :disabled="busy" icon="refresh" @click="load(offset)">刷新余额</PillButton>
  </div>
  <Card v-if="failure || !wallet">
    <LoadState :state="failure ? 'error' : 'loading'" :title="failure" @retry="load()" />
  </Card>
  <template v-else>
    <Card paper :entrance="0">
      <div class="row spread"><h2>可用余额</h2><span>{{ currency }}</span></div>
      <strong class="amount kpi">{{ money(wallet.availableMinor, currency) }}</strong>
      <div class="row spread"><span>余额</span><span class="amount">{{ money(wallet.balanceMinor, currency) }}</span></div>
      <div class="row spread"><span>冻结金额</span><span class="amount">{{ money(wallet.heldMinor, currency) }}</span></div>
    </Card>
    <p v-if="wallet.frozen" role="alert">对账发现差异，资金操作已暂停。请联系站点管理员。</p>
    <p v-if="notice" role="status">{{ notice }}</p>
    <div class="row spread">
      <a href="/orders">查看我的订单</a>
      <PillButton v-if="session?.demoTopUp" :disabled="busy || wallet.frozen" icon="layers" @click="begin">演示充值</PillButton>
    </div>
    <Card :entrance="1">
      <template #title><Icon module name="order" />余额流水</template>
      <LoadState v-if="!wallet.entries.length" state="empty" title="暂无流水" description="本人的充值、支付和冲正记录会显示在这里。" />
      <article v-for="e in wallet.entries" :key="e.id" class="detail stack">
        <div class="row spread">
          <h3>{{ types[e.kind] }}</h3>
          <span class="amount" :class="{ credit: !e.deltaMinor.startsWith('-') }">{{ money(e.deltaMinor, currency) }}</span>
        </div>
        <span class="mono">{{ e.orderNo }}</span>
        <div class="row spread secondary small"><span>{{ localDate(e.postedAt) }} · {{ session?.timezone }}</span>
          <details><summary>流水编号</summary><span class="mono">{{ e.id }}</span></details>
        </div>
      </article>
      <div v-if="offset || wallet.entries.length === 30" class="row spread">
        <PillButton variant="secondary" :disabled="busy || !offset" @click="load(offset - 30)">上一页</PillButton>
        <PillButton variant="secondary" :disabled="busy || wallet.entries.length !== 30" @click="load(offset + 30)">下一页</PillButton>
      </div>
    </Card>
  </template>
  <Sheet v-model="open" title="演示充值">
    <form class="trade stack" @submit.prevent="credit">
      <p>仅用于演示站点，不会产生实际收款。</p>
      <Field v-model="value" :label="'充值金额（' + currency + '）'" inputmode="decimal" maxlength="22" required
        :disabled="busy" :error="value && !minor ? (zeroDecimals(currency) ? '请输入正整数' : '请输入正数，最多两位小数') : ''" />
      <div class="row spread"><span>入账金额</span><span class="amount">{{ minor ? money(minor, currency) : '—' }}</span></div>
      <p v-if="error" role="alert">{{ error }}</p>
      <PillButton type="submit" :loading="busy" :disabled="!minor">确认充值</PillButton>
    </form>
  </Sheet>
</template>

<style scoped>
.credit { color: var(--success) }
summary { cursor: pointer; min-height: var(--touch); line-height: var(--touch) }
.paper .kpi { font-size: 1.8rem; line-height: 1.25 }
</style>
