# 系统架构

[文档索引](README.md) · [前端架构](frontend/ARCHITECTURE.md) · [扩展架构](browser-extensions/ARCHITECTURE.md) · [Go 后端架构](migration/ARCHITECTURE.md)

[React 工作台](../frontend/src/WorkspaceApp.tsx)管理文件浏览、规则编辑和重命名交互，经[前端客户端](../frontend/src/api/client.ts)调用后端。Go 后端按[HTTP 契约](api/README.md)提供目录、设置、授权和重命名能力。浏览器扩展通过[浏览器消息](browser-extensions/ARCHITECTURE.md#消息与生命周期)请求工作台导航。Go 后端目前处于骨架阶段。

## 核心流程

- 目录浏览按连接和位置请求文件元数据。前端处理排序和选择，后端控制访问范围并确认文件身份。
- 批量预览接收有序文件列表与规则链，计算目标名并校验冲突。确认后提交 `preview_id`，写入前实时复核，过程中可查询进度。写入结果按项返回。见[批量执行契约](api/executions/execute.md)。
- 单项快速改名使用独立的请求和结果契约，共享同一连接的执行占用。见[单项执行契约](api/executions/single.md)。

## 业务与安全不变量

- 预览只读。批量执行需实时复核。写入结果不确定时按资源 ID 核对，仍未知时停止派发并等待已提交写入收尾。
- 连接 revision、账号身份和操作占用共同限定请求作用范围。目录缓存按连接及 revision 隔离，迟到的读取结果不得恢复已失效的数据。
- 本地写入必须限制在配置根目录内，保护目标文件并遵守符号链接与 Windows Junction 约束。云盘 ID 以 Provider 返回的原值为准。
- 保持本地监听范围、OAuth 校验和配置格式兼容。配置与凭据保存成功后才发布内存状态。令牌和密钥不得进入公开响应、日志或版本控制。
