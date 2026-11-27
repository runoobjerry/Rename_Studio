# 迁移决策

[文档索引](../README.md) · [迁移说明](MIGRATION.md) · [Go 后端架构](ARCHITECTURE.md) · [阶段进度](PROGRESS.md)

## Go 模块和版本

Go 模块设在 `backend/`，与前端及扩展各自的开发工具链并列。模块名 `github.com/runoobjerry/Rename_Studio_Go/backend` 根据原项目的 GitHub 所有者和目标目录名称拟定。确定远端后核对模块名。

最低版本定为 Go 1.26.0，为 macOS 12 保留工具链兼容空间。使用较新的 Go 版本构建时，需要核对其目标系统支持范围。[Go 1.26 平台说明](https://go.dev/doc/go1.26#ports)

## 前端开发检查

i18n 检查继续校验源码和翻译词典。规则类型、Provider 及配置字段的 26 个翻译键来自固定的 Python 注册表，保存在 [backend-i18n-keys.json](../../frontend/scripts/backend-i18n-keys.json)，供当前阶段的动态键检查使用。迁移规则和 Provider 注册时，需同步这些键，并用实际的 Go 注册数据接替基线清单。

Go 包尚未划分，Frontend CI 将 `backend/` 的 PR 变更交给完整前端检查。纯翻译变更继续使用原有分流。
