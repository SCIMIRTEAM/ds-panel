# 更新日志

本项目遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 格式，版本号遵循语义化版本规范。

## [Unreleased]

### 新增

- 域名绑定与自动 HTTPS：自定义域名绑定、主域名跳转、HSTS 配置、ACME HTTP-01 自动签发与自有证书上传。
- 后台「系统升级」与在线升级：更新检查（缓存与限流）、Ed25519 签名与 SHA256 校验、升级前加密备份、独立辅助进程原子替换与自重启、`/readyz` 健康检查失败自动回滚、升级历史与审计，以及 `ds-panel version` / `ds-panel upgrade` / `ds-panel rollback` 命令行。

### 修复

- 浏览器测试稳定性修复：减少界面动画与异步状态竞态对端到端测试的影响。

## [0.1.0-rc1] - 2026-12-30

### 新增

- 首个候选版本：初始化安装向导（环境检查、安装码认领、数据库迁移与所有者账号创建）。
- 用户、角色权限、多因素认证（TOTP 与恢复码）、登录限流、会话管理与不可变审计日志。
- 商品与报价、订单生命周期、复式记账余额账本（充值、冻结、退款与冲正、对账）及服务开通、续费、暂停、终止。
- 上游适配接口、通用 REST 上游适配器与签名订单回调。
- 签名 WASM 插件系统（沙箱执行、钩子与事件投递）及插件市场。
- 支付渠道接口与支付网关对接、回调验签、定时任务与 outbox 事件投递。
- 支持私有附件的工单系统与定时公告。
- 主题系统、外观配置与插件/主题市场。
- 加密备份与隔离恢复（口令或密钥文件加密、恢复隔离标记与一致性核对）。
- 部署方式：Docker Compose（含镜像内许可证清单与健康检查）、Linux 原生安装与 systemd 部署脚本、Windows PowerShell 安装脚本。

[Unreleased]: https://github.com/SCIMIRTEAM/ds-panel/compare/v0.1.0-rc1...HEAD
[0.1.0-rc1]: https://github.com/SCIMIRTEAM/ds-panel/releases/tag/v0.1.0-rc1
