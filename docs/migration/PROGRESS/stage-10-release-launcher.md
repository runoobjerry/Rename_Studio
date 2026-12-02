# 阶段 10：单二进制发布与启动器

[迁移进度](index.md) · [启动与发布说明](../../LAUNCHER.md) · [迁移决策](../DECISIONS.md) · [开发与发布](../../DEVELOPMENT.md#本地组包与检查)

- **日期**：2026-12-01
- **状态**：已完成代码与静态核对，待用户运行验收

## 交付与证据

| 范围 | 交付与证据 |
| --- | --- |
| 内嵌 WebUI 与完整度校验 | 新增 [`internal/webui`](../../../backend/internal/webui/)：`webui_release.go`（`//go:build release`）内嵌 `all:dist` 静态资源，`webui_dev.go`（`//go:build !release`）保持常规 `go test` 与 `go run` 零前置构建依赖；[`check.go`](../../../backend/internal/webui/check.go) 与 [`check_test.go`](../../../backend/internal/webui/check_test.go) 在启动前核验 `index.html` 及其引用的本地脚本和样式文件存在且不越界。 |
| 静态资源托管与实例头 | 新增 [`internal/httpapi/static.go`](../../../backend/internal/httpapi/static.go) 并更新 [`internal/httpapi/server.go`](../../../backend/internal/httpapi/server.go) 与 [`server_test.go`](../../../backend/internal/httpapi/server_test.go)。支持 `WithStaticFS` 与 `WithInstanceMetadata`，提供 `/` 与 `/index.html` 直出（`Cache-Control: no-cache`）、静态资源固定 MIME 类型、`/` 非 `GET`/`HEAD` 返回 `405`、`/api/*` 未匹配路径隔离返回 JSON `404`，并在响应中附带 `X-Rename-Studio-Instance` 与 `/health` 专属 `X-Rename-Studio-Version`。 |
| 独立配置与生命周期复用 | 更新 [`internal/config/config.go`](../../../backend/internal/config/config.go) 与 [`config_test.go`](../../../backend/internal/config/config_test.go)，新增 `LoadStandalone` 忽略父目录 `.env` 并将 `FrontendOrigin` 与 `StorageRedirectURI` 锁定至 `http://localhost:8000`。更新 [`internal/app/app.go`](../../../backend/internal/app/app.go)、[`browser_windows.go`](../../../backend/internal/app/browser_windows.go)、[`browser_darwin.go`](../../../backend/internal/app/browser_darwin.go)、[`browser_other.go`](../../../backend/internal/app/browser_other.go) 与 [`app_test.go`](../../../backend/internal/app/app_test.go)，补充就绪探测、自动打开默认浏览器、`.runtime/session.json` 维护以及同目录运行中实例复用测试。 |
| 启动入口与信号控停 | 更新 [`cmd/rename-studio/main.go`](../../../backend/cmd/rename-studio/main.go)。提供 `--no-browser`、`--data-dir`、`--version` 参数；独立模式默认将数据与 `.runtime` 置于可执行文件同目录，通过 `Ctrl+C` / `SIGTERM` 安全退出，并在标准输入为字符设备（`os.ModeCharDevice`）且启动失败时提示按回车关闭。 |
| 单二进制打包与冒烟工具 | 新增 [`cmd/package-release`](../../../backend/cmd/package-release/)（`main.go`、`proc_windows.go`、`proc_other.go`、`main_test.go`），支持一键构建前端、暂存并清理嵌入资源、`CGO_ENABLED=0` 跨平台编译 `-tags release` 单二进制、生成带 Unix 可执行权限与 `.sha256` 的发布 ZIP（排除本地敏感与运行文件），以及本地隔离端口冒烟测试。 |
| 文档同步 | 更新 [`README.md`](../../../README.md)、[`docs/README.md`](../../README.md)、[`docs/ARCHITECTURE.md`](../../ARCHITECTURE.md)、[`docs/DEVELOPMENT.md`](../../DEVELOPMENT.md#本地组包与检查)、[`docs/migration/DECISIONS.md`](../DECISIONS.md)、[`docs/migration/ARCHITECTURE.md`](../ARCHITECTURE.md)、[`tasks.md`](tasks.md) 与 [`verifications.md`](verifications.md)，新增 [`docs/LAUNCHER.md`](../../LAUNCHER.md)。 |
| 静态检查 | 人工核对全部新增及修改 Go 文件的包导入、构建标签组合（`!release`/`release`、`windows`/`darwin`/`!windows && !darwin`）、`golang.org/x/sys` 对应版本 `v0.47.0` 的 `windows.ShellExecute` / `GenerateConsoleCtrlEvent` 签名、`waitForListenerReady` 与 `serveWithReady` 通道所有权以及参考仓库 `Rename_Studio` 未改动。 |
| 运行验收 | 待用户本地执行 `go test ./...`、`go test -race ./...`、`go vet ./...`、单二进制打包冒烟检查（`go run ./cmd/package-release --skip-frontend --smoke-check --overwrite`）、Windows/macOS 双击与重复启动复用、OAuth 弹窗与浏览器扩展全链路联调。 |
