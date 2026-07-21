# HomeServ 未实现功能开发计划

> 历史规划文档：F1-F10 已在 0.4.0 中完成首版实现；后续又补齐了可配置健康检查、持久日志、Traefik 证书同步、磁盘软配额和备份验证/恢复演练。当前行为与限制以根目录 `README.md` 与 `CHANGELOG.md` 为准。

> 基于 `tasks.md` 全量清单与当前代码实现的差异分析，按优先级和依赖关系排列。

---

## 总览

| 编号 | 功能 | 优先级 | 预估工时 | 依赖 | 当前状态 |
|------|------|--------|----------|------|----------|
| F1 | 服务更新接口 | P0 | 4h | 无 | `updateService` 返回 "not implemented" |
| F2 | 环境变量管理 | P0 | 8h | 无 | 数据库表已建，无 API 无 UI |
| F3 | SSE 日志流式推送 | P1 | 6h | 无 | 当前前端 3s 轮询 |
| F4 | 数据库备份与恢复 | P1 | 12h | 无 | 3 个 API 返回 "not implemented" |
| F5 | 开机自启动 | P1 | 3h | 无 | 无代码 |
| F6 | 单实例检测 | P1 | 2h | 无 | 无代码 |
| F7 | Git Webhook 自动部署 | P2 | 10h | F2 | 无代码 |
| F8 | 系统更新功能 | P2 | 8h | 无 | 无代码 |
| F9 | 数据导入导出 | P2 | 6h | 无 | 无代码 |
| F10 | FRP 高级穿透 | P3 | 8h | 无 | 无代码 |

**合计预估：约 67 人时**

---

## Phase 1 — 核心补全（P0，约 12h）

### F1. 服务更新接口 `updateService`

**现状**：`internal/api/server.go:292` 直接返回 "not implemented"

**目标**：支持修改服务名称、资源配额（内存/CPU/磁盘）、端口、自动重启开关

**实现方案**：

```
后端:
  1. internal/api/server.go — updateService 方法
     - 解析 JSON body（name, memory_limit_mb, disk_limit_gb, cpu_limit, port, auto_restart）
     - 校验输入合法性（名称唯一、资源范围）
     - UPDATE services SET ... WHERE id = ?
     - 若容器存在且资源变更 → 调用 nerdctl update 或重建容器
     - 返回更新后的服务信息

  2. internal/container/manager.go — 新增 UpdateResources 方法
     - nerdctl stop → nerdctl rm → nerdctl run（带新资源参数）
     - 或 nerdctl update（若支持）

前端:
  3. ui/src/pages/ServiceDetail.tsx — 新增编辑弹窗
     - 展示当前配置，支持修改
     - 调用 PUT /api/v1/services/:id
```

**涉及文件**：
- `internal/api/server.go`
- `internal/container/manager.go`
- `ui/src/pages/ServiceDetail.tsx`
- `ui/src/api/client.ts`

**验收条件**：
- [ ] 修改内存配额后，容器资源限制实时更新
- [ ] 修改服务名称后，列表中立即反映
- [ ] 修改自动重启开关后，健康检查逻辑响应变化

---

### F2. 环境变量管理

**现状**：数据库 `environment_variables` 表已建好，但无 API 接口、无前端 UI

**目标**：服务部署前和运行时均可添加/修改/删除环境变量，敏感值脱敏显示

**实现方案**：

```
后端:
  1. internal/api/server.go — 新增 4 个接口
     - GET    /api/v1/services/:id/env          → 列出环境变量
     - POST   /api/v1/services/:id/env          → 添加环境变量
     - PUT    /api/v1/services/:id/env/:varId   → 修改环境变量
     - DELETE /api/v1/services/:id/env/:varId   → 删除环境变量

  2. 敏感值处理
     - is_secret=1 的变量，GET 返回时 value 脱敏为 "******"
     - 存储 时明文存储（后续可加密）
     - 容器创建时通过 -e 参数注入

  3. 容器重建
     - 修改环境变量后，若容器已运行 → 提示用户重启服务以生效
     - 或自动重建容器

前端:
  4. ui/src/pages/ServiceDetail.tsx — 新增环境变量面板
     - 列表展示（key-value，敏感值脱敏）
     - 添加/编辑/删除按钮
     - 新增时可选 "敏感变量" 勾选框
     - 修改后提示 "需重启服务生效"
```

**涉及文件**：
- `internal/api/server.go` — 新增路由和 handler
- `internal/api/util.go` — 可能需要辅助函数
- `ui/src/pages/ServiceDetail.tsx` — 新增环境变量 UI
- `ui/src/api/client.ts` — 新增 API 方法

**验收条件**：
- [ ] 添加环境变量 `DATABASE_URL=xxx` 后，重启服务容器内可读取
- [ ] 敏感变量在 UI 中显示为 `******`
- [ ] 删除环境变量后，重启服务容器内不再存在该变量

---

## Phase 2 — 重要增强（P1，约 23h）

### F3. SSE 日志流式推送

**现状**：前端每 3 秒轮询 `GET /api/v1/services/:id/logs`，获取最后 100 行

**目标**：使用 Server-Sent Events 实时推送日志，前端建立 EventSource 连接

**实现方案**：

```
后端:
  1. internal/api/server.go — 改造 getServiceLogs
     - 新增 SSE 端点: GET /api/v1/services/:id/logs/stream
     - 设置 Content-Type: text/event-stream
     - 使用 c.Stream() 持续推送
     - 内部循环: nerdctl logs --follow --tail 100 <containerID>
     - 通过 context.Done() 检测客户端断开
     - 心跳机制（每 15s 发送 keep-alive）

  2. 保留原有 GET /api/v1/services/:id/logs 用于获取历史日志快照

前端:
  3. ui/src/pages/ServiceDetail.tsx — 改造日志面板
     - 使用 EventSource 替代 SWR 轮询
     - 组件卸载时关闭 EventSource 连接
     - 日志自动滚动到底部
     - 支持暂停/继续滚动
     - 日志量过大时截断（保留最后 1000 行）
```

**涉及文件**：
- `internal/api/server.go` — 新增 SSE handler
- `internal/api/server.go` — registerRoutes 新增路由
- `ui/src/pages/ServiceDetail.tsx` — 日志组件改造

**验收条件**：
- [ ] 服务产生新日志时，前端 1 秒内显示
- [ ] 关闭页面后 SSE 连接正确断开
- [ ] 网络断开后自动重连

---

### F4. 数据库备份与恢复

**现状**：`backupDatabase`、`restoreDatabase`、`listBackups` 三个 API 均返回 "not implemented"

**目标**：支持手动备份、定时自动备份、从备份恢复

**实现方案**：

```
后端:
  1. internal/backup/backup_manager.go — 新建备份管理器
     - Backup(dbID string) → 执行备份
       * MySQL:     nerdctl exec <cid> mysqldump -uroot -p<pwd> --all-databases > /backups/<id>.sql
       * PostgreSQL: nerdctl exec <cid> pg_dump -U postgres > /backups/<id>.sql
       * Redis:     nerdctl exec <cid> redis-cli SAVE → 拷贝 dump.rdb
       * MongoDB:   nerdctl exec <cid> mongodump --archive > /backups/<id>.archive
     - Restore(dbID, backupID string) → 恢复备份
       * 执行对应的恢复命令
     - ListBackups(dbID string) → 列出备份文件
     - DeleteBackup(backupID string) → 删除备份
     - 保留策略: 自动清理超过 backup_retention 天的备份

  2. internal/api/server.go — 实现 3 个 handler
     - backupDatabase:  调用 BackupManager.Backup()
     - restoreDatabase: 调用 BackupManager.Restore()
     - listBackups:     调用 BackupManager.ListBackups()

  3. 定时备份调度器
     - 在 health_checker 或独立 goroutine 中运行
     - 读取 databases 表中 backup_enabled=1 的记录
     - 解析 backup_cron 表达式（使用 cron 库或简单时间判断）
     - 到时间执行备份

前端:
  4. ui/src/pages/Databases.tsx — 扩展功能
     - 数据库列表展示备份状态
     - 备份按钮（手动触发）
     - 备份历史弹窗（列表、恢复、删除）
     - 自动备份配置（开关 + cron + 保留天数）
```

**涉及文件**：
- `internal/backup/backup_manager.go` — 新建
- `internal/api/server.go` — 实现 3 个 handler
- `internal/database/database.go` — backups 表已建好，可能需调整
- `ui/src/pages/Databases.tsx` — 扩展 UI
- `ui/src/api/client.ts` — 新增 API 方法

**验收条件**：
- [ ] 手动备份 MySQL 后，备份文件出现在列表中
- [ ] 从备份恢复后，数据完整恢复
- [ ] 开启每日自动备份后，凌晨自动创建备份
- [ ] 超过保留天数的备份自动清理

---

### F5. 开机自启动

**现状**：无任何代码

**目标**：注册到 Windows 注册表 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`，开机自动启动并最小化到托盘

**实现方案**：

```
后端:
  1. internal/autostart/autostart_windows.go — 新建模块
     - Enable()  → 写入注册表 Run 键
       key = HKCU\Software\Microsoft\Windows\CurrentVersion\Run
       value = "HomeServ" → 当前 exe 路径 + "--minimized"
     - Disable() → 删除注册表键
     - IsEnabled() → 检查注册表键是否存在

  2. cmd/homeserv/main.go — 解析 --minimized 参数
     - 启动时不创建 WebView2 窗口，仅显示托盘图标

  3. internal/api/server.go — 新增 API
     - GET  /api/v1/system/autostart  → 查询状态
     - POST /api/v1/system/autostart  → 启用/禁用

前端:
  4. ui/src/pages/Settings.tsx — 新增开机自启开关
```

**涉及文件**：
- `internal/autostart/autostart_windows.go` — 新建
- `cmd/homeserv/main.go` — 解析 --minimized
- `internal/api/server.go` — 新增 API
- `ui/src/pages/Settings.tsx` — 新增开关
- `ui/src/api/client.ts` — 新增 API 方法

**验收条件**：
- [ ] 开启自启后，重启电脑 HomeServ 自动启动到托盘
- [ ] 关闭自启后，重启电脑 HomeServ 不自动启动
- [ ] --minimized 启动时不弹出窗口

---

### F6. 单实例检测

**现状**：无代码，同时运行多个实例会产生端口和资源冲突

**目标**：通过 Windows Mutex 防止重复启动，已运行时激活已有窗口

**实现方案**：

```
后端:
  1. cmd/homeserv/main.go — 在 main() 最开头添加
     - 使用 Windows API CreateMutex 创建命名互斥锁
     - 若已存在 → 查找已有窗口并前置 → 退出当前进程
     - 互斥锁名: "Global\HomeServ_SingleInstance"

  2. 可选: 通过本地命名管道通信
     - 已运行实例监听命名管道 \\.\pipe\HomeServ
     - 新实例启动时尝试连接管道，发送 "show" 命令
     - 已运行实例收到命令后显示窗口
```

**涉及文件**：
- `cmd/homeserv/main.go` — 添加 Mutex 检测逻辑

**验收条件**：
- [ ] 已运行 HomeServ 时，再次双击 exe 不会启动新实例
- [ ] 再次双击时已有窗口被激活前置

---

## Phase 3 — 高级功能（P2，约 24h）

### F7. Git Webhook 自动部署

**现状**：无代码

**目标**：支持 GitHub/Gitee Webhook，代码推送后自动拉取最新代码并重新部署

**实现方案**：

```
后端:
  1. internal/api/server.go — 新增 Webhook 接口
     - POST /api/v1/webhooks/github/:serviceId
       * 验证 X-Hub-Signature-256 签名（HMAC-SHA256）
       * 解析 payload 获取推送信息
       * 触发重新部署流程

  2. internal/webhook/webhook_handler.go — 新建模块
     - VerifySignature(payload, signature, secret) bool
     - ParseGitHubEvent(payload) → 提取 branch, commit
     - TriggerRedeploy(serviceID) → git pull → rebuild → restart

  3. 自动部署流程
     - git -C <project_path> pull origin <branch>
     - nerdctl build --tag <tag> <project_path>
     - nerdctl stop <old_container> && nerdctl rm <old_container>
     - nerdctl run ...（使用新镜像）
     - UPDATE services SET container_id=... , status='running'

  4. 每个服务生成唯一的 Webhook Secret（随机 32 字节）

前端:
  5. ui/src/pages/ServiceDetail.tsx — 新增 Webhook 配置面板
     - 展示 Webhook URL 和 Secret
     - 一键复制
     - 展示最近触发记录
```

**涉及文件**：
- `internal/webhook/webhook_handler.go` — 新建
- `internal/api/server.go` — 新增路由和 handler
- `internal/database/database.go` — services 表新增 webhook_secret 字段
- `ui/src/pages/ServiceDetail.tsx` — Webhook 配置 UI

**验收条件**：
- [ ] 配置 Webhook 后，推送代码到 GitHub 触发自动重新部署
- [ ] 签名验证失败时拒绝请求
- [ ] 部署过程中服务不中断（先构建新镜像再切换）

---

### F8. 系统更新功能

**现状**：无代码

**目标**：检查 GitHub Releases 新版本，一键下载更新

**实现方案**：

```
后端:
  1. internal/updater/updater.go — 新建更新模块
     - CheckUpdate() → 调用 GitHub Releases API
       GET https://api.github.com/repos/Wahwayhale/fuwuqi/releases/latest
       对比当前版本号
     - DownloadUpdate(url) → 下载新版本 exe 到临时目录
     - ApplyUpdate() → 替换当前 exe（需要重命名技巧）
       * 将新文件写到 homeserv_new.exe
       * 启动一个 updater.bat: 等待旧进程退出 → 替换 exe → 启动新进程
       * 当前进程退出

  2. internal/api/server.go — 新增 API
     - GET  /api/v1/system/update/check  → 检查更新
     - POST /api/v1/system/update/apply  → 执行更新

  3. cmd/homeserv/main.go — 启动时检查更新（异步，不阻塞）

前端:
  4. ui/src/pages/Settings.tsx — 新增更新区域
     - 当前版本号
     - "检查更新" 按钮
     - 有新版本时显示更新日志和 "立即更新" 按钮
     - 更新进度展示
```

**涉及文件**：
- `internal/updater/updater.go` — 新建
- `internal/api/server.go` — 新增 API
- `cmd/homeserv/main.go` — 版本号定义
- `ui/src/pages/Settings.tsx` — 更新 UI
- `ui/src/api/client.ts` — 新增 API 方法

**验收条件**：
- [ ] 发布新版本 Release 后，Settings 页面提示有更新
- [ ] 点击更新后，下载完成并自动重启到新版本
- [ ] 更新过程不影响已运行的服务容器

---

### F9. 数据导入导出

**现状**：无代码

**目标**：支持导出所有配置数据为 JSON，在新机器上导入恢复

**实现方案**：

```
后端:
  1. internal/api/server.go — 新增 API
     - GET  /api/v1/system/export  → 导出配置 JSON
       * 导出 services, environment_variables, endpoints, databases, alerts 数据
       * 不导出容器 ID（迁移后需重新创建容器）
       * 返回 JSON 文件下载
     - POST /api/v1/system/import  → 导入配置 JSON
       * 校验 JSON 格式
       * 逐条插入数据库（跳过已存在的）
       * 返回导入结果统计

  2. 导出格式:
     {
       "version": "0.1.0",
       "exported_at": "2025-...",
       "services": [...],
       "databases": [...],
       "endpoints": [...],
       "environment_variables": [...]
     }

前端:
  3. ui/src/pages/Settings.tsx — 新增数据管理区域
     - "导出配置" 按钮 → 触发下载
     - "导入配置" 按钮 → 选择 JSON 文件上传
     - 导入预览（展示将要导入的数据）
```

**涉及文件**：
- `internal/api/server.go` — 新增 API
- `ui/src/pages/Settings.tsx` — 导入导出 UI
- `ui/src/api/client.ts` — 新增 API 方法

**验收条件**：
- [ ] 导出的 JSON 文件包含所有服务、数据库、环境变量配置
- [ ] 在新机器导入后，服务列表和数据库列表恢复
- [ ] 导入后需手动触发服务重新部署（因容器 ID 不可迁移）

---

## Phase 4 — 可选增强（P3，约 8h）

### F10. FRP 高级穿透

**现状**：无代码，设计文档中已规划

**目标**：支持用户配置自建 FRP 服务器实现公网穿透

**实现方案**：

```
后端:
  1. internal/tunnel/frp_manager.go — 新建 FRP 管理器
     - StartFRP(config FRPConfig) → 生成 frpc.toml → 启动 frpc
     - StopFRP() → 停止 frpc 进程
     - IsFRPRunning() → 检查进程状态

  2. FRPConfig 结构:
     type FRPConfig struct {
       ServerAddr string
       ServerPort int
       Token      string
       LocalPort  int    // Traefik 端口 (80 或 443)
       RemotePort int    // 远端映射端口
       Subdomain  string // 可选子域名
     }

  3. internal/api/server.go — 新增 API
     - GET  /api/v1/network/frp/config   → 获取 FRP 配置
     - POST /api/v1/network/frp/start    → 启动 FRP
     - POST /api/v1/network/frp/stop     → 停止 FRP

  4. 在 WSL2 内安装 frpc（installer.go 中新增）

前端:
  5. ui/src/pages/Settings.tsx — 新增 FRP 配置区域
     - FRP 服务器地址、端口、Token 输入
     - 启动/停止 FRP 按钮
     - 状态展示
```

**涉及文件**：
- `internal/tunnel/frp_manager.go` — 新建
- `internal/tunnel/manager.go` — 整合 FRP 状态
- `internal/installer/installer.go` — 新增 frpc 安装
- `internal/api/server.go` — 新增 API
- `ui/src/pages/Settings.tsx` — FRP 配置 UI

**验收条件**：
- [ ] 配置 FRP 服务器后启动 frpc，服务可通过 FRP 服务器公网访问
- [ ] Cloudflare Tunnel 不可用时，可切换到 FRP 方案
- [ ] FRP 状态在 Settings 页面正确显示

---

## 开发顺序建议

```
Week 1:  F1 服务更新接口 (4h) → F2 环境变量管理 (8h)
         ↓ 这两个是核心功能补全，阻塞用户基本使用流程

Week 2:  F3 SSE 日志流式 (6h) → F5 开机自启动 (3h) → F6 单实例检测 (2h)
         ↓ 体验优化 + 桌面应用基础功能完善

Week 3:  F4 数据库备份与恢复 (12h)
         ↓ 独立大功能，可并行开发

Week 4:  F7 Git Webhook (10h) → F8 系统更新 (8h)
         ↓ 高级自动化功能

Week 5:  F9 数据导入导出 (6h) → F10 FRP 穿透 (8h)
         ↓ 可选功能，按需排期
```

## 依赖关系

```
F1 服务更新接口 ──────────────→ 无依赖
F2 环境变量管理 ──────────────→ 无依赖
F3 SSE 日志流式 ──────────────→ 无依赖
F4 数据库备份与恢复 ──────────→ 无依赖
F5 开机自启动 ────────────────→ 无依赖
F6 单实例检测 ────────────────→ 无依赖
F7 Git Webhook ───────────────→ F2 (环境变量需在重新部署时注入)
F8 系统更新 ──────────────────→ 无依赖
F9 数据导入导出 ──────────────→ F2 (需导出环境变量)
F10 FRP 高级穿透 ─────────────→ 无依赖
```

## 风险与注意事项

1. **F1 服务更新**：nerdctl 可能不支持 `update` 命令在线修改资源限制，需确认是否需要重建容器
2. **F3 SSE 日志**：WSL2 中 `nerdctl logs --follow` 的输出可能不是实时流式，需测试
3. **F4 数据库备份**：需在 WSL2 内通过 `nerdctl exec` 执行备份命令，注意路径映射（`\\wsl$\` ↔ Linux 路径）
4. **F7 Webhook**：HomeServ API 仅监听 127.0.0.1，GitHub 无法直接回调，需配合 Cloudflare Tunnel 暴露 Webhook 端点
5. **F8 系统更新**：Windows 下替换正在运行的 exe 需要特殊处理（bat 脚本延迟替换）
6. **F2 环境变量加密**：当前设计为明文存储，后续可引入 AES 加密（使用机器级密钥）
