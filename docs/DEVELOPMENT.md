# 开发环境

[文档索引](README.md) · [Go 后端架构](migration/ARCHITECTURE.md) · [阶段进度](migration/PROGRESS.md)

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

在同一终端启动服务。首次运行 Go 命令时会按 `go.mod` 和 `go.sum` 获取依赖。Windows 运行 race detector 需要启用 cgo 并具备兼容的 C 编译器。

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

### React 前端

从仓库根目录打开另一个终端。安装依赖后可执行前端静态检查、测试、构建和 Vite 开发预览。

```powershell
cd frontend
npm ci
npm run check
npm run dev
```

Vite 默认使用 `http://localhost:5173`，并将 `/api` 代理到 `http://127.0.0.1:8000`，转发时移除前缀。业务联调需要可用的后端服务，具体检查见[前端测试](frontend/TEST.md)。浏览器扩展使用自己的锁文件和构建命令，见[扩展开发](browser-extensions/DEVELOPMENT.md)。
