# 迁移进度

[文档索引](../../README.md) · [开发环境](../../DEVELOPMENT.md) · [迁移说明](../MIGRATION.md) · [Go 后端架构](../ARCHITECTURE.md) · [迁移决策](../DECISIONS.md)

本页作为迁移进度总览与导航索引，保持精简以减少阅读负担。具体任务映射、专项验证与历史阶段证据按需查阅同目录下的子文档。

## 按需查阅入口

| 子文档 | 内容与适用场景 |
| --- | --- |
| [迁移任务与测试映射](tasks.md) | 全部 Go 迁移任务的前置依赖、Python `test_*.py` 对应场景与 Go 验收入口。规划或开展新任务时查阅。 |
| [专项技术验证](verifications.md) | 跨平台文件原语、状态替换、并发、云盘协议、OAuth 与发布等 8 项专项验证的方法、状态与通过标准。涉及选型或平台边界时查阅。 |

## 阶段总览

| 阶段 | 状态 | 提交 | 明细 |
| --- | --- | --- | --- |
| 阶段 00：开发准备 | 已完成并提交 | `6b719fb` | [开发准备记录](stage-00-prep.md) |
| 阶段 01：基线分析与迁移设计 | 已完成并提交 | `95606f4` | [基线分析与设计记录](stage-01-design.md) |
| 阶段 02：后端基础设施 | 已通过用户验收并提交 | `8292eae` | [阶段 02 交付与验收](stage-02-infra.md) |
| 阶段 03：规则引擎 | 已通过用户验收并提交 | `7525877` | [阶段 03 交付与验收](stage-03-rules.md) |
| 阶段 04：Storage 管理与持久化 | 已通过用户验收并提交 | `cf5a89c` | [阶段 04 交付与验收](stage-04-storage.md) |
| 阶段 05：本地文件 Provider | 已通过用户验收并提交 | — | [阶段 05 交付与验收](stage-05-local-provider.md) |
| 阶段 06：目录服务与缓存 | 已通过用户验收并提交 | — | [阶段 06 交付与验收](stage-06-directory.md) |
| 阶段 07：重命名业务服务 | 已通过用户验收并提交 | — | [阶段 07 交付与验收](stage-07-rename.md) |
| 阶段 08：OneDrive Provider 支持 | 已通过用户验收并提交 | — | [阶段 08 交付与验收](stage-08-onedrive-provider.md) |
| 阶段 09：Google Drive Provider 支持 | 已通过用户验收 | `0ab06df` | [阶段 09 交付与验收](stage-09-google-drive-provider.md) |
| 阶段 10：单二进制发布与启动器 | 已完成代码与静态核对，待用户运行验收 | — | [阶段 10 交付与验收](stage-10-release-launcher.md) |

用户于 2026 年 11 月 30 日确认 [Google Drive 接入](stage-09-google-drive-provider.md#运行验收)与[多连接重命名并发](stage-07-rename.md#多连接重命名并发)的本地测试通过。

## 下一项可独立开展的任务

阶段 10 的 Go 单二进制发布、内嵌 WebUI、交互式启动器与打包工具已完成编码与静态核对，待用户运行验收（Go 测试、打包冒烟检查、Windows/macOS 实机启动与浏览器扩展/OAuth 联调）。

[本地 Provider 的 M1 后续调整](stage-05-local-provider.md#m1-后续调整)包括共享接口精简及标准库目录枚举，与[重命名服务的 M1 后续调整](stage-07-rename.md#m1-后续调整)（简化执行流程并支持关闭前端页面后后台继续改名）均已通过用户运行测试并验收完毕。

[Windows 目录选择器简化](stage-05-local-provider.md#windows-目录选择器简化)已完成静态核对，待用户运行 Go 测试并复验桌面弹窗。

[云盘 HTTP 协议协商](stage-08-onedrive-provider.md#云盘-http-协议协商)已完成静态核对，待用户运行 Go 检查并复测 OneDrive 和 Google Drive。

用户在 `backend/` 执行 `go test ./...`、`go test -race ./...`、`go vet ./...`，再按[开发环境](../../DEVELOPMENT.md)验证 Vite 代理。新增阶段时在本目录下建立独立的 `stage-XX-<topic>.md` 记录交付与验收证据，并在本页[阶段总览](#阶段总览)登记。
