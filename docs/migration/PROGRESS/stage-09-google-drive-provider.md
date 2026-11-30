# 阶段 09：Google Drive Provider 支持

[迁移进度](index.md) · [系统架构](../../ARCHITECTURE.md#云盘请求基础能力与云端-provider) · [Go 后端架构](../ARCHITECTURE.md#provider-与发布) · [Google Drive 验收](../../DEVELOPMENT.md#google-drive-provider-与-oauth-验收)

- **日期**：2026-11-29
- **状态**：已通过用户验收

## 初始交付与证据

本节记录提交 `0ab06df` 的初始接入。当前读写方式见下方调整记录。

| 范围 | 交付与证据 |
| --- | --- |
| 共用云盘能力适配与抽取 | 更新 [`internal/provider/cloud/oauth.go`](../../../backend/internal/provider/cloud/oauth.go) 与 [`internal/provider/cloud/policy.go`](../../../backend/internal/provider/cloud/policy.go)，新增 [`internal/provider/cloud/auth_service.go`](../../../backend/internal/provider/cloud/auth_service.go) 与 [`internal/provider/cloud/helpers.go`](../../../backend/internal/provider/cloud/helpers.go)，同步精简 [`internal/provider/onedrive/{auth,client,definition,driver}.go`](../../../backend/internal/provider/onedrive/)。在 `cloud.TokenSet` 中增加 `ScopePresent` 并校验非字符串 `scope` 字段；沉淀 `cloud.OAuthService`（统一 `refreshMu` → `commitMu` → `mu`、代次围栏、单飞刷新、可选 `client_secret` 隔离与 `scope` 校验）及 `ValidateClientIDConfig`、`DecodeJSONObject`、`HasUnknownOutcome`、`SummarizeAncestry`、`PercentEncodeSegment` 供 OneDrive 与 Google Drive 共用，并由双方 `AuthService` 与 `Client` 分别嵌入 `*cloud.OAuthService` 与 `*cloud.Client`。 |
| Google OAuth 与密钥隔离 | 新增 [`internal/provider/googledrive/definition.go`](../../../backend/internal/provider/googledrive/definition.go) 与 [`internal/provider/googledrive/auth.go`](../../../backend/internal/provider/googledrive/auth.go)。复用 `cloud.ValidateClientIDConfig` 与 `cloud.OAuthService`，注入 `client_secret` 必填隔离、S256 PKCE 与 `access_type=offline` / `prompt=consent select_account`、`/drive/v3/about` 稳定 `permissionId` 核验、必选 `drive.metadata` scope 校验、刷新吊销或降权清理（保留 `client_secret` 并递增 `revision`）以及迟到回调/迟到刷新失败代次围栏保护。 |
| Drive v3 客户端、`multipart/mixed` 批处理与驱动 | 新增 [`internal/provider/googledrive/client.go`](../../../backend/internal/provider/googledrive/client.go)、`internal/provider/googledrive/batch.go` 与 [`internal/provider/googledrive/driver.go`](../../../backend/internal/provider/googledrive/driver.go)。嵌入 `*cloud.Client` 注入 Google 错误原因提取（区分 403 限流与权限拒绝）、单次请求 401 最多刷新 1 次与读操作 5xx 重试策略；基于 Go 标准库 `mime/multipart` 与 `net/http.ReadResponse` 实现 `/batch/drive/v3` 读写批处理编解码与完整 `Content-ID` 校验，并通过统一 `runBatch` 骨架与 `readDirectoryAncestry` / `verifyEmptyFolder` 组织读写重试与目录核验；覆盖 `verify` / 父提示 / 缓存目标 / 实时祖先四种目录读取模式、空目录实时权限与父级核验、My Drive 归属边界检查、大小写敏感名称规范化、读 100 项分批与写 40 项（写并发 2）批处理及单次 `PATCH` 直接改名。 |
| 装配与全链路测试 | 更新 [`internal/provider/builtin.go`](../../../backend/internal/provider/builtin.go)、[`internal/provider/builtin_test.go`](../../../backend/internal/provider/builtin_test.go)、[`internal/provider/cloud/cloud_test.go`](../../../backend/internal/provider/cloud/cloud_test.go) 与 [`internal/httpapi/auth_test.go`](../../../backend/internal/httpapi/auth_test.go)，新增 [`internal/provider/googledrive/auth_test.go`](../../../backend/internal/provider/googledrive/auth_test.go) 与 [`internal/provider/googledrive/driver_test.go`](../../../backend/internal/provider/googledrive/driver_test.go)。移除 `builtin.go` 中旧的临时配置校验占位并接入 `googledrive.Definition`，补充跨 `local` / `onedrive` / `google_drive` 共用接口差异回归测试，以及覆盖 Python 基线 `test_google_drive_auth.py` 与 `test_google_drive_provider.py` 核心场景的单元、并发和 HTTP 端到端测试。 |
| 静态检查 | 逐行对照固定 Python 基线 `e3cffab2054219c19fdf1cea7cf5a0191e6a505e` 下的 `providers/google_drive/{definition,auth,client,driver}.py` 与 `tests/test_google_drive_{auth,provider}.py`；核对全部新增和修改 Go 文件（含共用 `cloud/auth_service.go`、`cloud/helpers.go` 与精简后的 `onedrive` / `googledrive` 模块）的导入引用、接口签名、锁顺序、OneDrive 路径段编码差异、`client_secret` / `scope` 边界及并发测试数据竞争点；核对跨模块调用方（`storage`、`directory`、`rename`、`httpapi`）无硬编码偏差；确认参考仓库 `Rename_Studio` 未修改。 |
| 运行验收 | 用户于 2026 年 11 月 30 日确认 Google Drive 接入测试完成。见[运行验收](#运行验收)。 |
| 下游依赖 | 后端已完整覆盖 `local`、`onedrive` 与 `google_drive` 三种内置 Provider，可进入阶段 10（发布入口、前端与浏览器扩展全链路联调）。 |

## 元数据读取调整

2026-11-30 将 Google Drive 多 ID 元数据读取切换为逐 ID GET，移除批请求打包、响应解析与端点配置。实现见[系统架构](../../ARCHITECTURE.md#云盘请求基础能力与云端-provider)。已静态核对调用路径、并发上限、祖先复用与旧批请求引用。多文件改名也随[多连接重命名并发调整](stage-07-rename.md#多连接重命名并发)切换为逐文件 `PATCH`。

## 运行验收

用户于 2026 年 11 月 30 日确认当前 Go 工作区的 Google Drive 接入测试已完成并批准提交。具体命令、平台和真实账号场景未逐项报告。本地验收入口见 [Google Drive 验收](../../DEVELOPMENT.md#google-drive-provider-与-oauth-验收)。
