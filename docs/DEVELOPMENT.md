# 开发环境

[文档索引](README.md) · [Go 后端架构](migration/ARCHITECTURE.md) · [阶段进度](migration/PROGRESS/index.md)

| 工具 | 要求 |
| --- | --- |
| Git | 用于管理目标仓库及读取相邻的 Python 基线 |
| [Go](https://go.dev/doc/install) | 最低 Go 1.26.0，优先使用 Go 1.26 系列的最新补丁版本 |
| Node.js 和 npm | Node.js 22.12 或更新版本，使用 npm 和各自的锁文件安装依赖 |

Go 1.26 是最后支持 macOS 12 的 Go 版本。目标系统支持情况以迁移后的实测为准。[Go 1.26 平台说明](https://go.dev/doc/go1.26#ports)

## 环境与开发启动

以下命令由用户在目标仓库执行，示例使用 PowerShell，macOS 的终端可使用相同命令。

### Go 后端

在 Go 仓库根目录打开终端，进入模块目录，运行后端检查。

```powershell
go version
cd backend
go test ./...
go test -race ./...
go vet ./...
```

在同一终端启动服务。首次运行 Go 命令时会按 `go.mod` 和 `go.sum` 获取依赖。Windows 运行 race detector 需要 `windows/amd64` 工具链、启用 cgo，并具备兼容的 C 编译器。

```powershell
go run ./cmd/rename-studio
```

在另一个 PowerShell 终端核对响应。

```powershell
curl.exe -i http://127.0.0.1:8000/health
curl.exe -i http://127.0.0.1:8000/api/storage-providers
curl.exe -i -X POST http://127.0.0.1:8000/health
curl.exe -i http://127.0.0.1:8000/providers
```

macOS 使用 `curl`。健康检查应返回 HTTP 200、`{"status":"ok"}` 和 `X-Request-ID`。Provider 列表按 `local`、`onedrive`、`google_drive` 排列。后两项分别应返回 HTTP 405 和 HTTP 404，JSON 的 `detail` 分别为 `Method Not Allowed` 和 `Not Found`。请求体校验和 HTTP 500 脱敏通过 `httpapi` 包的测试路由验收。

从 `backend/` 启动时，服务按进程环境、`backend/.env`、仓库根目录 `.env` 的优先级读取设置。可配置字段见[迁移说明](migration/MIGRATION.md#兼容配置与用户状态)。[cache.toml](../backend/cache.toml) 设置目录缓存参数，非法配置会阻止启动。此阶段仅解析 `settings.json` 的路径，状态文件由后续连接模块管理。

普通日志写入仓库的 `.runtime/logs/session-*/app.log`。使用 `go run ./cmd/rename-studio --debug` 记录 Debug 事件，使用 `--no-log` 关闭文件日志。也可设置 `RENAME_STUDIO_DEV_LOG_LEVEL=DEBUG` 或 `OFF`。按 Ctrl+C 停止服务，正常关闭的会话会生成 `.closed` 标记。新会话保留最近的 9 个其他会话，只清理更早、已关闭且内容符合预期的日志目录。日志目录不可用时，终端提示异常，HTTP 服务仍可启动。

### 规则引擎验收

在 Go 仓库的 `backend/` 运行规则和 HTTP 测试。规则测试使用[共享样本](../backend/internal/rules/testdata/compatibility.json)，覆盖有序规则链、Unicode、扩展名、编号、配置错误和条目顺序。HTTP 测试检查 `/rules` 和 `/api/rules` 的响应及规则顺序。

```powershell
go test ./internal/rules ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

从同一目录核对参考仓库的提交。`git rev-parse` 输出应与[固定基线](migration/MIGRATION.md#python-参考基线)一致，`git diff` 不应输出参考后端的改动。使用已安装基线后端依赖的 Python 3.12 及以上解释器运行对照脚本，必要时用解释器的完整路径替换 `python`。脚本调用基线的规则注册表和规则引擎，比较同一份样本中的文件名、错误和规则定义。`-B` 禁止生成字节码缓存。运行只需要样本和规则代码。

```powershell
git -C ../../Rename_Studio rev-parse HEAD
git -C ../../Rename_Studio diff HEAD -- backend
python -B internal/rules/testdata/check_python.py ../../Rename_Studio
```

在 Go 仓库的 `frontend/` 运行 `npm run i18n:check`，核对注册规则所需的翻译键。完整前端检查使用 `npm run check`。

### 存储管理与持久化验收

在 Go 仓库的 `backend/` 运行状态仓储、Provider 校验、存储管理器（含并发与互斥测试）和 HTTP 测试。

```powershell
go test -v ./internal/statefile ./internal/provider ./internal/storage ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

使用隔离的 `STORAGE_STATE_FILE` 和 `LOCAL_STORAGE_ROOT` 启动服务，避免改动本地正式配置，再在另一个 PowerShell 终端核对连接与应用设置接口。

```powershell
$env:STORAGE_STATE_FILE = "$env:TEMP\rename-studio-test-settings.json"
$env:LOCAL_STORAGE_ROOT = "$env:TEMP\rename-studio-test-root"
go run ./cmd/rename-studio
```

```powershell
curl.exe -i http://127.0.0.1:8000/api/storages
curl.exe -i -X POST http://127.0.0.1:8000/api/storages -H "Content-Type: application/json" -d '{"provider_type":"google_drive","name":"Test GD","config":{},"client_secret":"test-secret"}'
curl.exe -i http://127.0.0.1:8000/api/app-settings
curl.exe -i -X PATCH http://127.0.0.1:8000/api/app-settings -H "Content-Type: application/json" -d '{"language":"zh-CN","theme":"dark"}'
curl.exe -i -X DELETE http://127.0.0.1:8000/api/storages/default-local
curl.exe -i -X POST http://127.0.0.1:8000/api/app-settings/factory-reset
```

预期结果：首次启动生成 `default-local` 与默认偏好；创建 `google_drive` 返回 HTTP 201 且响应不含 `test-secret`；`PATCH /api/app-settings` 返回更新后的偏好；删除 `default-local` 返回 HTTP 422 `DEFAULT_CONNECTION_DELETE_FORBIDDEN`；`POST /api/app-settings/factory-reset` 返回默认偏好并移除测试连接与凭据。验收后可删除临时状态文件与目录。

### React 前端

从仓库根目录打开另一个终端。安装依赖后可执行前端静态检查、测试、构建和 Vite 开发预览。

```powershell
cd frontend
npm ci
npm run check
npm run dev
```

Vite 默认使用 `http://localhost:5173`，并将 `/api` 代理到 `http://127.0.0.1:8000`，转发时移除前缀。业务联调需要可用的后端服务，具体检查见[前端测试](frontend/TEST.md)。浏览器扩展使用自己的锁文件和构建命令，见[扩展开发](browser-extensions/DEVELOPMENT.md)。
