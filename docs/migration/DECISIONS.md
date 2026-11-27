# 迁移决策

[文档索引](../README.md) · [迁移说明](MIGRATION.md) · [Go 后端架构](ARCHITECTURE.md) · [阶段进度](PROGRESS.md)

## Go 模块和版本

Go 模块设在 `backend/`，与前端及扩展各自的开发工具链并列。模块名 `github.com/runoobjerry/Rename_Studio_Go/backend` 根据原项目的 GitHub 所有者和目标目录名称拟定。确定远端后核对模块名。

最低版本定为 Go 1.26.0，为 macOS 12 保留工具链兼容空间。使用较新的 Go 版本构建时，需要核对其目标系统支持范围。[Go 1.26 平台说明](https://go.dev/doc/go1.26#ports)

## Go 技术栈

| 范围 | 决定与影响 |
| --- | --- |
| HTTP 服务与 JSON | 使用 `net/http`、`http.ServeMux`、`encoding/json` 和 `html/template`。按请求类型处理字段存在性、`null`、整数精度、校验错误和额外字段。用 DTO 控制 JSON 形状，以实际调用方使用的 Schema 为兼容目标。 |
| 错误与日志 | 使用 `errors` 和 `log/slog`。业务错误携带稳定代码、可公开的诊断与内部错误链。日志保留操作关联、实例、阶段和错误码，维护基线的脱敏边界与必要的终端状态反馈。 |
| 进程与并发 | 单进程、显式装配。使用 `context`、`sync`、`time` 和标准库 HTTP 生命周期。读操作可随请求取消。已提交写入有单独的有界上下文与关闭收尾。快照、进度和缓存放在内存。 |
| 云盘与 OAuth | 使用 `net/http`、`net/url`、`mime/multipart` 等按 Provider 实现现有请求和批处理协议。Provider 自有预算、冷却及授权刷新。OAuth 的 `state`、PKCE、账号核验和凭据发布由业务及 Provider 边界控制。`golang.org/x/oauth2` 只在专项验证确认交换、刷新及请求次数语义后采用。 |
| 配置与存储 | `settings.json` 继续使用 JSON 状态文件。选择 `github.com/pelletier/go-toml/v2` 解析 `cache.toml`，并在配置包校验字段和值。保持现有 `.env` 读取语义，解析方式由配置验证结果确定。 |
| 文本与系统接口 | 名称处理优先以 `unicode`、`strings` 和码点索引实现。`golang.org/x/text` 用于专项样本证实需要的完整大小写映射或 Unicode 归一化。可用的系统文件原语在本地 Provider 封装，`golang.org/x/sys` 按已确认的 Windows/macOS 能力引入。 |
| 测试与交付 | 使用 `testing`、`net/http/httptest`、`t.TempDir` 与可控时间和同步点。发布方向为各平台 Go 可执行文件、现有构建后的 WebUI 静态资源及启动入口；沿用随包的 `frontend/dist` 布局。归档保留许可和校验和。 |

阶段 02 在[模块文件](../../backend/go.mod)固定 TOML 解码器和 `golang.org/x/sys` 版本。缓存配置保留键名大小写及 TOML 原始值类型，再逐字段校验。Windows 通过 Known Folder API 获取当前用户的 Documents 路径，保留目录重定向。运行结果见[阶段进度](PROGRESS.md)。[标准 HTTP Transport](https://pkg.go.dev/net/http#Transport) · [TOML 解码器](https://pkg.go.dev/github.com/pelletier/go-toml/v2) · [Unicode 大小写](https://pkg.go.dev/golang.org/x/text/cases) · [OAuth2](https://pkg.go.dev/golang.org/x/oauth2)

## 已确定的实现差异

| 决定 | 依据与兼容边界 |
| --- | --- |
| Go 入口显式装配实例，路由共享同一实例 | Python 在 `api/dependencies.py` 以进程级缓存装配。显式装配使测试可以隔离状态，并让根路径和 `/api` 在发布版共用连接、预览与进度。 |
| 以使用场景划分 DTO、业务对象和状态文件结构 | Python Schema 同时服务路由、业务与持久化。Go 在各自边界做转换，公开字段、缺失和空值语义及持久化结构保持兼容。按基线校验模型处理严格与可忽略的额外字段。 |
| 产品 API 沿用已登记的路由 | 基线另有 FastAPI 生成的文档 UI 和 OpenAPI 路由。已检查的 React 客户端和扩展依赖产品 API、`config_schema` 与消息协议。Go 首期以 API Markdown 和注册表满足这些调用，框架自带开发路由是否另行提供留待确认。 |
| 规则适配保留各自的 Python 匹配语义 | 基线的搜索和替换使用字面文本。整词、固定词语边界与大小写转换分别按各实现核对。Go `regexp` 的 `\b` 使用 ASCII 边界；基线还使用 lookaround 表达 Unicode 边界，Go 用显式边界检查保留输出。具体 Unicode 映射及数值处理由样本裁定。[Go 正则语法](https://pkg.go.dev/regexp/syntax) |
| 本地写入与状态保存采用各自的系统原语 | 本地改名要求目标不被覆盖，状态保存要求同目录安全替换。Python `LocalDriver.rename` 在目标检查后调用路径改名，外部文件系统变化可发生在两步之间。Go 实现须以受限根目录和平台原语满足[约束](MIGRATION.md#业务与安全不变量)，由专项验证证明。`os.Root` 可限制逃逸，同时允许仍在根内的链接；`os.Rename` 可替换目标。两项行为都需结合各自的调用边界验证。[Go 文件访问边界](https://go.dev/blog/osroot) · [Go Rename](https://pkg.go.dev/os#Rename) |

## 待专项验证的决策

| 决策点 | 当前边界 |
| --- | --- |
| Windows/macOS 文件原语、状态替换和目录选择 | 以[专项验证](PROGRESS.md#专项技术验证)的系统实测确定链接拒绝、文件和目录无覆盖改名、仅大小写变化、原子状态替换和对话框实现。平台选择需覆盖发布目标实际使用的卷格式。 |
| Unicode 映射、JSON 数值与 Schema 输出 | 以固定基线样本决定可复用库、手工兼容规则及 Schema 片段的维护方式。每条规则和 Provider 各有唯一的元数据注册入口。 |
| OAuth 与 Provider 网络机制 | 基线区分业务请求恢复及授权交换、刷新。验证库的授权头与请求次数、传输层重送和重定向策略、分页与批子项校验后再确定适配实现。 |
| 发布与启动器 | 保留 loopback、既有浏览器入口、就绪探测、关闭收尾与用户状态。具体打包、进程归属信号及 Windows/macOS 启动形态由发布验证确定。 |

后续如需改变公开契约、安全语义或用户可见行为，应记录基线证据、影响和验收条件，再按 [AGENTS.md](../../AGENTS.md#迁移原则)确认。迁移任务和专项验证的当前状态见[迁移进度](PROGRESS.md)。

## 前端开发检查

i18n 检查继续校验源码和翻译词典。Provider 名称、账号标签和配置字段的翻译键直接取自 [Go 注册元数据](../../backend/internal/provider/builtin.json)。规则类型继续使用[基线键清单](../../frontend/scripts/backend-i18n-keys.json)，在规则注册表迁移时接入实际数据。

Frontend CI 将 `backend/` 的 PR 变更交给完整前端检查。纯翻译变更继续使用原有分流。
