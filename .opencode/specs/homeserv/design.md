# **1. 实现模型**

## **1.1 上下文视图**

```plantuml
@startuml
!include https://raw.githubusercontent.com/plantuml-stdlib/C4-PlantUML/master/C4_Context.puml

Person(user, "普通用户", "通过桌面软件管理服务")
Person(advUser, "高级用户", "自定义网络和配置")

System(homeserv, "HomeServ", "Windows桌面应用，一键部署后端到公网")

System_Ext(wsl, "WSL2", "Windows内置Linux子系统")
System_Ext(containerd, "containerd", "内嵌轻量容器运行时")
System_Ext(traefik, "Traefik", "反向代理与SSL")
System_Ext(cf, "Cloudflare", "公网穿透隧道")
System_Ext(le, "Let's Encrypt", "SSL证书签发")
System_Ext(git, "Git平台", "代码仓库")

Rel(user, homeserv, "桌面窗口操作")
Rel(advUser, homeserv, "桌面窗口 + 自定义配置")
Rel(homeserv, wsl, "管理WSL2实例")
Rel(homeserv, containerd, "容器生命周期")
Rel(homeserv, traefik, "动态配置")
Rel(homeserv, cf, "Cloudflare Tunnel")
Rel(homeserv, le, "ACME协议")
Rel(homeserv, git, "HTTPS/Git协议")

@enduml
```

## **1.2 服务/组件总体架构**

```plantuml
@startuml
!include https://raw.githubusercontent.com/plantuml-stdlib/C4-PlantUML/master/C4_Container.puml

Person(user, "用户")

Container(desktop, "HomeServ Desktop", "Go + WebView2", "Windows桌面应用主进程")
Container(ui, "管理界面", "React + Tailwind", "内嵌WebView2渲染的UI")
Container(core, "HomeServ Core", "Go", "核心业务逻辑，内嵌HTTP API")
ContainerDb(sqlite, "SQLite", "嵌入式数据库", "存储服务、项目、配置等元数据")

Container_ect(wsl, "WSL2 Instance", "Linux", "HomeServ专属轻量Linux实例")
Container_ect(containerd, "containerd", "容器运行时", "运行在WSL2内")
Container_ect(traefik, "Traefik", "反向代理", "运行在WSL2内，SSL终止")
Container_ect(cfd, "cloudflared", "穿透客户端", "运行在WSL2内")

System_Ext(cf, "Cloudflare Edge", "公网流量入口")

Rel(user, desktop, "桌面窗口交互")
Rel(desktop, ui, "WebView2渲染")
Rel(ui, core, "本地REST API")
Rel(core, sqlite, "SQL")
Rel(core, wsl, "wsl.exe命令")
Rel(wsl, containerd, "ctr/nerdctl")
Rel(wsl, traefik, "动态配置文件")
Rel(wsl, cfd, "进程管理")
Rel(cf, cfd, "Tunnel协议")
Rel(cf, traefik, "HTTPS流量")
Rel(traefik, containerd, "HTTP转发到容器")

@enduml
```

## **1.3 实现设计文档**

### 1.3.1 整体架构：Windows 桌面应用

**核心形态**：单个 `HomeServ.exe`，双击即用

**进程模型**：

```
HomeServ.exe (Windows 原生进程)
├── WebView2 窗口（管理界面）
├── 内嵌 HTTP Server（本地 API，监听 127.0.0.1:port）
├── WSL2 管理器（通过 wsl.exe 管理内嵌 Linux 实例）
└── SQLite 数据库
    │
    ▼ (wsl.exe 通信)
HomeServ WSL2 实例 (轻量 Linux)
├── containerd + nerdctl（容器运行时）
├── Traefik（反向代理 + SSL）
├── cloudflared（公网穿透）
└── 用户服务容器
```

**关键设计决策**：

| 决策 | 选择 | 理由 |
|------|------|------|
| 桌面框架 | Go + WebView2 | 单二进制、无 CGO 依赖、Windows 原生体验 |
| 容器运行时 | containerd + nerdctl（内嵌WSL2） | 无需用户装 Docker Desktop，体积小 |
| UI 渲染 | WebView2 内嵌 React | Windows 10+ 自带 WebView2 Runtime，现代UI |
| Core-UI 通信 | 本地 HTTP API | 解耦，前端可独立开发调试 |
| WSL2 通信 | wsl.exe 命令行 + 文件共享 | Windows 原生支持，稳定可靠 |

### 1.3.2 HomeServ Desktop（Go + WebView2）

**职责**：Windows 桌面应用主进程，管理窗口、WSL2 实例、内嵌 API Server

**模块划分**：

| 模块 | 职责 | 关键依赖 |
|------|------|---------|
| **App** | 应用入口，窗口创建，生命周期管理 | go-webview2 |
| **WSL2Manager** | 管理内嵌 WSL2 Linux 实例的创建/启停/销毁 | wsl.exe |
| **RuntimeInstaller** | 首次运行时安装 WSL2 + containerd + Traefik 等运行时 | wsl.exe, 下载器 |
| **API Server** | 内嵌 HTTP API，供 WebView2 UI 调用 | Gin/Echo |
| **TrayIcon** | 系统托盘图标，最小化到托盘 | Windows API |
| **AutoStart** | 开机自启动管理 | Windows Registry |

**窗口设计**：
- 主窗口：WebView2 渲染管理界面，固定尺寸 1200x800，可调整
- 最小化时隐藏到系统托盘，托盘右键菜单：打开主界面/暂停所有服务/退出
- 关闭窗口时默认最小化到托盘，托盘退出才真正关闭

**启动流程**：

```
1. 检查 WSL2 是否可用（wsl --status）
   ├─ 不可用 → 弹窗引导启用 WSL2 功能
   └─ 可用 → 继续
2. 检查 HomeServ WSL2 实例是否存在
   ├─ 不存在 → 首次初始化流程（下载 rootfs、创建实例、安装 containerd/Traefik）
   └─ 存在 → 继续
3. 启动 WSL2 实例（wsl -d HomeServ）
4. 在 WSL2 内启动 containerd、Traefik、cloudflared
5. 恢复所有已部署服务的运行状态
6. 启动内嵌 API Server（127.0.0.1:随机端口）
7. 创建 WebView2 窗口，加载管理界面
8. 启动资源采集和健康检查定时任务
```

### 1.3.3 WSL2 内嵌 Linux 实例

**职责**：提供容器运行所需的 Linux 环境

**方案**：

- 使用 WSL2 的 `--import` 功能创建 HomeServ 专属实例
- 基于 Alpine Linux 最小 rootfs（约 5MB 压缩），安装后约 50MB
- 实例内预装：containerd + nerdctl + Traefik + cloudflared + git
- 用户无需感知 WSL2 的存在，HomeServ 全自动管理

**rootfs 构建流程**：

```
1. 基于 Alpine Linux minirootfs
2. 安装 containerd + nerdctl（替代 Docker，体积小 10 倍）
3. 安装 Traefik（单二进制）
4. 安装 cloudflared（单二进制）
5. 安装 git + 基础构建工具（make, gcc 等）
6. 打包为 tar.gz，随 HomeServ.exe 分发或首次运行时下载
```

**containerd vs Docker Engine**：

| | Docker Engine | containerd + nerdctl |
|--|--------------|---------------------|
| 体积 | ~300MB | ~80MB |
| 依赖 | 需 Docker Desktop | 原生 Linux 即可 |
| 兼容性 | 完整 Docker 生态 | 兼容 OCI 镜像，nerdctl 兼容 docker CLI |
| 适合内嵌 | ❌ 太重 | ✅ 轻量 |

**nerdctl 兼容性**：
- nerdctl 的命令行语法与 docker CLI 几乎一致
- 支持 Dockerfile 构建、Compose、网络、卷等核心功能
- 支持 Docker Hub 镜像拉取

**Windows ↔ WSL2 通信**：

| 通信方式 | 用途 |
|---------|------|
| `wsl.exe -d HomeServ -- <command>` | Core 向 WSL2 发送命令 |
| `\\wsl$\HomeServ\...` | Windows 访问 WSL2 文件系统 |
| `/mnt/c/...` | WSL2 访问 Windows 文件系统 |
| localhost 端口共享 | WSL2 服务自动映射到 Windows localhost |

### 1.3.4 管理界面（React + WebView2）

**职责**：用户操作界面，通过本地 HTTP API 与 Core 交互

**页面结构**：

| 页面 | 功能 |
|------|------|
| **初始化向导** | 首次使用：创建管理员 + 运行时安装进度 |
| **Dashboard 总览** | 宿主机资源、服务列表、告警信息 |
| **部署向导** | 上传项目 → 识别类型 → 配置选择 → 一键部署 |
| **服务详情** | 状态、日志、环境变量、资源使用、访问地址 |
| **数据库市场** | 一键部署 MySQL/PostgreSQL/Redis/MongoDB |
| **设置** | 网络穿透配置、自定义域名、系统更新、开机自启 |

**技术选型**：
- React 18 + TypeScript
- Tailwind CSS（样式）
- React Router（路由）
- SWR（数据请求与缓存）
- 打包为静态文件，Go embed.FS 嵌入二进制

**WebView2 集成**：
- 使用 `go-webview2` 库创建窗口
- 加载内嵌 API Server 的页面（`http://127.0.0.1:{port}/index.html`）
- WebView2 与 Core 通过 HTTP API 通信，不使用 JS Bridge
- 支持开发模式：`homeserv.exe --dev` 连接 `http://localhost:3000`（React dev server）

### 1.3.5 Traefik 集成方案

**为什么选 Traefik 而非 Nginx**：
- 原生容器 Provider，自动发现新容器
- 动态配置热更新，无需 reload
- 内置 Let's Encrypt 自动签发和续期
- 单二进制，适合内嵌 WSL2

**集成方式**：
- Traefik 以 systemd service 方式运行在 WSL2 实例内
- 动态配置文件路径：`/var/lib/homeserv/traefik/dynamic/`
- Core 通过 `wsl.exe` 写入文件注册路由规则，Traefik 自动热加载
- Traefik 挂载 containerd socket 实现容器自动发现

**路由规则示例**：
```yaml
# /var/lib/homeserv/traefik/dynamic/service-abc.yaml
http:
  routers:
    service-abc:
      rule: "Host(`abc.homeserv.dev`)"
      service: service-abc
      tls:
        certResolver: letsencrypt
  services:
    service-abc:
      loadBalancer:
        servers:
          - url: "http://172.17.0.x:3000"
```

**端口映射**：
- WSL2 的 80/443 端口自动映射到 Windows localhost:80/443
- Windows 防火墙需放行 80/443 入站（首次运行时提示）

### 1.3.6 网络穿透方案

**Cloudflare Tunnel（主方案）**：
- cloudflared 运行在 WSL2 实例内
- Core 通过 `wsl.exe` 管理 cloudflared 进程
- Quick Tunnel 模式：零配置，自动分配 `xxx.trycloudflare.com` 域名
- 命名 Tunnel 模式：OAuth 登录，自定义域名

**IPv6 直连（优先方案）**：
- 检测 Windows 是否有公网 IPv6 地址
- 如有，Traefik 直接监听 IPv6，无需穿透

**FRP（高级方案）**：
- frpc 运行在 WSL2 实例内
- 用户在设置页面填写 FRP 服务端地址

**穿透决策流程**：

```
检测IPv6公网地址
  ├─ 有 → 使用IPv6直连
  └─ 无 → 检测Cloudflare可用性
            ├─ 可用 → 启动cloudflared
            └─ 不可用 → 降级为局域网模式，提示用户配置FRP
```

### 1.3.7 项目自动识别与构建

**识别规则**：

| 特征文件 | 识别类型 | 构建策略 |
|---------|---------|---------|
| `package.json` | Node.js | `npm install` → 识别 start 脚本 → `npm start` |
| `requirements.txt` | Python | `pip install -r requirements.txt` → `gunicorn app:app` |
| `pyproject.toml` | Python | `pip install .` → 识别入口点 |
| `pom.xml` | Java (Maven) | `mvn package` → `java -jar target/*.jar` |
| `build.gradle` | Java (Gradle) | `gradle build` → `java -jar build/libs/*.jar` |
| `go.mod` | Go | `go build -o app` → `./app` |
| `Dockerfile` | Docker | `nerdctl build` → 直接使用 |
| `docker-compose.yml` | 暂不支持 | 需要独立的多容器生命周期与版本回滚设计 |
| `index.html`（无后端特征） | 静态网站 | Nginx 托管 |

**Dockerfile 模板生成**：

Core 内置各语言的 Dockerfile 模板，根据识别结果填充变量：

```dockerfile
# Node.js 模板示例
FROM node:18-alpine
WORKDIR /app
COPY package*.json ./
RUN npm ci --production
COPY . .
EXPOSE {{.Port}}
CMD ["npm", "start"]
```

**构建流程**：
1. Core 将项目文件复制到 WSL2 文件系统（`\\wsl$\HomeServ\var\lib\homeserv\projects\{id}\`）
2. Core 通过 `wsl.exe -d HomeServ -- nerdctl build ...` 构建镜像
3. Core 通过 `wsl.exe -d HomeServ -- nerdctl run ...` 创建容器

### 1.3.8 容器网络隔离方案

**网络模型**：
- 在 WSL2 内创建 containerd 自定义网络 `homeserv_internal`
- 所有用户服务容器加入该网络
- 默认禁止容器间通信
- 用户显式配置"服务互联"时，开放指定容器间的网络访问
- 数据库容器仅在内网暴露端口

**端口分配**：
- Traefik 占用 80/443
- 用户服务不映射 WSL2 端口，全部通过 Traefik 路由
- 数据库端口仅在容器内部网络暴露

### 1.3.9 数据持久化方案

**Windows 端目录结构**：

```
%APPDATA%\HomeServ\
├── data\                        # SQLite 数据库
│   └── homeserv.db
├── config.yaml                  # 用户配置
└── logs\                        # 应用日志
```

**WSL2 端目录结构**：

```
/var/lib/homeserv/
├── projects/                    # 用户项目源码
│   └── {service-id}/
├── volumes/                     # 用户服务数据卷
│   └── {service-id}/
├── backups/                     # 数据库备份
│   └── {db-id}/
├── traefik/                     # Traefik 配置
│   ├── traefik.yml              # 静态配置
│   ├── acme.json                # SSL 证书存储
│   └── dynamic/                 # 动态路由配置
├── tunnels/                     # 穿透配置
│   └── cloudflared/
└── rootfs\                      # WSL2 实例 rootfs（首次安装时解压）
```

### 1.3.10 安装与首次运行方案

**分发方式**：
- 单个 `HomeServ.exe`（约 30-50MB），无需安装向导
- 首次双击运行时自动完成初始化

**首次运行流程**：

```
1. 检测 Windows 版本（需 Win10 1903+）
2. 检测 WSL2 功能是否启用
   ├─ 未启用 → 弹窗提示"需要启用 WSL2"，提供一键启用按钮
   │         → 执行 dism.exe /online /enable-feature ...
   │         → 提示重启电脑
   └─ 已启用 → 继续
3. 检测 WebView2 Runtime
   ├─ 未安装 → 静默下载安装 WebView2 Bootstrapper
   └─ 已安装 → 继续
4. 检测 HomeServ WSL2 实例
   ├─ 不存在 → 下载 Alpine rootfs + 运行时包（约 100MB）
   │         → wsl --import HomeServ ...
   │         → 在 WSL2 内安装 containerd + nerdctl + Traefik + cloudflared
   │         → 展示安装进度条
   └─ 已存在 → 继续
5. 启动 WSL2 实例内所有服务
6. 打开 WebView2 管理界面
7. 展示初始化向导（创建管理员账号 + 网络检测）
```

**WSL2 一键启用**：
- 使用 `dism.exe` 启用 `Microsoft-Windows-Subsystem-Linux` 和 `VirtualMachinePlatform`
- 设置 WSL2 为默认版本
- 需要管理员权限，弹 UAC 提示

**开机自启**：
- 注册到 `HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Run`
- 启动时最小化到托盘

### 1.3.11 Core 模块划分

| 模块 | 职责 | 关键依赖 |
|------|------|---------|
| **ProjectScanner** | 扫描项目特征文件，识别运行环境 | 文件系统 |
| **ImageBuilder** | 生成 Dockerfile，调用 nerdctl 构建镜像 | wsl.exe |
| **ContainerManager** | 容器生命周期管理（创建/启停/删除/资源限制） | wsl.exe + nerdctl |
| **RouteManager** | 管理 Traefik 动态配置，注册/注销路由 | 文件系统（wsl$路径） |
| **TunnelManager** | 管理 Cloudflare Tunnel 和 FRP 连接 | wsl.exe |
| **CertManager** | SSL 证书申请与续期协调 | Traefik |
| **ResourceManager** | 宿主机和容器资源采集与告警 | wsl.exe + Windows API |
| **BackupManager** | 数据库定时备份与恢复 | wsl.exe |
| **API Server** | REST API 服务，供 WebView2 UI 调用 | Gin/Echo |
| **WSL2Manager** | WSL2 实例生命周期管理 | wsl.exe |
| **RuntimeInstaller** | 首次运行时安装运行时组件 | 下载器 + wsl.exe |
| **TrayIcon** | 系统托盘图标与右键菜单 | Windows API (syscall) |

# **2. 接口设计**

## **2.1 总体设计**

- RESTful API，JSON 格式
- JWT 认证，所有接口（登录除外）需携带 Bearer Token
- API 前缀：`/api/v1/`
- API Server 监听 `127.0.0.1:{随机端口}`，仅本机可访问
- WebView2 加载 `http://127.0.0.1:{port}/index.html`
- 前端静态文件通过 Go embed.FS 嵌入二进制

## **2.2 接口清单**

### 认证

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/auth/setup` | 初始化管理员账号（仅首次） |
| POST | `/api/v1/auth/login` | 登录，返回 JWT |
| GET | `/api/v1/auth/status` | 查询系统是否已初始化 |

### 服务管理

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/services` | 列出所有服务 |
| POST | `/api/v1/services` | 创建并部署服务 |
| GET | `/api/v1/services/:id` | 获取服务详情 |
| PUT | `/api/v1/services/:id` | 更新服务配置 |
| DELETE | `/api/v1/services/:id` | 删除服务 |
| POST | `/api/v1/services/:id/start` | 启动服务 |
| POST | `/api/v1/services/:id/stop` | 停止服务 |
| POST | `/api/v1/services/:id/restart` | 重启服务 |
| GET | `/api/v1/services/:id/logs` | 获取服务日志（支持 SSE 流式） |
| GET | `/api/v1/services/:id/stats` | 获取服务资源使用 |

### 项目

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/projects/upload` | 上传项目压缩包 |
| POST | `/api/v1/projects/git` | 从 Git 仓库导入 |
| POST | `/api/v1/projects/scan` | 扫描项目识别类型 |

### 数据库

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/databases` | 列出所有数据库实例 |
| POST | `/api/v1/databases` | 创建数据库实例 |
| DELETE | `/api/v1/databases/:id` | 删除数据库实例 |
| POST | `/api/v1/databases/:id/backup` | 手动备份 |
| POST | `/api/v1/databases/:id/restore` | 从备份恢复 |
| GET | `/api/v1/databases/:id/backups` | 列出备份列表 |

### 域名与网络

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/endpoints` | 列出所有接入点 |
| POST | `/api/v1/endpoints` | 创建接入点（绑定域名） |
| DELETE | `/api/v1/endpoints/:id` | 删除接入点 |
| GET | `/api/v1/network/status` | 查询网络环境（IPv6/穿透状态） |

### 系统

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/system/info` | 系统信息（版本、运行时间） |
| GET | `/api/v1/system/resources` | 宿主机资源使用 |
| POST | `/api/v1/system/update` | 检查并执行系统更新 |
| GET | `/api/v1/system/alerts` | 获取告警列表 |
| GET | `/api/v1/system/runtime/status` | WSL2/容器运行时状态 |
| POST | `/api/v1/system/runtime/install` | 触发运行时安装/修复 |

# **4. 数据模型**

## **4.1 设计目标**

- 使用 SQLite 单文件数据库，零运维
- 数据模型与 spec 中定义的领域对象对齐
- 支持配置数据的导入导出

## **4.2 模型实现**

### users 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | UUID |
| username | TEXT | UNIQUE, NOT NULL | 用户名 |
| password_hash | TEXT | NOT NULL | bcrypt 哈希 |
| role | TEXT | NOT NULL, DEFAULT 'user' | admin / user |
| created_at | DATETIME | NOT NULL | 创建时间 |
| updated_at | DATETIME | NOT NULL | 更新时间 |

### services 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | UUID |
| name | TEXT | UNIQUE, NOT NULL | 服务名称 |
| project_type | TEXT | NOT NULL | nodejs/python/java/go/docker/static |
| runtime_version | TEXT | NOT NULL | 如 18, 3.11, 17 |
| status | TEXT | NOT NULL, DEFAULT 'deploying' | deploying/running/stopped/error/crashed |
| container_id | TEXT | | 容器 ID |
| image_id | TEXT | | 镜像 ID |
| port | INTEGER | NOT NULL | 服务监听端口 |
| memory_limit_mb | INTEGER | NOT NULL | 内存配额 MB |
| disk_limit_gb | INTEGER | NOT NULL | 磁盘配额 GB |
| cpu_limit | REAL | NOT NULL, DEFAULT 1.0 | CPU 核数限制 |
| project_source | TEXT | NOT NULL | upload / git |
| project_path | TEXT | NOT NULL | 项目存储路径（WSL2内） |
| git_url | TEXT | | Git 仓库地址 |
| git_branch | TEXT | | Git 分支 |
| auto_restart | BOOLEAN | NOT NULL, DEFAULT TRUE | 异常自动重启 |
| restart_count | INTEGER | NOT NULL, DEFAULT 0 | 重启计数 |
| health_check_type | TEXT | NOT NULL, DEFAULT 'tcp' | tcp/http |
| health_check_path | TEXT | NOT NULL, DEFAULT '/' | HTTP 检查路径 |
| health_check_expected_status | INTEGER | NOT NULL, DEFAULT 200 | HTTP 期望状态码 |
| health_check_timeout_seconds | INTEGER | NOT NULL, DEFAULT 3 | 单次检查超时 |
| health_check_interval_seconds | INTEGER | NOT NULL, DEFAULT 30 | 检查间隔 |
| health_check_failure_threshold | INTEGER | NOT NULL, DEFAULT 3 | 连续失败阈值 |
| disk_used_mb | REAL | NOT NULL, DEFAULT 0 | 容器可写层最近用量 |
| disk_quota_status | TEXT | NOT NULL, DEFAULT 'unknown' | ok/warning/exceeded/unknown |
| disk_checked_at | DATETIME | | 最近磁盘检查时间 |
| created_at | DATETIME | NOT NULL | 创建时间 |
| updated_at | DATETIME | NOT NULL | 更新时间 |

### environment_variables 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | UUID |
| service_id | TEXT | FK → services.id, NOT NULL | 所属服务 |
| key | TEXT | NOT NULL | 变量名 |
| value | TEXT | NOT NULL | 变量值（加密存储） |
| is_secret | BOOLEAN | NOT NULL, DEFAULT FALSE | 是否敏感 |

### endpoints 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | UUID |
| service_id | TEXT | FK → services.id, NOT NULL | 所属服务 |
| domain | TEXT | UNIQUE, NOT NULL | 域名 |
| domain_type | TEXT | NOT NULL | system / custom |
| tunnel_type | TEXT | NOT NULL | ipv6 / cloudflare / frp |
| ssl_status | TEXT | NOT NULL, DEFAULT 'pending' | pending/active/expiring/expired/failed |
| ssl_expires_at | DATETIME | | 证书过期时间 |

### databases 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | UUID |
| name | TEXT | UNIQUE, NOT NULL | 实例名称 |
| db_type | TEXT | NOT NULL | mysql/postgresql/redis/mongodb |
| db_version | TEXT | NOT NULL | 版本号 |
| container_id | TEXT | | 容器 ID |
| internal_host | TEXT | NOT NULL | 内网地址 |
| internal_port | INTEGER | NOT NULL | 内网端口 |
| disk_limit_gb | INTEGER | NOT NULL | 磁盘配额 |
| volume_path | TEXT | NOT NULL | 数据卷路径（WSL2内） |
| password_hash | TEXT | NOT NULL | 管理员密码哈希 |
| backup_enabled | BOOLEAN | NOT NULL, DEFAULT FALSE | 自动备份 |
| backup_cron | TEXT | | 备份 cron 表达式 |
| backup_retention | INTEGER | NOT NULL, DEFAULT 7 | 保留天数 |
| disk_used_mb | REAL | NOT NULL, DEFAULT 0 | 数据卷最近用量 |
| disk_quota_status | TEXT | NOT NULL, DEFAULT 'unknown' | ok/warning/exceeded/unknown |
| disk_checked_at | DATETIME | | 最近磁盘检查时间 |
| status | TEXT | NOT NULL, DEFAULT 'creating' | creating/running/stopped/error |
| created_at | DATETIME | NOT NULL | 创建时间 |
| updated_at | DATETIME | NOT NULL | 更新时间 |

### backups 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | UUID |
| database_id | TEXT | FK → databases.id, NOT NULL | 所属数据库 |
| file_path | TEXT | NOT NULL | 备份文件路径 |
| file_size_mb | REAL | NOT NULL | 文件大小 |
| status | TEXT | NOT NULL | success/failed |
| checksum_sha256 | TEXT | NOT NULL | 文件 SHA-256 |
| verification_status | TEXT | NOT NULL, DEFAULT 'pending' | pending/verified/failed |
| verified_at | DATETIME | | 最近完整性验证时间 |
| verification_error | TEXT | NOT NULL | 完整性验证错误 |
| drill_status | TEXT | NOT NULL, DEFAULT 'not_run' | not_run/running/passed/failed |
| drill_checked_at | DATETIME | | 最近恢复演练时间 |
| drill_error | TEXT | NOT NULL | 恢复演练错误 |
| created_at | DATETIME | NOT NULL | 创建时间 |

### alerts 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | UUID |
| service_id | TEXT | FK → services.id | 关联服务（可为空表示系统级） |
| level | TEXT | NOT NULL | warning/critical |
| message | TEXT | NOT NULL | 告警内容 |
| resolved | BOOLEAN | NOT NULL, DEFAULT FALSE | 是否已解决 |
| created_at | DATETIME | NOT NULL | 创建时间 |

### runtime_state 表

| 字段 | 类型 | 约束 | 说明 |
|------|------|------|------|
| id | TEXT | PK | 固定值 'singleton' |
| wsl2_installed | BOOLEAN | NOT NULL, DEFAULT FALSE | WSL2 实例是否已安装 |
| containerd_ready | BOOLEAN | NOT NULL, DEFAULT FALSE | containerd 是否就绪 |
| traefik_ready | BOOLEAN | NOT NULL, DEFAULT FALSE | Traefik 是否就绪 |
| runtime_version | TEXT | | 运行时包版本号 |
| last_check | DATETIME | | 最后一次运行时状态检查时间 |
