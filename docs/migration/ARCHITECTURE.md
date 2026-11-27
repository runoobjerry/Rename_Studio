# Go 后端架构

[文档索引](../README.md) · [系统架构](../ARCHITECTURE.md) · [迁移说明](MIGRATION.md) · [迁移决策](DECISIONS.md)

| 路径 | 职责 |
| --- | --- |
| [`backend/go.mod`](../../backend/go.mod) | 声明 Go 后端模块及最低 Go 版本 |
| [`backend/cmd/rename-studio/`](../../backend/cmd/rename-studio/) | 服务进程入口与依赖装配的位置 |
| [`backend/internal/`](../../backend/internal/) | 随功能迁移建立后端内部包 |

后端入口负责装配 HTTP 服务和进程生命周期。后续按实际调用关系组织输入输出、业务规则、文件源和状态持久化。接口由第一个实际调用方决定。两处目录当前用 `.gitkeep` 保留。

迁移 HTTP 服务时，以[路由和响应契约](../api/README.md)为验收依据。迁移写入能力时，按[跨端约束](../ARCHITECTURE.md#业务与安全不变量)验证取消、并发、未知写入与访问边界。测试场景从[固定基线](MIGRATION.md#python-参考基线)中选择。
