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

安装 Go 后重新打开终端，从仓库根目录执行以下命令。当前可确认 Go 可用及模块可识别。

```powershell
go version
cd backend
go list -m
```

`go list -m` 应输出 `github.com/runoobjerry/Rename_Studio_Go/backend`。当前模块只有目录骨架。加入 Go 包后，在 `backend/` 执行后端验收。

```powershell
go test ./...
go test -race ./...
go vet ./...
```

### React 前端

从仓库根目录打开另一个终端。安装依赖后可执行前端静态检查、测试、构建和 Vite 开发预览。

```powershell
cd frontend
npm ci
npm run check
npm run dev
```

Vite 默认使用 `http://localhost:5173`，并将 `/api` 代理到 `http://127.0.0.1:8000`，转发时移除前缀。业务联调需要可用的后端服务，具体检查见[前端测试](frontend/TEST.md)。浏览器扩展使用自己的锁文件和构建命令，见[扩展开发](browser-extensions/DEVELOPMENT.md)。
