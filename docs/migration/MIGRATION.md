# 后端迁移说明

[文档索引](../README.md) · [Go 后端架构](ARCHITECTURE.md) · [迁移决策](DECISIONS.md) · [阶段进度](PROGRESS/index.md)

将 Rename Studio 的 Python 后端迁移到 Go。兼容范围包括现有业务行为、HTTP 契约、React 前端、浏览器扩展、用户持久化格式及本地发布版的使用方式。

## Python 参考基线

| 项目 | 记录 |
| --- | --- |
| 参考仓库 | 相对 Go 仓库根目录的 `../Rename_Studio` |
| 固定提交 | [`e3cffab2054219c19fdf1cea7cf5a0191e6a505e`](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e) |
| 提交说明 | `feat(rules): add case conversion rule (#16)` |

按固定提交阅读 [Python 源码](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/backend/app)、[测试](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/backend/tests)、[后端文档](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/docs/backend)及发布相关文件。PowerShell 中从 Go 仓库根目录可读取相应的 Git 对象。

```powershell
git -C ../Rename_Studio show e3cffab2054219c19fdf1cea7cf5a0191e6a505e:backend/app/main.py
```

## 独立开展迁移任务

1. 在[迁移任务与测试映射](PROGRESS/tasks.md)定位任务，核对前置依赖、当前状态和验收条件。使用 [Go 后端架构](ARCHITECTURE.md#python-基线职责与依赖)定位基线实现及其直接调用方。
2. 从下表进入对应 API、基线测试和实际调用方，确认输入、输出、故障分支与安全不变量。已迁移部分按当前 Go 代码和正式技术文档核对。发现基线源码、测试与 API 文档不一致时，在[迁移决策](DECISIONS.md)记录证据、影响和待定事项，保持既有公开契约。
3. 按 [Go 包边界](ARCHITECTURE.md#go-目录与模块边界)实现该任务，迁移跨边界的场景和断言，同步受影响的正式文档。涉及平台原语、并发、外部协议等未定问题时，先查[专项技术验证](PROGRESS/verifications.md)，用该表的通过标准确认选型。
4. 在[迁移进度](PROGRESS/index.md)及 `docs/migration/PROGRESS/` 下对应阶段文档登记实际变更、静态检查证据、用户运行结果、未验证项及下游依赖。运行权限与交付要求遵循 [AGENTS.md](../../AGENTS.md#验证与交付)。

## 必须保留的 HTTP 契约

[API 索引](../api/README.md)维护方法、路径、字段和错误码。对照 [前端 API 客户端](../../frontend/src/api/client.ts)、[前端类型](../../frontend/src/types/index.ts)与固定基线的 `backend/app/api/`、`backend/app/schemas/` 核对请求及响应。

| 范围 | 迁移约束 | 契约入口 |
| --- | --- | --- |
| 通用 HTTP | 开发时前端使用 `/api/*`，Vite 去掉前缀后转发。发布版同一进程提供根路径 API 和 `/api`，两组路由共享业务状态。保留各接口状态码、204 空响应、ISO 8601 日期时间、空数组与显式 `null`。 | [通用约定](../api/common/conventions.md) · [健康状态](../api/health/index.md) |
| 输入与错误 | 逐对象保留缺失字段、`null`、空值、默认值、额外字段与数值校验策略。应用错误使用 `error.code`、`error.message`、`error.details`，请求校验错误为 HTTP 422 `REQUEST_VALIDATION_ERROR`，含 `details.errors`。连接与设置请求的校验细节须移除 `input` 和 `ctx`。保留未注册业务路由的 HTTP 404 `{"detail":"Not Found"}`。 | [共享错误及校验原因](../api/common/errors.md) |
| Provider 与规则元数据 | 保留 `provider_type`、位置与能力、`config_fields` 和 `config_schema`。规则保留类型标识、翻译键、字段顺序、默认值、枚举和前端使用的 Schema 约束。 | [Provider 定义](../api/providers/index.md) · [规则](../api/rules/index.md) |
| 连接、设置、目录选择 | 保留配置及凭据隔离、`revision`、`busy` 和账号状态。设置 PATCH 区分省略与逐连接 `null` 删除。草稿目录选择不保存连接，已有连接更换根目录前重新检查版本和占用。 | [存储连接](../api/storages/index.md) · [应用设置](../api/settings/index.md) · [本地目录选择](../api/folder-pickers/index.md) |
| 目录 | 保留 `root` / `id` / `path` 的对象语义、规范位置、父位置、祖先与项目权限。`refresh`、`reuse_ancestors` 与 `parent_location` 按组合语义处理。 | [位置](../api/common/locations.md) · [文件元数据](../api/common/files.md) · [目录读取](../api/directories/list.md) |
| OAuth | 保留授权开始、状态和断开。回调为 HTML，分别使用 HTTP 200 / 400，并按既有消息结构通知前端弹窗发起页。 | [授权](../api/authorization/index.md) · [回调](../api/authorization/callback.md) |
| 预览与执行 | 保留有序项目、预览创建和释放、进度轮询、批量消费及独立的单项执行响应。请求错误与 HTTP 200 中的逐项失败分开处理。原 ID、`actual_name`、`current_file`、计数及错误详情须按对象契约返回。 | [预览](../api/previews/index.md) · [执行结果与进度](../api/executions/index.md) · [单项执行](../api/executions/single.md) |

## 业务与安全不变量

- **预览与批量写入**。预览仅访问元数据，规则按请求顺序应用，同目录下各目标名称的所有占用项都参与冲突检查。批量取得进程级批量占用及连接级执行占用后，用实时完整目录复核源项、原名、目标名及逐项校验结果。复核通过后消费预览。单项按 `file_id` 直接写入，仍须核对 revision、占用、名称、范围和权限。请求中的 `original_name` 供展示和历史使用。[预览](../api/previews/create.md) · [批量执行](../api/executions/execute.md) · [单项执行](../api/executions/single.md)
- **写入结果与取消**。已明确拒绝的写入只按 Provider 策略和预算重试。响应丢失或结果不完整时先按资源身份核对；目标已达到为 `renamed`，确认其他名称为 `failed`，无法核对为 `unknown`。批量核对期间暂停补组，仍未知时停止新组，未提交项为 `skipped` 且 `details.reason` 为 `RENAME_NOT_ATTEMPTED`。保留已确认成功，等待已提交写入及缓存收尾后释放占用。[逐项结果](../api/executions/index.md#execution-outcomes)
- **文件身份与访问边界**。云盘 ID 保持不透明，显示路径与父目录提示仅用于展示或定位。Provider 核对账号、目录归属、位置类型和读写权限，并完整验证分页或批响应。本地读写限于配置根目录，逐路径分量拒绝符号链接及 Windows Junction，保留链接目录项的占用语义。改名须防止覆盖已有目标，包括检查后出现的目标和独立的硬链接目录项。[位置对象](../api/common/locations.md) · [专项技术验证](PROGRESS/verifications.md)
- **目录缓存**。按连接、revision 与规范位置隔离。浏览可合并同代次读取，外部导航实时读取目标并可复用祖先，执行复核绕开浏览缓存。刷新、写入与连接变化推进代次。只在当前代次以确认的元数据发布或修补缓存，迟到或无法核实的结果按影响范围失效。[目录读取](../api/directories/list.md) · [目录与缓存流程](ARCHITECTURE.md#目录读取与写入协调)
- **持久化和 OAuth**。配置、凭据与 revision 保存成功后发布。同账号令牌更新保留账号语义，配置改动、换号或断开按规则更新版本和默认位置。旧授权对象及迟到结果不得覆盖新连接。后端回调检查一次性、限期且绑定连接版本的 `state`、PKCE 和账号身份。前端校验弹窗消息来源。公开响应、日志、测试样本与发布包均须排除真实密钥、授权码和令牌。[连接与授权流程](ARCHITECTURE.md#连接设置与授权) · [OAuth 回调](../api/authorization/callback.md)
- **本地服务与扩展**。发布服务监听 `127.0.0.1:8000`，浏览器使用 `http://localhost:8000`，开发页面默认使用 `http://localhost:5173`。保留 CORS 的来源、方法、请求头和无凭据策略。扩展继续通过原有消息桥发出导航请求，由前端匹配账号，后端通过现有目录接口核对范围。[扩展安全与业务约束](../browser-extensions/ARCHITECTURE.md#安全与业务约束)

## 兼容配置与用户状态

| 入口 | 需保留的行为 |
| --- | --- |
| `backend/settings.json` | 默认状态文件，由 `STORAGE_STATE_FILE` 覆盖。保留 `schema_version: 3`、`preferences`、以 `storage_id` 为键的 `connections`、连接配置、revision 与凭据形状。文件缺失时创建 `default-local`，文件损坏时返回错误并保留原文件。 |
| `backend/cache.toml` | 保留 `[directory_listings]` 下的 `ttl`、`empty_ttl` 与 `max_entries`。缺文件使用默认设置，非法配置报错。默认值以固定提交的 `backend/app/core/config.py` 为准。 |
| 环境与路径 | 核对 `APP_NAME`、`LOCAL_STORAGE_ROOT`、`FRONTEND_ORIGIN`、`STORAGE_STATE_FILE`、`STORAGE_REDIRECT_URI`，配置优先读取进程环境，再读取 `backend/.env` 和仓库根目录 `.env`。默认本地根目录为系统 Documents，Windows 支持重定向。发布版固定前端 origin 和回调地址。 |
| 前端与浏览器扩展 | 保留前端本地设置、规则数据形状、扩展消息协议和精确 origin 校验。新增 Go 注册表时同步规则与 Provider 翻译键。 |

配置依据见 [Python 配置读取](https://github.com/runoobjerry/Rename_Studio/blob/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/backend/app/core/config.py)、[状态 Schema](https://github.com/runoobjerry/Rename_Studio/blob/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/backend/app/schemas/storage.py)、[环境示例](https://github.com/runoobjerry/Rename_Studio/blob/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/.env.example)。

## 仓库内容

| 内容 | 在目标仓库中的状态 |
| --- | --- |
| React 前端和浏览器扩展 | 保留基线源码、资源、测试和锁文件。前端开发检查见[迁移决策](DECISIONS.md#前端开发检查) |
| HTTP 契约、客户端文档和许可证 | 延续基线内容，补充 Go 开发与迁移导航 |
| Python 后端、测试、启动器、发布脚本及相关工作流 | 在固定基线中供只读对照 |
| 本地状态、凭据、日志、缓存及构建产物 | 保存在各自的本地环境 |
