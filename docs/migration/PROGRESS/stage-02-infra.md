# 阶段 02：后端基础设施

[迁移进度](index.md) · [系统架构](../../ARCHITECTURE.md#后端基础设施) · [开发环境](../../DEVELOPMENT.md#go-后端)

- **日期**：2026-11-27
- **状态**：已通过用户验收并提交（`8292eae`）

## 交付与证据

| 范围 | 交付与证据 |
| --- | --- |
| 服务与 HTTP | [进程入口](../../../backend/cmd/rename-studio/main.go)装配 loopback 服务。根路径及 `/api` 提供健康检查与 Provider 定义。已编写双路径、CORS、请求 ID、404、405、请求体校验、错误码映射及异常脱敏的[契约测试](../../../backend/internal/httpapi/server_test.go)。批量执行请求 DTO 的校验通过测试路由覆盖，正式执行接口待业务阶段接入。 |
| 配置与 Provider | 核对固定基线的 `core/config.py`、三个 Provider 的 `definition.py` 和客户端字段。已编写配置优先级、缓存默认值和非法 TOML 的[配置测试](../../../backend/internal/config/config_test.go)。前端检查直接使用 Go 的 Provider 注册数据。 |
| 日志与关闭 | 已编写普通、Debug、关闭日志、会话保留及链接保护的[日志测试](../../../backend/internal/logging/session_test.go)。[关闭测试](../../../backend/internal/app/app_test.go)使用临时 loopback 端口，检查已接收的请求能完成响应。 |
| 静态检查 | Codex 在 Windows 工作区核对 Go 导入和格式、Provider JSON 与 API 示例、稳定错误码与 HTTP 映射、前端检查脚本语法及变更文档链接。 |
| 运行验收 | 用户于 2026 年 11 月 27 日确认阶段 02 验收完成并批准提交。逐项命令输出和跨平台结果未随确认提供。验收步骤见[后端检查及启动验收](../../DEVELOPMENT.md#go-后端)。 |
