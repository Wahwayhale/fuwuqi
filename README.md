# HomeServ

HomeServ 是面向 Windows 单机环境的私有服务管理工具。桌面程序通过 WebView2 提供 React 管理界面，在专用 WSL2 Alpine 实例中使用 containerd/nerdctl 构建和运行应用与数据库容器。

## 当前能力

- 上传压缩包或从 Git 导入 Node.js、Python、Java、Go、Dockerfile 和静态站点项目
- 持久化部署任务、可配置 TCP/HTTP 健康检查、不可变版本镜像和失败自动回滚
- 服务启停、一键重新部署、资源调整、环境变量、可搜索持久日志、版本历史和手动回滚
- MySQL、PostgreSQL、Redis、MongoDB 实例，以及带 SHA-256 验证和隔离恢复演练的手动/定时备份
- Traefik、自定义域名、ACME 证书状态/到期同步、Cloudflare Quick Tunnel、FRP 和防火墙配置
- 服务可写层与数据库卷的磁盘软配额监测、阈值告警和恢复通知
- GitHub Webhook 自动部署、告警、开机自启、配置导入导出和自更新

## 架构

```text
React SPA / WebView2
        |
Gin API (127.0.0.1)
        |-- SQLite: 配置、任务、版本、告警
        |-- WSL2: HomeServ Alpine
              |-- containerd + nerdctl
              |-- Traefik
              |-- cloudflared / frpc
```

应用数据默认保存在 `%APPDATA%\HomeServ`。管理 API 只监听本机环回地址，除签名验证的 GitHub Webhook 外均要求管理员 JWT。

## 开发

要求 Go 1.26、Node.js 24+、WebView2 Runtime 和可用的 WSL2。

```powershell
# 后端固定端口，供 Vite 代理
go run ./cmd/homeserv --dev --port 8787

# 另一个终端
cd ui
npm ci
npm run dev
```

生产构建：

```powershell
cd ui
npm ci
npm run build
cd ..
go build -ldflags "-H=windowsgui" -o homeserv.exe ./cmd/homeserv
```

## 验证

```powershell
go test ./...
go vet ./...
cd ui
npm run lint
npm run build
npm audit --omit=dev
```

## 安全与迁移

- 敏感环境变量、Webhook 密钥和部署版本中的秘密使用本机 AES-GCM 密钥加密后落盘。
- 升级启动时会自动迁移旧版明文秘密；密钥位于 `%APPDATA%\HomeServ\secrets.aes.key`，迁移机器时必须与数据库一同保护和迁移。
- 导出文件不会包含敏感环境变量的明文，导入后需要重新填写这些值。
- 配置导入采用整包校验和数据库事务；导入的服务与数据库以停止状态保存，运行资源仍需在目标机器重新创建。

## 已知限制

- 当前只支持单容器服务，不支持 Docker Compose。
- 磁盘配额是监测和告警用的软配额，尚未映射为 containerd 存储驱动的强制限制。
- 服务与数据库目前共享 `homeserv_internal` 网络，尚未实现服务级网络策略。
- 实时日志 SSE 当前轮询最近 200 行；后台持久日志采集独立运行，默认保留 7 天且每服务最多 5 万行。
- 恢复演练需要临时拉起同版本数据库容器，运行时镜像不可用时会失败但不会影响生产实例。

产品规格和设计背景位于 `.opencode/specs/homeserv/`；具体版本变化以 `CHANGELOG.md` 为准。
