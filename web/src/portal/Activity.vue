<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, date, message } from './api'

const props = defineProps<{ admin?: boolean }>()
type Entry = { actor?: string; target?: string; action: string; outcome: string; requestId: string; occurredAt: string; metadata?: Record<string, unknown> }
const items = ref<Entry[]>([])
const busy = ref(false)
const offset = ref(0)
const error = ref('')
const filters = reactive({ action: '', target: '', request_id: '', outcome: '' })
const labels: Record<string, string> = {
  'session.login': '登录', 'session.reauth': '身份复核', 'session.logout': '退出登录', 'session.revoke': '撤销会话',
  'account.register': '注册账号', 'account.password': '修改密码', 'account.profile': '编辑资料', 'account.theme': '更改外观',
  'mfa.challenge': '发起二步验证', 'mfa.enroll': '开始绑定验证器', 'mfa.activate': '启用多因素认证',
  'mfa.disable': '解绑验证器', 'mfa.regenerate': '更新恢复码', 'mfa.recovery_used': '使用恢复码', 'mfa.verify': '二步验证',
  'admin.roles': '调整角色', 'admin.status': '更改账号状态', 'admin.registration': '更改注册设置',
  'admin.revoke': '撤销全部会话', 'admin.mfa_reset': '重置验证器', 'admin.recover': '签发恢复令牌',
  'account.registration_ignored': '忽略重复注册', 'sessions.read': '查看会话', 'activity.read': '查看活动',
  'shop.read': '查看商品', 'quote.create': '获取报价', 'orders.read': '查看订单', 'order.create': '创建订单',
  'order.cancel': '取消订单', 'order.payment': '发起付款', 'order.balance': '余额支付', 'order.checkout': '渠道支付',
  'order.payments.read': '查看支付记录', 'wallet.read': '查看钱包', 'wallet.topup': '演示充值', 'wallet.topup_order': '创建充值单',
  'services.read': '查看实例', 'service.renew.create': '创建续费订单', 'service.suspend': '暂停实例', 'service.resume': '恢复实例',
  'service.terminate_request': '申请终止实例', 'service.sync': '同步实例', 'payment.demo.simulate': '模拟支付',
  'ticket.create': '提交工单', 'ticket.reply': '回复工单', 'ticket.close': '关闭工单', 'ticket.reopen': '重开工单',
  'ticket.reply_public': '公开回复', 'ticket.note_internal': '添加内部备注', 'ticket.assign': '分派工单', 'ticket.attachment_upload': '上传附件',
  'admin.users.read': '查看用户', 'admin.audit.read': '查看审计日志', 'admin.product.save': '保存商品', 'admin.product.status': '更新商品状态',
  'admin.catalog.pull': '请求拉取商品', 'admin.catalog.sync': '请求同步库存与成本', 'admin.catalog.import': '从上游导入商品',
  'admin.price.append': '添加价格', 'admin.mapping.append': '添加映射', 'admin.upstream.save': '保存上游账号',
  'admin.upstream.mock': '配置上游演练', 'admin.upstream.endpoint.save': '保存上游端点', 'admin.order.cancel': '取消订单',
  'admin.ledger.read': '查看账本', 'admin.jobs.read': '查看后台任务', 'admin.reconcile': '对账', 'admin.refund': '整单冲正',
  'admin.payment.channel.save': '保存支付渠道', 'admin.payment.query': '查询支付', 'admin.payment.refund': '发起退款',
  'admin.refund.query': '查询退款', 'admin.refund.resolve': '处理退款', 'admin.refund.check': '核对退款',
  'admin.operation.lookup': '核对上游操作', 'admin.operation.link': '关联实例', 'admin.operation.close': '操作结案',
  'admin.operation.refund': '未交付退款', 'admin.operation.retry': '重试上游操作', 'admin.service.terminate': '终止实例',
  'admin.plugin.import': '导入插件', 'admin.plugin.grants': '更新插件授权', 'admin.plugin.settings': '保存插件设置',
  'admin.plugin.settings.restore': '恢复插件设置', 'admin.plugin.test': '测试插件', 'admin.plugin.enable': '启用插件',
  'admin.plugin.disable': '停用插件', 'admin.plugin.upgrade': '升级插件', 'admin.plugin.uninstall': '卸载插件',
  'admin.plugin.isolate': '隔离插件', 'admin.plugin.key.add': '添加签名密钥', 'admin.plugin.key.revoke': '撤销签名密钥',
  'admin.plugin.endpoint.save': '保存插件端点', 'admin.plugin.event.replay': '重放插件事件',
  'admin.market.config': '配置市场', 'admin.market.install': '安装扩展', 'admin.market.refresh': '刷新市场', 'admin.market.review': '检查扩展',
  'recovery.complete': '重设密码', 'admin.adjust_check': '校验调账权限', 'site.install': '安装站点',
}
async function load(start = 0) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const query = new URLSearchParams({ ...filters, offset: String(start) })
    const path = props.admin ? 'admin/audit' : 'me/activity'
    items.value = (await api<{ events: Entry[] }>(path + '?' + query)).events
    offset.value = start
  } catch (err) { error.value = message(err) }
  finally { busy.value = false }
}
onMounted(() => load())
</script>

<template>
  <form v-if="admin" class="filter-bar audit-filters" @submit.prevent="load()">
    <Field v-model.trim="filters.target" label="对象 ID" />
    <Field v-model.trim="filters.action" label="操作" placeholder="操作代码" />
    <Field v-model.trim="filters.request_id" label="请求号" />
    <label>结果
      <select v-model="filters.outcome">
        <option value="">全部结果</option><option value="success">成功</option>
        <option value="failure">失败</option><option value="denied">拒绝</option>
      </select>
    </label>
    <PillButton type="submit" variant="secondary" icon="search" :loading="busy">查询审计日志</PillButton>
  </form>
  <Card class="activity-card">
    <template #title><Icon name="activity" module />{{ admin ? '审计日志' : '我的安全活动' }}</template>
    <template #action>
      <div class="row">
        <span class="small secondary">{{ items.length }} 条</span>
        <PillButton variant="ghost" size="small" icon="refresh" :disabled="busy" @click="load(offset)">刷新</PillButton>
      </div>
    </template>
    <LoadState v-if="error" state="error" :title="error" @retry="load(offset)" />
    <LoadState v-else-if="busy && !items.length" state="loading" />
    <LoadState v-else-if="!items.length" state="empty" title="暂无活动记录" />
    <div v-else class="data-table-wrap admin-card-table">
      <table class="data-table activity-table" :class="{ 'admin-activity-table': admin }">
        <thead>
          <tr>
            <th scope="col">操作</th>
            <th scope="col">结果</th>
            <th scope="col">时间</th>
            <th v-if="admin" scope="col">操作者与对象</th>
            <th scope="col">请求号</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(item, i) in items" :key="i">
            <td data-label="操作">
              <div class="cell action-cell">
                <h3 class="action-title">{{ labels[item.action] || labels[item.action.replace(/^admin\./, '')] || '其他操作' }}</h3>
                <details v-if="admin || !labels[item.action]" class="secondary">
                  <summary>操作代码</summary>
                  <code class="mono">{{ item.action }}</code>
                </details>
              </div>
            </td>
            <td data-label="结果">
              <div class="cell badge-cell">
                <StatusBadge :status="item.outcome === 'success' ? 'normal' : 'terminated'"
                  :label="item.outcome === 'success' ? '成功' : item.outcome === 'denied' ? '拒绝' : '失败'" />
              </div>
            </td>
            <td data-label="时间">
              <div class="cell small secondary">{{ date(item.occurredAt) }}</div>
            </td>
            <td v-if="admin" data-label="操作者与对象">
              <div class="cell mono small admin-target">
                <span>操作者 {{ item.actor || '—' }}</span>
                <span class="secondary">对象 {{ item.target }}</span>
                <details v-if="item.metadata && Object.keys(item.metadata).length" class="secondary">
                  <summary>详情</summary>
                  {{ JSON.stringify(item.metadata) }}
                </details>
              </div>
            </td>
            <td data-label="请求号">
              <div class="cell mono small req-id">{{ item.requestId }}</div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="!error && (offset || items.length >= 50)" class="pager">
      <PillButton variant="secondary" :disabled="busy || !offset" @click="load(offset - 50)">上一页</PillButton>
      <span>第 {{ offset / 50 + 1 }} 页</span>
      <PillButton variant="secondary" :disabled="busy || items.length < 50" @click="load(offset + 50)">下一页</PillButton>
    </div>
  </Card>
</template>

<style scoped>
.cell { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-xs); justify-items: start }
.action-title { font: var(--body-strong) }
.activity-table th { white-space: nowrap }
summary { cursor: pointer; font: var(--label); color: var(--link); white-space: nowrap }
@container (width > 1060px) {
  .admin-activity-table { table-layout: fixed }
  .admin-activity-table th:nth-child(1) { width: 9.5rem }
  .admin-activity-table th:nth-child(2) { width: 6.5rem }
  .admin-activity-table th:nth-child(3) { width: 10rem }
  .admin-activity-table th:nth-child(5) { width: 18.25rem }
}
</style>
