# Scripts Specification

本文说明 `scripts/` 目录下脚本和相关模板文件的用途、典型调用方式以及主要返回语义。脚本路径均为仓库相对路径。

## 脚本总览

| 文件 | 用途 | 典型场景 |
| --- | --- | --- |
| `scripts/starter.sh` | 启动、停止或重启 Router 进程 | 本地运行、部署后拉起服务、进程重启 |
| `scripts/service.sh` / `scripts/service.ps1` | 安装、卸载和管理系统服务 | macOS、Linux、Windows 服务化运行 |
| `scripts/deploy.sh` | 构建前后端产物并替换部署目录中的 Router 二进制 | 单机部署或手工发布 |
| `scripts/package.sh` | 基于 Git tag 或远端 `main` 生成发布包 | 制作可分发版本包 |
| `scripts/health-check.sh` | 检查 Router 存活、就绪和依赖状态 | 部署验收、启动等待、故障排查 |
| `scripts/config_backup.sh` | 加密备份运行配置文件 | 版本升级成功后备份当前配置 |
| `scripts/upgrade.sh` | 通过 `copy-config` 阶段把当前配置复制到目标版本目录 | 新版本目录准备、配置迁移和升级钩子 |
| `scripts/sync.sh` | 将当前分支同步到上游分支并按配置推送 | Fork 仓库同步、日常开发同步 |
| `scripts/pr.sh` | 辅助安装 GitHub CLI 并创建 Pull Request | 从当前分支向上游提交 PR |
| `scripts/test_provider_latency.sh` | 测试 OpenAI 兼容接口的请求延迟 | 供应商链路连通性和延迟抽样 |

## 运行控制

### `scripts/starter.sh`

用于管理当前项目目录下的 Router 进程。

```bash
scripts/starter.sh start
scripts/starter.sh stop
scripts/starter.sh restart
```

主要行为：

- 默认执行 `start`。
- 启动 `build/router`，并将进程号写入 `run/router.pid`。
- 日志目录默认是 `logs/`，可通过 `ROUTER_LOG_DIR` 覆盖。
- 服务端口默认是 `3011`，可通过 `ROUTER_PORT` 覆盖。
- `ROUTER_MODE=gateway` 时使用 `config.gateway.yaml` 和独立 PID、日志目录。端口依次取 `ROUTER_PORT`、`gateway.port`、默认值 `18765`。启动前要求设置 Gateway 凭据环境变量，脚本会检查本地就绪状态。

### `scripts/service.sh` / `scripts/service.ps1`

用于将当前 Router 安装为系统级自动启动任务，或按需卸载。运行前需要先生成 `build/router`（Windows 为 `build/router.exe`）。

macOS 和 Ubuntu/Linux：

```bash
scripts/service.sh install
scripts/service.sh status
scripts/service.sh restart
scripts/service.sh stop
scripts/service.sh uninstall
```

macOS 使用当前用户的 `launchd` LaunchAgent；Linux 使用 `systemd`，安装和卸载时可能需要 `sudo`。Windows PowerShell：

```powershell
.\scripts\service.ps1 install
.\scripts\service.ps1 status
.\scripts\service.ps1 restart
.\scripts\service.ps1 stop
.\scripts\service.ps1 uninstall
```

Windows 使用任务计划程序托管控制台进程，并配置登录时启动和失败重试。它不依赖额外的 NSSM 或第三方服务包装器。

可通过环境变量覆盖默认配置：

- `ROUTER_SERVICE_NAME`：服务或任务名。默认 `cluster` 为 macOS/Linux `yeying-router-localhost`、Windows `YeyingRouter`；`api`、`worker` 和 `gateway` 使用带模式后缀的服务名。
- `ROUTER_BINARY`：Router 可执行文件路径。
- `ROUTER_MODE`：运行模式，默认 `cluster`。设置为 `gateway` 后，服务脚本读取 `config.gateway.yaml` 中的监听端口，显式设置 `ROUTER_PORT` 时覆盖文件配置。
- `ROUTER_CONFIG`：配置文件路径。未指定时 Gateway 使用 `config.gateway.yaml`，其他模式使用 `config.yaml`。
- `ROUTER_PORT`：监听端口，默认 Router API 为 `3011`，Gateway 为 `18765`。
- `ROUTER_LOG_DIR`：日志目录，默认项目目录下的 `logs/`，分离模式各自使用子目录。
- `ROUTER_SERVICE_USER`：Linux systemd 运行用户，默认当前用户。
- `ROUTER_ENV_FILE`：macOS/Linux 服务安装时载入环境变量的绝对路径。Gateway 安装需要此文件，状态检查和卸载不需要。文件只接受 Gateway 的共享令牌和 Anthropic、OpenAI、Gemini API Key 等 `KEY=value` 凭据字段，不会作为 Shell 脚本执行。

Gateway 需要至少一个厂商 API Key，以及至少 32 字节的 `ROUTER_GATEWAY_SHARED_TOKEN`。API Key 可通过 `ROUTER_GATEWAY_UPSTREAM_API_KEY`（Anthropic）、`ROUTER_GATEWAY_OPENAI_API_KEY` 或 `ROUTER_GATEWAY_GEMINI_API_KEY` 设置。Linux/macOS 服务通过环境文件注入凭据，Windows 任务使用已持久化的用户或机器环境变量。Gateway 只监听回环地址，不需要 PostgreSQL 或 Redis。

## 打包与升级

### `scripts/package.sh`

用于生成发布包。

```bash
scripts/package.sh
scripts/package.sh v1.2.3
```

主要行为：

- 不传 tag 时，拉取远端 `origin/main`，并基于当前最大语义化 tag 自动生成下一个 patch tag。
- 传入 `v<major>.<minor>.<patch>` 时，基于指定 tag 打包。
- manifest 分别记录 `router` service 与 `router-web` static；两者可独立部署、升级和回滚。
- 发布包输出到 `output/` 目录。
- 服务二进制默认编译为 `linux/amd64`，可设置 `GOOS` 和 `GOARCH` 交叉编译；`GOOS=windows` 时包内文件名为 `build/router.exe`。

常用环境变量：

- `AUTO_BUILD=false`：跳过自动构建，使用已有构建产物。
- `PACKAGE_REMOTE`：指定远端名称，默认 `origin`。
- `KEEP_STAGE=1`：保留打包临时目录。

### `scripts/upgrade.sh` 的配置复制与迁移阶段

用于升级过程中把当前版本配置复制到目标版本目录。

```bash
bash scripts/upgrade.sh copy-config <current-dir> /opt/deploy/router-v1.2.3
```

主要行为：

- 必须传入一个目标目录的全路径。
- 将当前目录中的 `config.yaml` 和 `config.gateway.yaml`（存在时）复制到目标目录。
- 直接替换目标目录中的同名配置文件，不创建备份。
- `ROUTER_MODE=gateway` 时，`post-copy` 阶段跳过数据库迁移。其他模式仍运行 `scripts/migrate.sh`。
- 返回值 `0` 表示复制成功；参数错误、目标目录不存在或源配置不存在时返回非 `0`。

## 配置备份

### `scripts/config_backup.sh`

用于加密备份运行配置，通常在版本升级成功后触发，用于保存当前运行配置。

```bash
scripts/config_backup.sh
```

主要行为：

- 读取 `/data/${MODULE_NAME}/backup.conf` 中的备份开关、文件名前缀和后缀配置。脚本会参考当前部署目录名推导 `MODULE_NAME`：当目录名匹配 `name-v<version>-<7位hash>` 时，使用去掉版本后缀后的 `name`；例如当前部署目录为 `router-v0.0.143-61330cf` 时，实际读取 `/data/router/backup.conf`。
- 将项目根目录下存在的 `config.yaml`、`config.gateway.yaml` 复制到临时目录。至少需要一个配置文件。
- Gateway 的服务凭据环境文件不包含在此备份中，需要单独保护并备份。
- 如果存在 `/etc/nginx/conf.d/router.conf` 或 `/etc/nginx/conf.d/test-router.conf`，也会复制到临时目录并与 `config.yaml` 同级打包。
- 使用 `gpg` 和 `/data/${MODULE_NAME}/.passphrase-file` 生成加密备份文件。
- 备份文件名仍使用当前部署目录名，便于区分不同版本生成的备份包。
- 备份文件默认写入 `/opt/backup`。
- 若目标备份文件已经存在，脚本会跳过并返回 `255`。

相关文件：

- `scripts/backup.conf.template`：备份配置模板，运行环境中的实际配置文件位于 `/data/${MODULE_NAME}/backup.conf`。
- `scripts/.passphrase-file.template`：加密口令文件模板，运行环境中的实际口令文件位于 `/data/${MODULE_NAME}/.passphrase-file`，需要存在且非空。

## 健康检查

### `scripts/health-check.sh`

用于检查 Router 的运行状态和依赖可用性。

```bash
scripts/health-check.sh --level readiness
scripts/health-check.sh --level all --format json
scripts/health-check.sh --wait 30 --base-url http://localhost:3011
```

主要检查层级：

- `liveness`：进程或 HTTP 服务是否存活。
- `ROUTER_MODE=gateway` 时，默认使用 `config.gateway.yaml` 和其中的监听端口，支持 `ROUTER_CONFIG` 与 `ROUTER_PORT` 覆盖，依赖检查仅核验 Gateway 配置，不检查 PostgreSQL、Redis 或 Billing 服务。
- `readiness`：服务是否达到可接流量状态。
- `dependency`：检查配置文件、PostgreSQL、Redis 和 Billing 等依赖。
- `all`：执行全部检查。

常用参数：

- `--timeout <seconds>`：单项检查超时时间。
- `--retries <count>`：失败后的重试次数。
- `--interval <seconds>`：重试或等待间隔。
- `--format text|json`：输出格式。
- `--config <path>`：指定配置文件路径。
- `--base-url <url>`：指定 Router 访问地址。
- `--component <name>`：只执行指定组件检查，可重复传入。
- `--wait <seconds>`：在给定时间内等待检查通过。

## 开发协作

### `scripts/sync.sh`

用于同步当前 Git 分支到上游仓库对应分支。

```bash
scripts/sync.sh
AUTO_PUSH=false scripts/sync.sh
```

主要行为：

- 校验当前目录是 Git 仓库且当前分支不是游离 `HEAD`。
- 自动检查 `origin` 和 `upstream` 远端。
- 若缺少 `upstream`，按默认规则提示添加。
- 要求工作区干净，避免 rebase 时覆盖本地改动。
- 默认同步完成后推送到 `origin/<current-branch>`。

### `scripts/pr.sh`

用于辅助创建 GitHub Pull Request。

```bash
scripts/pr.sh
```

主要行为：

- 检查并在支持的系统上尝试安装 GitHub CLI `gh`。
- 基于当前分支、`origin` 和上游仓库创建 PR。
- 支持交互模式和非交互模式。

常用环境变量：

- `AUTO_PUSH=false`：创建 PR 前不自动推送当前分支。
- `INTERACTIVE=false`：使用非交互模式。
- `AUTO_FILL_PR=true`：非交互模式下使用最近提交信息填充 PR 标题和描述。
- `PR_TITLE`、`PR_BODY`：非交互模式下手工指定 PR 标题和描述。

## 测试辅助

### `scripts/test_provider_latency.sh`

用于测试 OpenAI 兼容接口的请求耗时。

```bash
scripts/test_provider_latency.sh <domain> <key> <count> [model]
```

主要行为：

- 请求 `https://<domain>/v1/chat/completions`。
- 默认模型是 `gpt-3.5-turbo`。
- 输出每次请求的 HTTP 状态码和耗时。
- 最终输出平均耗时和标准差。

## 支持文件

| 文件 | 用途 |
| --- | --- |
| `scripts/backup.conf.template` | `config_backup.sh` 的配置模板，控制是否备份、备份文件名前缀和后缀；实际运行配置位于 `/data/${MODULE_NAME}/backup.conf`。 |
| `scripts/.passphrase-file.template` | GPG 对称加密口令文件模板；实际运行口令位于 `/data/${MODULE_NAME}/.passphrase-file`。 |

## 返回值约定

除单独说明外，脚本遵循常见 Shell 约定：

- `0`：执行成功。
- 非 `0`：参数错误、依赖缺失、检查失败或执行失败。

特殊返回值：

- `scripts/config_backup.sh`：当备份文件已存在并跳过时，返回 `255`。
- `scripts/upgrade.sh copy-config`：复制成功时返回 `0`，失败时返回非 `0`，供统一升级器调用判断。
