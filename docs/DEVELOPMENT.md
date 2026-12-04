# 开发与发布

[文档索引](README.md) · [系统架构](ARCHITECTURE.md) · [后端架构](backend/ARCHITECTURE.md) · [后端测试](backend/TEST.md) · [前端测试](frontend/TEST.md) · [启动说明](LAUNCHER.md)

本页维护 Rename Studio 的源码开发环境、前后端测试与检查方法、版本管理、自动发布、本地组包及故障处理流程，面向参与开发和发布的开发者与维护者。模块职责和代码边界见[系统架构](ARCHITECTURE.md)与[后端架构](backend/ARCHITECTURE.md)，前后端测试入口定位与编写约定见[前端测试](frontend/TEST.md)与[后端测试](backend/TEST.md)，发布版启动与运行参数见[启动说明](LAUNCHER.md)。以下依赖安装、测试、构建与启动命令由用户执行，AI 权限边界见[根级指令](../AGENTS.md#验证与交付)。

章节：[环境与开发启动](#环境与开发启动) · [测试与检查](#测试与检查) · [版本管理](#版本管理) · [发布流程](#发布流程) · [本地组包与检查](#本地组包与检查) · [失败与重跑](#失败与重跑)

## 环境与开发启动

需要以下基础工具：

| 工具 | 要求 |
| --- | --- |
| [Go](https://go.dev/doc/install) | 最低 Go 1.26.0，优先使用 Go 1.26 系列的最新补丁版本 |
| Node.js 与 npm | Node.js 22.12 或更新版本（CI 使用 Node.js 22），使用 npm 与锁文件安装依赖 |

Go 1.26 是最后支持 macOS 12 的 Go 版本；目标系统支持情况以实际运行验收为准，详见 [Go 1.26 平台说明](https://go.dev/doc/go1.26#ports)。以下后端与前端启动命令分别在仓库根目录新开的两个终端执行，示例使用 PowerShell，macOS 终端可执行相同命令。

### Go 后端

在仓库的 `backend/` 目录启动开发服务：

```powershell
cd backend
go run ./cmd/rename-studio
```

后端默认监听 `http://127.0.0.1:8000`。启动时按进程环境变量、`backend/.env`、仓库根目录 `.env` 的优先级读取配置；目录缓存参数读取 [cache.toml](../backend/cache.toml)，非法配置会阻止启动。

每个 Provider 的写入并发与最小间隔由 `backend/providers/*.toml` 中的 `[rename]` 表控制，所有连接共用所属 Provider 的额度。省略配置文件或字段时使用下列默认值，修改后重启服务生效，非法配置会阻止启动：

| Provider | 配置文件 | `max_concurrency` | `min_interval` |
| --- | --- | ---: | ---: |
| 本地 | [local.toml](../backend/providers/local.toml) | 10 | `0s` |
| OneDrive | [onedrive.toml](../backend/providers/onedrive.toml) | 2 | `200ms` |
| Google Drive | [google_drive.toml](../backend/providers/google_drive.toml) | 4 | `100ms` |

开发服务每次启动都会在仓库 `.runtime/logs/session-*/app.log` 创建日志会话，并在终端输出日志路径；新会话仅清理更早且已正常关闭的日志目录。需要记录 `DEBUG` 级日志时传入 `--debug`，需要关闭文件日志时传入 `--no-log`（也可通过环境变量 `RENAME_STUDIO_DEV_LOG_LEVEL` 设置为 `DEBUG` 或 `OFF`）：

```powershell
go run ./cmd/rename-studio --debug
go run ./cmd/rename-studio --no-log
```

### React 前端

在仓库的 `frontend/` 目录安装锁定依赖并启动开发服务器：

```powershell
cd frontend
npm ci
npm run dev
```

访问 [开发页面](http://localhost:5173)。Vite 将 `/api` 代理至 `http://127.0.0.1:8000` 并移除 `/api` 前缀；开发模式无需提前生成 `frontend/dist`。业务联调需要后端服务处于运行状态。

## 测试与检查

### 后端测试

日常 `go test` 默认使用 `!release` 构建标签，不依赖提前构建 `frontend/dist`。在仓库的 `backend/` 目录执行静态检查、单元测试与竞态检测：

```powershell
cd backend
go vet ./...
go test ./...
go test -race ./...
```

将 `./...` 替换为目标包路径（如 `./internal/rename/...`）并配合 `-run <模式>` 可缩小验证范围。Windows 运行竞态检测（`-race`）需要 `windows/amd64` 工具链、启用 cgo 并具备兼容的 C 编译器。涉及单二进制发布、内嵌静态资源或启动器变更时，按[本地组包与检查](#本地组包与检查)执行 `--smoke-check` 隔离冒烟检查。测试文件定位、编写约定与真实环境验收见[后端测试](backend/TEST.md)。

### 前端测试与 CI

在仓库的 `frontend/` 目录执行前端全量检查（覆盖翻译静态检查、Vitest、TypeScript 与 Vite 构建），或按需运行单个测试文件与纯翻译检查：

```powershell
cd frontend
npm run check
npm test -- <测试文件>
npm run i18n:check
```

脚本定义以 [package.json](../frontend/package.json) 为准。[Frontend CI](../.github/workflows/frontend-ci.yml) 在 PR 与手动触发时运行同一检查，由 [ci-scope](../frontend/scripts/ci-scope.mjs) 区分无关变更、纯翻译变更与完整检查。i18n 检查从后端的 [Provider 定义](../backend/internal/provider/builtin.json)与[规则定义](../backend/internal/rules/builtin.json)读取翻译键，并在 `backend/` 发生 PR 变更时执行完整前端检查。测试文件定位与编写约定见[前端测试](frontend/TEST.md)。

## 版本管理

本体版本由 [set-version.mjs](../scripts/set-version.mjs) 统一同步，支持正式版（`X.Y.Z`）以及预发布版（`X.Y.Z-alphaN`、`X.Y.Z-betaN`、`X.Y.Z-rcN`），并同步更新 `frontend/package.json`、`frontend/package-lock.json` 与 `backend/internal/app/app.go` 中的 `Version`。以下 `v1.0.0` 为示例，由维护者在仓库根目录执行并替换为目标版本：

```powershell
node scripts/set-version.mjs v1.0.0 --dry-run
node scripts/set-version.mjs v1.0.0
node scripts/set-version.mjs v1.0.0 --check
```

脚本仅负责同步与检查版本号，不执行提交、打标签或发布。浏览器扩展独立使用 `browser-vX.Y.Z` 标签与版本号，操作见[扩展开发](browser-extensions/DEVELOPMENT.md)。已公开版本不得覆盖或移动标签。

## 发布流程

发布操作由维护者按顺序执行，提交、分支推送、标签推送及公开权限遵守[项目 Git 权限](../AGENTS.md#git-权限)：

1. 在开发分支准备版本号与更新说明，运行 Go 后端检查与[前端测试](frontend/TEST.md)，确认通过后经审查合入 `main`。
2. 如需在打标签前试跑构建与冒烟检查，在 GitHub 仓库的 **Actions → Release → Run workflow** 手动触发 `workflow_dispatch`（可选填写试跑版本号）。手动运行仅上传 Workflow Artifact，不创建 GitHub Release。
3. 确认工作区干净、目标提交与 `node scripts/set-version.mjs vX.Y.Z --check` 结果一致后，为目标提交创建 `vX.Y.Z` 标签并推送标签，触发 [Release](../.github/workflows/release.yml)。普通分支推送不触发发布。
4. 工作流在 `ubuntu-latest` 校验语义化版本、提取 `HEAD` 提交时间戳作为统一 `SOURCE_DATE_EPOCH` 并构建前端，随后在 `windows-latest`（`windows/amd64` 产出 `.zip`）与 `macos-latest`（`darwin/arm64` 产出 `.app` 与 `.dmg`）原生 Runner 上运行 `go vet ./...`、`go test ./...` 与隔离冒烟打包，最后汇总校验全部 `.zip.sha256` / `.dmg.sha256`、生成统一 `checksums.txt` 并发布 GitHub Release（含 `-alpha`、`-beta`、`-rc` 后缀的版本自动标记为 **Pre-release**）。
5. 下载目标平台发布包（Windows `.zip` 或 macOS `.dmg`）与 `checksums.txt`，核对 SHA-256 校验和后，按[启动说明](LAUNCHER.md)在目标系统完成启动与业务验证。GitHub 自动附带的 Source code ZIP 不包含内嵌前端构建产物，最终用户应下载带平台名称的发布附件。

自动发布覆盖 Windows x64 与 macOS ARM64 两个目标平台；真实浏览器交互、OAuth 授权与本地文件改名仍由维护者在目标系统验证。浏览器扩展不随本体工作流发布，详见[扩展开发](browser-extensions/DEVELOPMENT.md#发布)。

## 本地组包与检查

单二进制发布版通过 `//go:embed` 将 `frontend/dist` 打入可执行文件；日常 `go test` 与 `go run` 使用默认 `!release` 构建标签，不依赖提前构建前端。

本地组包前，先在 `frontend/` 目录完成前端检查与构建：

```powershell
cd frontend
npm ci
npm run check
```

随后在 `backend/` 目录使用 [package-release](../backend/cmd/package-release/main.go) 打包并执行隔离冒烟测试（执行 `--smoke-check` 前须确保端口 `8000` 空闲）：

```powershell
cd ..\backend
go run ./cmd/package-release --skip-frontend --smoke-check --overwrite
```

常用打包选项如下（在 `backend/` 目录执行）：

| 场景 | 命令 | 说明 |
| --- | --- | --- |
| 仅构建本机二进制 | `go run ./cmd/package-release --skip-frontend --binary-only --overwrite` | 输出至 `dist/bin/Rename Studio.exe`（Windows）或 `dist/bin/rename-studio`（macOS / Linux） |
| 打包本机平台发布包 | `go run ./cmd/package-release --skip-frontend --smoke-check --overwrite` | 使用 `CGO_ENABLED=0` 编译 Go 二进制并注入 `Version`、`BuiltAt` 与 `GoVersion`；Windows 额外嵌入 `.syso`（图标、版本元数据与 `PerMonitorV2` Manifest）并以 `-H=windowsgui` 编译后产出固定时间戳 `.zip`，macOS 宿主机通过 `swiftc`（macOS 12.0+）、`codesign` 与 `hdiutil` 产出 `Rename Studio.app` 与 `.dmg` |
| 手动编译单二进制 | 先复制 `frontend/dist` 至 `backend/internal/webui/dist`，再执行 `go build -tags release -trimpath -o "Rename Studio.exe" ./cmd/rename-studio` | 构建完成后可删除 `backend/internal/webui/dist` 暂存目录（不含 `.syso` 图标与 GUI 子系统标志；完整 Windows 发布构建请使用 `package-release`） |

发布归档默认输出至 `dist/releases/`，包含平台归档（Windows `.zip`、macOS `.dmg`）、单包 `.sha256` 与汇总 `checksums.txt`；未传入 `--overwrite` 时拒绝覆盖已有产物。macOS `.app` 与 `.dmg` 组包必须在 macOS 宿主机运行（非 macOS 机器仅可使用 `--binary-only` 交叉编译纯 Go 二进制）。设置 `SOURCE_DATE_EPOCH` 环境变量可将构建时间与 ZIP 条目时间统一固定为指定 Unix 秒数。发布包不包含本地凭据、状态文件、运行日志或开发文档。

执行 `--smoke-check` 会以临时 `--data-dir` 与临时本地根目录启动独立进程（macOS 下直接运行 `Rename Studio.app/Contents/MacOS/rename-studio`），自动核对 `/health`、`/api/health`、`X-Rename-Studio-Instance`、`X-Rename-Studio-Version`、`Cache-Control: no-cache`、`/`、`/index.html`、`/api/rules`、`/api/storages`、`/api/app-settings`、未知路径 JSON 404、`app.log` 构建元信息与生命周期日志及信号优雅退出。跨平台组包后，仍须在目标平台验证实际启动与业务流程。

## 失败与重跑

- 构建或平台冒烟检查失败时，先排查工作流日志，不公开不完整产物。仅当故障由基础设施或网络临时异常引起且代码无需变更时，可重跑失败工作流。
- 发布上传中途失败后重跑时，工作流会复用既有标签并覆盖更新同标签附件；若需要修改代码或已公开版本存在缺陷，使用新版本号重新发布，不强推旧标签或替换已公开附件。
- 本地更新发布版前，先通过系统托盘 / 菜单栏（或终端模式下的 Ctrl+C）安全退出运行中的服务，再替换可执行文件，保留同目录的 `settings.json`、可选 `.env` 与 `.runtime/` 目录；详细运行与退出说明见[启动说明](LAUNCHER.md)。
