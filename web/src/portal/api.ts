import { adminPathErrors, getAdminPath, isAdminEntry } from '../shared/adminPath'
import { passwordErrors } from '../ui/password'
import { ref } from 'vue'
import { formatDateTime } from '../site/settings'
import type { Mode } from '../themes/mode'

export type User = {
  id: string; email: string; name: string; mfa: boolean; roles: string[]
}
export type Account = User & { theme?: Mode; permissions: string[]; recent: boolean }
export type State = {
  account: Account; site: string; mode: string; version?: string; demoTopUp: boolean; mockAllowed: boolean
  demoPaymentAllowed: boolean; paymentConfigured: boolean; upstreamConfigured: boolean
  currency: string; timezone: string; registration: boolean; challenge: boolean; csrf: string
}
export const session = ref<State>()
export const roles: Record<string, string> = {
  user: '普通用户', support: '客服', operations: '运营', finance: '财务', admin: '管理员', owner: '站点所有者',
}

const messages: Record<string, string> = {
  invalid_theme: '主题令牌、布局或配色不符合要求，已保留当前外观。',
  theme_area_unsupported: '该主题不支持所选区域，请确认主题适用区域后重试。',
  catalog_invalid: '目录格式或包内清单与签名目录不一致，请核对版本和权限。',
  market_off: '市场已关闭或来源已切换，请刷新。',
  market_unavailable: '市场暂不可达，已保留上次核验的目录。请检查授权端点后重试。',
  release_revoked: '此版本或签名密钥已撤销，无法安装、启用或升级。',
  insufficient_balance: '可用余额不足，请核对钱包流水与冻结金额。',
  ledger_frozen: '对账发现差异，资金操作已暂停。请联系站点管理员。',
  demo_disabled: '本站未开放演示充值。',
  balance_limit: '金额超出账户范围，请核对后重试。',
  invalid_amount: '请输入有效的正数金额。',
  reason_required: '请选择冲正原因。',
  idempotency_required: '缺少有效请求编号，请重新操作。',
  catalog_unsupported: '该上游未提供商品目录接口',
  catalog_stale: '目录已变更，请重新拉取后核对。',
  catalog_busy: '该上游正在拉取，请稍后重试。',
  catalog_failed: '拉取失败，请检查上游配置或稍后重试。',
  invalid_catalog: '请检查商品编码、配置选项、限购数和价格格式。',
  catalog_conflict: '名称或编码重复，或数据已变更。请刷新后核对。',
  price_required: '请先为商品添加已生效的价格。',
  mapping_required: '请先启用上游账号，核对并添加有效映射。',
  product_unavailable: '该商品已下架或上游账号不可用，请返回商城刷新。',
  invalid_options: '可选配置或周期已变更，请刷新后重新选择。',
  quote_expired: '报价已过期，请获取新报价并重新确认。',
  quote_changed: '价格、配置或上游映射已变更，请获取新报价并重新确认。',
  quote_used: '该报价已生成订单，请查看我的订单。',
  idempotency_conflict: '该请求已用于另一笔订单，请核对订单记录。',
  purchase_limit: '已达到该商品的限购数量，请先核对未付订单。',
  invalid_order: '请核对订单号、用户编号或状态。',
  order_conflict: '订单状态已变更或已过期，请刷新后核对。',
  payment_unconfigured: '正式站尚未启用支付渠道，请联系站点管理员配置收款。',
  payment_unavailable: '当前站点尚未开放支付，订单仍为待支付。',
  registration_closed: '站点已关闭注册。',
  ...passwordErrors,
  invalid_input: '请检查填写的内容。',
  invalid_credentials: '验证失败，请核对凭据和动态码。',
  reauth_required: '请先重新验证身份，然后再执行此操作。',
  session_required: '会话已失效，请重新登录。',
  forbidden: '当前账号无权执行此操作。',
  last_owner: '站点必须保留至少一位有效的所有者。',
  backoff: '尝试次数过多，请稍后再试。',
  mock_forbidden: '正式站严禁启用 Mock / 演示适配器。',
  invalid_service: '请核对实例参数、原因或证据填写。',
  invalid_password: '密码需为 7 至 128 位，且不能包含空格。',
  upstream_rejected: '上游未执行本次操作，请核对实例状态后重试。',
  vnc_unavailable: '控制台暂时无法连接，请稍后重试。',
  monitor_unavailable: '监控数据暂时读取失败，请稍后重试。',
  os_unavailable: '系统镜像暂时读取失败，请稍后重试。',
  invalid_monitor: '监控指标或时间范围无效。',
  service_conflict: '实例状态或版本已变更，请刷新后核对。',
  service_terminating: '实例处于终止中或已终止，已阻止新的续费操作。',
  operation_busy: '该实例存在未完成的上游变更，请等待当前操作结束。',
  risk_suspend_locked: '该实例因风控或管理策略暂停，续费不会自动解封，须核验风控解除。',
  reason_mismatch: '恢复原因与暂停原因不匹配，请核对业务原因后重试。',
  overdue_unpaid: '欠费暂停实例需先完成有效续费，方可申请恢复。',
  operation_unsupported: '该上游不支持此操作',
  resume_not_supported: '当前上游适配器不支持恢复操作，不会自动新开实例。',
  confirm_mismatch: '输入的实例编号不匹配，请核对后重新确认。',
  remote_not_found: '远端上游未找到该资源编号，无法直接关联。',
  remote_already_linked: '该上游账号下的远端资源编号已关联至其他实例。',
  retry_not_allowed: '仅在确认上游未执行且订单未退款时，才允许按原操作键重试。',
  refund_not_allowed: '仅在确认未执行且未关联远端资源时，才允许触发整单退款。',
  upstream_disabled: '关联的上游账号未启用或未配置有效适配器。',
  test_key_forbidden: '正式环境严禁注册或使用测试签名密钥。',
  signature_invalid: '插件包签名无效、密钥未受信任、已撤销或发布者不匹配。',
  package_invalid: '插件包结构非法、清单校验未通过或超出安全限制。',
  dependency_error: '插件依赖缺失、版本范围不兼容或存在循环依赖。',
  invalid_settings: '插件设置不符合 Schema 校验规则，请核对必填项与取值范围。',
  settings_conflict: '插件设置已被他人更新，请核对下方差异后重新保存。',
  plugin_enable_failed: '插件启用前校验或健康检查未通过，已保持停用状态。',
  plugin_upgrade_failed: '插件升级校验、迁移或健康检查失败，已回退并保留原版本。',
  plugin_in_use_services: '存在关联的活跃实例，禁止普通停用或卸载。',
  plugin_in_use_operations: '存在未决上游操作，请等待排空后再停用或卸载。',
  plugin_has_dependents: '存在依赖此插件的其他扩展，请先处理依赖方。',
  capability_approval_required: '新版本申请了额外权限，请核对差异并勾选批准后再升级。',
  hook_rejected: '扩展校验策略拒绝了本次操作。',
  hook_unavailable: '扩展校验超时或暂不可用，请稍后重试。',
  plugin_conflict: '插件状态或版本已变更，请刷新后重试。',
  invalid_plugin: '请检查填写的插件参数、密钥或端点地址格式。',
  demo_payment_forbidden: '正式环境严禁注册或启用演示支付渠道。',
  channel_disabled: '该支付渠道已停用，请选择其他支付方式。',
  channel_secret_missing: '支付渠道尚未配置签名密钥，无法启用或处理回调。',
  channel_conflict: '支付渠道商户引用重复或版本已变更，请刷新后核对。',
  invalid_channel: '请核对渠道名称、商户引用与签名密钥（密钥长度至少 16 位）。',
  callback_signature_invalid: '回调签名校验失败，已拒绝入账。',
  callback_expired: '回调时间戳超出有效窗口，已拒绝入账。',
  callback_invalid: '回调载荷格式非法，已拒绝处理。',
  event_payload_conflict: '同一事件编号载荷不一致，已拒绝并记录审计。',
  account_mismatch: '回调商户账号与渠道配置不符，已拒绝入账。',
  checkout_failed: '创建收银请求失败，请重试或更换支付渠道。',
  query_failed: '主动查询支付渠道失败，请稍后重试。',
  refund_in_progress: '该笔支付已有处理中或待人工核实的退款，请勿重复发起。',
  refund_exceeds_refundable: '退款金额超出该笔支付的可退额度。',
  refund_amount_mismatch: '渠道返回的退款金额或币种与原支付记录不符。',
  internal_channel_no_query: '站内余额或直充渠道无需外部主动查询。',
  session_not_allowed: '机器回调端点禁用浏览器会话授权。',
  local_endpoint_forbidden: '正式环境严禁注册或启用本地/非 HTTPS 端点，仅演示环境允许受控本地测试目标。',
  endpoint_ssrf_blocked: '目标地址命中内网、回环或云元数据防护策略，已被受限出站代理拦截。',
  endpoint_unauthorized: '所选出站端点未授权，请先由站点所有者登记授权端点。',
  endpoint_disabled: '所选出站端点已停用，无法绑定或发起请求。',
  evidence_mismatch: '实时远端状态与结案结论不符，禁止无证据伪造成功或违背实况结案。',
  invalid_ticket: '请核对工单主题、正文、分类或关联对象。',
  ticket_target_forbidden: '只能关联属于本人账号的实例或订单。',
  ticket_conflict: '工单状态或版本已变更，请刷新后核对。',
  ticket_closed: '工单已关闭，无法继续发送公开回复或上传附件。',
  invalid_attachment: '附件为空、格式不受支持或包含危险内容（已拒绝脚本、HTML、SVG 及可执行文件）。',
  attachment_too_large: '单个附件不能超过 5 MiB。',
  attachment_limit_exceeded: '附件数量已达单条消息（5 个）或单工单（20 个）上限。',
  invalid_announcement: '请核对公告标题、正文、受众以及发布/到期时间（到期时间须晚于发布时间）。',
  announcement_conflict: '公告状态或版本已变更，请刷新后核对。',
  invalid_domain: '请输入有效的域名，支持中文域名，请勿包含协议、端口或路径。',
  domain_exists: '该域名已绑定，请勿重复添加。',
  domain_not_found: '域名不存在或已被删除，请刷新后核对。',
  dns_not_ready: '域名解析尚未生效，请先检查 DNS 解析并确认已指向服务器公网 IP。',
  invalid_acme_email: '请填写有效的 ACME 联系邮箱。',
  invalid_cert: '证书或私钥 PEM 格式无效、彼此不匹配或证书链不完整，请核对后重试。',
  cert_issue_failed: '自动证书申请失败，请确认 DNS 解析已生效且 80 端口可从公网访问。',
  primary_required: '请先设置至少一个主域名后再开启此跳转选项。',
  bad_hsts_max_age: 'HSTS max-age 须为非负整数秒数。',
  upgrade_in_progress: '已有升级或回滚任务正在执行，请等待当前任务完成。',
  upgrade_check_disabled: '已关闭在线更新检查，请在更新设置中开启后再试。',
  upgrade_rate_limited: '检查更新过于频繁或触发更新源限流，请稍后再试。',
  upgrade_source_unavailable: '无法连接更新源，请检查网络或更新源地址。',
  release_not_found: '更新源中未找到指定的发布版本。',
  asset_not_found: '该版本缺少当前系统架构的安装包、校验和或签名文件。',
  invalid_version: '目标版本号格式无效。',
  already_installed: '目标版本与当前运行版本一致，无需重复升级。',
  downgrade_not_allowed: '默认禁止降级到旧版本，如需降级请显式确认。',
  no_trusted_public_key: '未配置受信任的发布公钥，已拒绝在线升级。',
  invalid_public_key: '公钥格式无效，须为 Base64 编码的 32 字节 Ed25519 公钥。',
  upgrade_signature_invalid: '发布签名校验未通过，已拒绝升级。',
  upgrade_checksum_mismatch: '安装包 SHA256 校验不一致，已拒绝升级。',
  backup_key_required: '未配置备份加密密钥（BACKUP_KEY_FILE / BACKUP_PASSPHRASE_FILE），不允许明文备份。',
  docker_deployment: 'Docker 容器部署不支持在线替换程序，请按指引通过镜像升级。',
  binary_dir_readonly: '程序所在目录不可写，请通过 SSH 或手动方式升级。',
  restore_paused: '站点处于恢复隔离状态，请先完成恢复验证后再升级。',
  no_rollback_target: '未找到可回滚的上一版本程序备份。',
  schema_incompatible_rollback: '当前数据库结构高于旧版本要求，禁止仅回退程序，请先使用加密备份恢复数据库。',
  invalid_upgrade_settings: '请核对更新源 URL、渠道与公钥格式。',
  upgrade_failed: '升级启动或执行失败，请查看进度日志。',
  ...adminPathErrors,
}
export class ApiError extends Error {
  data: Record<string, unknown>
  constructor(code: string, data: Record<string, unknown> = {}) {
    super(code)
    this.data = data
  }
}
export function message(err: unknown) {
  if (err instanceof ApiError && typeof err.data.message === 'string' && err.data.message) return err.data.message
  return err instanceof Error && messages[err.message] || '请求未完成，请检查连接后重试。'
}
export function date(value: string) {
  return formatDateTime(value)
}
export async function api<T = void>(path: string, body?: object, key?: string, method?: string): Promise<T> {
  const verb = method ?? (body ? 'POST' : 'GET')
  const headers: Record<string, string> = {}
  if (body) headers['Content-Type'] = 'application/json'
  if (verb !== 'GET' || body || key) {
    headers['X-CSRF-Token'] = session.value?.csrf ?? ''
    if (key) headers['Idempotency-Key'] = key
  }
  const response = await fetch('/api/v1/' + path, {
    method: verb,
    cache: 'no-store', mode: 'same-origin', redirect: 'error',
    headers,
    body: body ? JSON.stringify(body) : undefined,
  })
  if (response.status === 204) return undefined as T
  const value = await response.json()
  if (!response.ok) {
    if (value.error === 'reauth_required' && session.value) session.value.account.recent = false
    if (value.error === 'session_required') location.replace(isAdminEntry() ? getAdminPath() : '/login')
    throw new ApiError(value.error, value)
  }
  if (value.csrf && session.value) session.value.csrf = value.csrf
  return value
}
export async function uploadAttachment<T = void>(path: string, ticketId: string, messageId: string, file: File): Promise<T> {
  const form = new FormData()
  form.append('ticketId', ticketId)
  form.append('messageId', messageId)
  form.append('file', file)
  const response = await fetch('/api/v1/' + path, {
    method: 'POST',
    cache: 'no-store', mode: 'same-origin', redirect: 'error',
    headers: { 'X-CSRF-Token': session.value?.csrf ?? '' },
    body: form,
  })
  const value = await response.json().catch(() => ({}))
  if (!response.ok) {
    if (value.error === 'session_required') location.replace(isAdminEntry() ? getAdminPath() : '/login')
    throw new ApiError(value.error || 'request_failed', value)
  }
  if (value.csrf && session.value) session.value.csrf = value.csrf
  return value
}

export async function refresh() {
  session.value = await api<State>('auth/session')
}
