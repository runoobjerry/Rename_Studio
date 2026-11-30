# 阶段 08：OneDrive Provider 支持

[迁移进度](index.md) · [系统架构](../../ARCHITECTURE.md#云盘请求基础能力与云端-provider) · [Go 后端架构](../ARCHITECTURE.md#provider-与发布) · [OneDrive 验收](../../DEVELOPMENT.md#onedrive-provider-与-oauth-验收)

- **日期**：2026-11-29
- **状态**：已通过用户验收并提交

## 交付与证据

| 范围 | 交付与证据 |
| --- | --- |
| 云盘共用请求基础能力 | 新增 [`internal/provider/cloud/policy.go`](../../../backend/internal/provider/cloud/policy.go)、[`internal/provider/cloud/errors.go`](../../../backend/internal/provider/cloud/errors.go)、[`internal/provider/cloud/oauth.go`](../../../backend/internal/provider/cloud/oauth.go) 与 [`internal/provider/cloud/client.go`](../../../backend/internal/provider/cloud/client.go)。提供禁用自动重定向（`http.ErrUseLastResponse`）和响应体字节上限的 HTTP 客户端、`MaxRetries = 3` 重试预算（`RetryBudget`）、并发安全的连接级只延不缩冷却门（`ConnectionCooldown`）、`Retry-After` 解析（数值秒与 HTTP 日期）与指数退避；基于 `golang.org/x/oauth2`（强制 `AuthStyleInParams` + 注入禁用重定向的 `oauth2.HTTPClient`）封装 PKCE、单次不重试的授权码交换与令牌刷新及 `RetrieveError` 脱敏分类；提供将账号响应解码到 Provider 指定的 JSON 结构、读写区分故障边界（写操作遇传输错误/408/5xx 返回 `RENAME_OUTCOME_UNKNOWN`）、401 自动触发 Token 刷新与脱敏请求日志。 |
| OneDrive OAuth 与名称校验 | 新增 [`internal/provider/onedrive/auth.go`](../../../backend/internal/provider/onedrive/auth.go) 与 [`internal/provider/onedrive/name_validation.go`](../../../backend/internal/provider/onedrive/name_validation.go)。实现 Microsoft `consumers` 租户 OAuth 2.0 PKCE 授权、`prompt=select_account`、Graph `/v1.0/me` 稳定账号 ID 核验、先落盘后发布内存态的提交保护（失败保留既有会话）、`refreshMu` 并发单次刷新合并、刷新吊销清理（允许在重命名占用期间提交）与临时失败保留；实现 OneDrive 保留名、前缀、根级 `forms`、目录受限前缀及 400 字符解码路径校验。 |
| OneDrive Graph 客户端与驱动 | 新增 [`internal/provider/onedrive/client.go`](../../../backend/internal/provider/onedrive/client.go)、[`internal/provider/onedrive/driver.go`](../../../backend/internal/provider/onedrive/driver.go) 与 [`internal/provider/onedrive/definition.go`](../../../backend/internal/provider/onedrive/definition.go)。使用强类型 Graph 结构体与表格化错误映射提取嵌套 `innerError` 错误码；写操作保留单批上限 20、写并发 2 的 `$batch` 与子响应 429 冷却延长及含未知子项不重发保护，`GetMetadataMany` 简化为并发度 3 的直接 `GetMetadata` 读取；覆盖 `verify` / 父提示 / 缓存目标 / 实时祖先四种目录读取模式、RFC 3986 路径段编码、同源路径与去重分页校验。 |
| 装配与授权 HTTP 路由 | 新增 [`internal/httpapi/auth_handlers.go`](../../../backend/internal/httpapi/auth_handlers.go)，更新 [`internal/provider/builtin.go`](../../../backend/internal/provider/builtin.go)、[`internal/httpapi/server.go`](../../../backend/internal/httpapi/server.go) 与 [`internal/app/app.go`](../../../backend/internal/app/app.go)。在根路径与 `/api` 同时挂载 `GET /storages/{storage_id}/auth/status`、`POST /storages/{storage_id}/auth/start`、`DELETE /storages/{storage_id}/auth/session` 与 `GET /auth/storage/callback`（HTTP 200/400 HTML，安全转义 `postMessage` 载荷与目标 origin），将 `STORAGE_REDIRECT_URI` 与日志器注入 Provider 注册表与 HTTP 服务。 |
| 单元、并发与 HTTP 测试 | 新增 [`internal/provider/cloud/cloud_test.go`](../../../backend/internal/provider/cloud/cloud_test.go)、[`internal/provider/onedrive/auth_test.go`](../../../backend/internal/provider/onedrive/auth_test.go)、[`internal/provider/onedrive/driver_test.go`](../../../backend/internal/provider/onedrive/driver_test.go) 与 [`internal/httpapi/auth_test.go`](../../../backend/internal/httpapi/auth_test.go)，更新 [`internal/provider/builtin_test.go`](../../../backend/internal/provider/builtin_test.go)。覆盖共用重试预算与冷却延长、禁止重定向防凭据泄露、Microsoft OAuth 全矩阵与并发单次刷新、Graph 错误码与 `$batch` 限流/未知子项保护、41 项批量并发峰值校验、分页防注入、目录缓存提示与写前实时复核、以及授权 HTTP 与回调 HTML 转义契约。 |
| 静态检查 | 逐行对照固定 Python 基线 `e3cffab2054219c19fdf1cea7cf5a0191e6a505e` 下的 `providers/shared/{request_policy,http_errors,directory_metadata}.py`、`providers/onedrive/{definition,name_validation,auth,client,driver}.py`、`api/storage_router.py` 及 `tests/test_onedrive_{auth,provider}.py`；逐文件核对 Go 导入、接口签名、锁顺序（`refreshMu` → `commitMu` → `mu`，网络调用在提交锁和状态锁外，凭据保存位于提交锁内）、无循环包依赖，并完成过度防御专项审查，收敛 16 处不可达分支、重复校验、过度兜底与冗余辅助函数；核对前端 `frontend/src/api/client.ts` 与 `types/index.ts` 授权接口契约；确认参考仓库 `Rename_Studio` 未修改。 |
| 运行验收 | 用户于 2026-11-29 在本地运行 `go test`、竞态检测、`go vet` 与测试账号联调，确认阶段 08 验收通过并批准提交。未验证项：Google Drive Provider 尚未迁入，跨平台发布包验证待后续阶段完成。 |
| 下游依赖 | 阶段 08 通过用户验收后，阶段 09（Google Drive Provider 支持）可直接复用 `internal/provider/cloud/` 的 HTTP 客户端、重试预算、限流冷却、OAuth 辅助与 `internal/httpapi/auth_handlers.go` 的全部授权路由。 |

## 审查后调整

- OneDrive 串行处理授权代次变更、凭据提交与状态发布。文件源管理器按新流程登记时的连接版本绑定会话。换号提交后，旧账号的迟到刷新无法更新凭据。
- 批处理使用固定数量的 worker，取消后停止分派，等待已分派批次结束。Graph 账号响应按字段解码，继续校验必填账号 ID，并对可选邮箱保留回退行为。
- 补充换号与迟到刷新、账号邮箱回退、取消批量元数据读取的回归用例。静态核对锁顺序、批次结果归属与授权调用方，Go 验收和真实 OneDrive 联调待执行。
- 真实 OneDrive 的旧 `$batch` 写入曾在 HTTP/2 下收到 HTTP 200 响应头后读取响应体超时。当时将共享客户端调整为仅启用 HTTP/1.1，并移除临时传输日志和排查用例。

## 云盘 HTTP 协议协商

共享客户端启用 HTTP/2 和 HTTP/1.1，适用于 OneDrive、Google Drive 及其 OAuth 请求。静态核对两家 Provider 的共享客户端装配、TLS 协议配置，以及响应体读取失败进入写入结果核对的路径。现有回归用例覆盖 HTTP/2 协商与 HTTP/1.1 回退。

Go 检查和真实云盘复测待执行。使用测试账号复验当前逐文件 `PATCH` 的多文件重命名，检查是否出现响应体超时，并核对远端实际名称。验收步骤见 [OneDrive Provider 与 OAuth 验收](../../DEVELOPMENT.md#onedrive-provider-与-oauth-验收)和 [Google Drive Provider 与 OAuth 验收](../../DEVELOPMENT.md#google-drive-provider-与-oauth-验收)。
