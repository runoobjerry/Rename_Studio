# 开发与发布

[开发文档索引](README.md) · [系统架构](ARCHITECTURE.md) · [后端架构](backend/ARCHITECTURE.md) · [后端测试](backend/TEST.md) · [前端测试](frontend/TEST.md) · [发布包启动与日志](LAUNCHER.md)

章节：[环境与开发启动](#环境与开发启动) · [测试与检查](#测试与检查) · [版本管理](#版本管理) · [本地组包与检查](#本地组包与检查) · [发布流程](#发布流程) · [失败与重跑](#失败与重跑)

## 环境与开发启动

| 工具 | 要求 |
| --- | --- |
| [Go](https://go.dev/doc/install) | 最低 Go 1.26.0（Go 1.26 是最后支持 macOS 12 的版本，见 [Go 1.26 平台说明](https://go.dev/doc/go1.26#ports)） |
| Node.js 与 npm | Node.js 22.12 或更新版本（CI 使用 Node.js 22），使用 npm 按锁文件安装依赖 |

### Go 后端

在 `backend/` 目录启动开发服务：

```powershell
cd backend
go run ./cmd/rename-studio
```

后端默认监听 `http://127.0.0.1:8000`。配置优先级为进程环境变量 > `backend/.env` > 仓库根目录 `.env`。目录缓存参数在 [cache.toml](../backend/cache.toml) 配置，各 Provider 的写入并发与最小间隔（`max_concurrency`、`min_interval`）在 `backend/providers/*.toml` 的 `[rename]` 表配置（见 [local.toml](../backend/providers/local.toml)、[onedrive.toml](../backend/providers/onedrive.toml)、[google_drive.toml](../backend/providers/google_drive.toml)、[baidu_netdisk.toml](../backend/providers/baidu_netdisk.toml)）；修改 TOML 后需重启生效，非法配置会阻止启动。

开发模式将日志写入仓库根目录 `.runtime/logs/session-*/app.log` 并在终端输出路径。可通过 `--debug` / `--no-log` 或环境变量 `RENAME_STUDIO_DEV_LOG_LEVEL`（`DEBUG` / `OFF`）调整日志级别，其余参数与保留策略见[发布包启动与日志](LAUNCHER.md)。

### React 前端

在 `frontend/` 目录安装依赖并启动开发服务器：

```powershell
cd frontend
npm ci
npm run dev
```

开发服务器地址为 [http://localhost:5173](http://localhost:5173)，Vite 会将 `/api` 代理至 `http://127.0.0.1:8000`；开发模式无需提前构建 `frontend/dist`。

## 测试与检查

### 后端测试

日常 `go vet` 与 `go test` 默认使用 `!release` 标签，不依赖 `frontend/dist`。在 `backend/` 目录执行：

```powershell
cd backend
go vet ./...
go test ./...
go test -race ./...
```

局部验证可替换为目标包路径并配合 `-run <正则>`；Windows 运行 `-race` 需要 `windows/amd64` 工具链、cgo 与兼容 C 编译器。涉及单二进制打包或启动器变更时按[本地组包与检查](#本地组包与检查)运行 `--smoke-check`，测试文件定位与真机验收见[后端测试与验收](backend/TEST.md)。

### 前端测试与 CI

在 `frontend/` 目录执行：

```powershell
cd frontend
npm run check          # 全量检查：i18n:check + test + build
npm test -- <测试文件>  # 单个测试文件
npm run i18n:check     # 仅校验翻译与元数据
```

脚本定义见 [package.json](../frontend/package.json)。[Frontend CI](../.github/workflows/frontend-ci.yml) 由 [ci-scope.mjs](../frontend/scripts/ci-scope.mjs) 按 PR 变更范围在跳过、仅 `i18n:check` 与完整检查间分流（涉及 `backend/` 变更时运行完整检查）。测试定位与编写约定见[前端测试](frontend/TEST.md)。

## 版本管理

本体版本由 [set-version.mjs](../scripts/set-version.mjs) 统一同步（支持 `X.Y.Z` 及 `-alphaN` / `-betaN` / `-rcN`，可选 `v` 前缀），更新 `frontend/package.json`、`frontend/package-lock.json` 与 `backend/internal/app/app.go` 中的 `Version`。在仓库根目录执行（以 `v1.0.0` 为例）：

```powershell
node scripts/set-version.mjs v1.0.0 --dry-run
node scripts/set-version.mjs v1.0.0
node scripts/set-version.mjs v1.0.0 --check
```

脚本只修改版本字段，不执行 Git 提交或打标签。浏览器扩展独立管理版本号，见[浏览器扩展开发](browser-extensions/DEVELOPMENT.md)。

## 本地组包与检查

发布版通过 `//go:embed` 内嵌 `frontend/dist`，由 [package-release](../backend/cmd/package-release/main.go) 构建与打包。执行 `--smoke-check` 前须保证 `127.0.0.1:8000` 空闲：

```powershell
cd frontend
npm ci
npm run check
cd ../backend
go run ./cmd/package-release --skip-frontend --smoke-check --overwrite
```

若已安装前端依赖，也可在 `backend/` 省略 `--skip-frontend` 自动构建前端。常用构建方式（在 `backend/` 目录执行）：

| 场景 | 命令 | 说明 |
| --- | --- | --- |
| 仅构建本机二进制 | `go run ./cmd/package-release --skip-frontend --binary-only --overwrite` | 输出至仓库根目录 `dist/bin/` |
| 打包本机平台发布包 | `go run ./cmd/package-release --skip-frontend --smoke-check --overwrite` | 输出归档与校验文件至仓库根目录 `dist/releases/`，并运行隔离冒烟验证 |
| 手动编译单二进制 | `go build -tags release -trimpath -o "Rename Studio.exe" ./cmd/rename-studio` | 需先复制 `frontend/dist` 至 `backend/internal/webui/dist`（构建后可删除）；不含 Windows 资源及版本注入 |

常用参数：`--platform`（`host` / `windows` / `macos` / `linux` / `all`）、`--version`、`--output`（默认仓库根目录 `dist/`）、`--overwrite`；环境变量 `SOURCE_DATE_EPOCH` 可固定构建与 ZIP 时间戳，`MACOS_CODESIGN_IDENTITY` 可指定 macOS 签名身份。macOS `.app` 与 `.dmg` 必须在 macOS 宿主机打包，非 macOS 主机仅可用 `--binary-only` 交叉编译 Go 二进制。

## 发布流程

1. 在开发分支同步版本号、更新发布说明并完成前后端检查，经审查合入 `main`。
2. 可选试跑：在 GitHub 仓库的「Actions → Release → Run workflow」触发 `workflow_dispatch`（仅生成 Workflow Artifact，不发布 Release）。
3. 确认工作区干净且 `node scripts/set-version.mjs vX.Y.Z --check` 通过后，为 `main` 目标提交创建并推送 `vX.Y.Z` 标签触发发布（普通分支推送不触发）。
4. [release.yml](../.github/workflows/release.yml) 构建前端并在 Windows x64 与 macOS ARM64 Runner 上执行 `go vet`、`go test` 与 `--smoke-check` 组包，汇总 `checksums.txt` 后发布 GitHub Release（预发布后缀自动标为「Pre-release」）。
5. 下载平台归档与 `checksums.txt` 校验 SHA-256，并在目标系统完成启动、OAuth 授权、浏览器交互与本地改名验收。GitHub 自动生成的 Source code 归档不含预构建前端。

浏览器扩展不随本体工作流发布，详见[浏览器扩展开发](browser-extensions/DEVELOPMENT.md#发布)。

## 失败与重跑

- 构建或冒烟检查失败时先排查工作流日志；仅在故障由基础设施或网络临时异常引起且代码无需修改时重跑失败任务。
- 上传 Release 资产中途失败后重跑会覆盖更新同标签附件；若需修改代码或已公开版本存在缺陷，使用新版本号重新发布，不得移动或强推已公开标签。
