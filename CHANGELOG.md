# Changelog

## [0.4.0] - 2026-07-17

### 功能
- 实现 roadmap F4–F10：SQLite 持久化任务队列与任务中心、版本化部署流水线（候选验证 + 临界切换 + 自动回滚 + 任意版本回滚）、数据库备份/恢复与定时自动备份、GitHub Releases 自更新（SHA256 校验）、GitHub Webhook 自动部署（HMAC 验签）、FRP 穿透、开机自启、单实例检测、告警页、环境检测页、数据导入导出

### 安全
- `getService`/`updateWebhook` 不再序列化 `webhook_secret`（前端改用 `webhook_secret_set` 标志）
- 导出数据中 `is_secret` 环境变量以 `__HOMESERV_MASKED__` 脱敏，导入时跳过哨兵值
- 登录接口滑动窗口限流（5 次失败 / 5 分钟 → 429 + Retry-After），dummy bcrypt 比较消除用户名枚举计时侧信道
- 全站安全响应头（nosniff、X-Frame-Options DENY、Referrer-Policy、同源 CSP），API 与静态 SPA 均覆盖
- installer 下载工件校验：Alpine rootfs（Go 侧，含缓存文件）、nerdctl/traefik/cloudflared（WSL 内 `sha256sum -c`），哈希钉定在代码中

### 修复
- **登录回归**：登录的管理员角色检查（本版本新增）导致角色为 `user` 的老账号即使密码正确也被 403 拒绝。新增迁移将非管理员账号提升为 admin（单管理员产品模型），登录错误信息（401/403/429）中文化
- **命令行窗口狂闪**：`windowsgui` 构建下每次 `wsl.exe` 调用（资源轮询 3s、健康检查 30s、容器操作等）都会弹出可见控制台窗口。新增 `winproc.Hide`（HideWindow + CREATE_NO_WINDOW）统一应用于全部 14 处子进程调用点（wsl/installer/main/updater）
- `importData` 此前因 `project_path NOT NULL` 约束违反导致服务行被 `INSERT OR IGNORE` 静默忽略，统计还计为成功；现导出/导入均含 `project_path`，统计改用 `RowsAffected`
- `scanner.go` gradle 检测误查服务进程工作目录，改为依据扫描结果的 `BuildCmd` 判定
- deploy 包 3 个测试：fake 运行时补齐镜像前置条件；legacy 回退镜像测试锁定"钉住（retag）旧镜像"的安全行为

### 重构
- `api/server.go`（2205 → 198 行）按域拆分为 services/projects/env/databases/network/system/jobs/webhook 八个 handler 文件
- `ServiceDetail.tsx`（952 → 162 行）拆出 LogsPanel/EnvVarsPanel/WebhookPanel/EndpointsPanel/RevisionsSection/EditServiceDialog/EnvVarEditor/InfoCard/helpers 至 `components/service-detail/`

### 设计原理
- 回退镜像钉住：`services.image_id` 是可变标签，下次构建会覆盖；retag 为版本专属标签才能保证自动回滚指向真正的旧镜像
- 脱敏哨兵：导出文件可能长期留存（如下载目录），明文敏感值不应落盘；导入跳过哨兵避免把掩码当真值写库
- 校验和钉定：所有下载工件版本已固定，哈希随之稳定；nerdctl/traefik 取自上游校验文件，Alpine 取自官方 sidecar，cloudflared 上游无校验文件故自验钉定

### 注意事项
- 数据库 `connection_url` 保留创建时一次性返回（密码来自用户当次输入，列表接口不含此字段），属有意设计
- `internal/webhook/` 包与 `internal/tunnel/frp_manager.go` 为重复实现的死代码，已删除（FRP 逻辑内联于 API 层）
