# 迁移任务与测试映射

[迁移进度](index.md) · [迁移说明](../MIGRATION.md) · [Go 后端架构](../ARCHITECTURE.md) · [专项技术验证](verifications.md)

HTTP 与进程基础设施（阶段 02）、规则引擎（阶段 03）、Storage 管理与持久化（阶段 04）、本地文件 Provider（阶段 05）、目录服务与缓存（阶段 06）及重命名业务服务（阶段 07，里程碑 M1）已通过用户验收。Python 测试相对于固定提交的 [`backend/tests/`](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/backend/tests)。按任务迁移可观察结果与故障分支。同一文件中的跨模块场景按最早具备完整调用链的任务验收。查找基线实现见[职责与依赖表](../ARCHITECTURE.md#python-基线职责与依赖)。

## 任务与测试对照

| Go 任务与前置依赖 | Python 测试及应继承的场景 | Go 验收入口 |
| --- | --- | --- |
| **HTTP 与进程骨架**。阶段 02 已通过用户验收。 | `test_api.py` 的标准校验错误与移除路由；`test_logging.py` 的日志格式、级别与异常脱敏。健康检查以 API 文档为依据。 | `cmd/rename-studio`、`app`、`httpapi`、`fault`。用 `httptest` 验证 `GET /health`、HTTP 200 与 JSON、CORS 和错误编码。用户联调 Vite `/api/health`。 |
| **配置、连接与应用设置**。阶段 04 已通过用户验收。 | `test_storage_connections.py` 的首次初始化、Documents、损坏状态、失败保存、无变化提交、名称变更、默认连接保护、跨账号默认目录、PATCH 与重置。OAuth 和预览清理由依赖任务补验。 | [存储管理验收](../../DEVELOPMENT.md#存储管理与持久化验收)。覆盖 `statefile`、`storage`、`provider` 与连接/设置 HTTP 接口的单测及并发竞态测试。 |
| **本地 Provider 与目录选择**。阶段 05 已通过用户验收。 | `test_local_provider.py` 的排序、路径边界、保留名、链接与 Junction、已占用目标、硬链接、目录改名和 OS 错误分类；`test_api.py` 的仅大小写变化；`test_storage_connections.py` 的草稿选择无写入。 | [本地 Provider 验收](../../DEVELOPMENT.md#本地-provider-与目录选择验收)。覆盖 `provider/local`、`folderpicker`、两个选择接口及跨平台边界；用户在 Windows/macOS 验证原生选择与取消。 |
| **规则与元数据**。阶段 03 已通过用户验收。 | `test_rename_engine.py` 的配置解析、有序链及空规则，七份规则测试中的参数化输入、Unicode、扩展名和返回值，以及 `test_api.py` 的元数据、严格整数与结果顺序。 | [共享样本与验收命令](../../DEVELOPMENT.md#规则引擎验收)。 |
| **目录读取与缓存**。阶段 06 已通过用户验收。 | `test_directory_cache.py`、`test_directory_service.py` 的 TTL / LRU、合并读取、等待者取消、迟到失败、别名与祖先、刷新、revision 及写入协调。云盘各自场景见下表对应任务。 | [目录服务与缓存验收](../../DEVELOPMENT.md#目录服务与缓存验收)。覆盖 `directory`、祖先解析与 `POST /storages/{storage_id}/files/list` 的单测及并发竞态测试。云盘接入后补验真实位置与完整分页。 |
| **重命名预览**。阶段 07 已通过用户验收。 | `test_preview_service.py` 的只读、有序源项、重复 ID、重复目标、同目录已有项目、链接与过期；`test_api.py` 的替换、失败保留及释放；`test_storage_rename_contract.py` 的多个重名所有者与 Provider 权限。 | [重命名验收](../../DEVELOPMENT.md#重命名业务服务与前后端集成验收)。覆盖 `rename` 预览与快照、`POST /storages/{storage_id}/rename/preview` 与 `DELETE /storages/{storage_id}/rename/previews/{preview_id}`。 |
| **批量执行与进度**。阶段 07 已通过用户验收。 | `test_execute_service.py` 的复核、消费、进度、部分失败及目录改名；`test_storage_rename_contract.py` 的分组边界、完成顺序、未知暂停补组、取消与收尾；`test_api.py` 的未知 HTTP 结果、进度和有序预览执行。 | [重命名验收](../../DEVELOPMENT.md#重命名业务服务与前后端集成验收)。覆盖 `rename` 调度、进度、`POST /rename/execute`、`GET /rename/progress/{preview_id}` 与缓存修补/失效。 |
| **单项直接执行**。阶段 07 已通过用户验收。 | `test_single_rename_service.py` 的未知核对、旧 revision、忙碌及取消；`test_storage_rename_contract.py` 的名称限制、权限及无重放；`test_api.py` 的独立输入、同名、权限和错误响应。 | [重命名验收](../../DEVELOPMENT.md#重命名业务服务与前后端集成验收)。覆盖 `rename` 单项服务、`POST /storages/{storage_id}/rename/single/execute` 与批量/单项同连接互斥。 |
| **OneDrive**。阶段 08 已通过用户验收。 | `test_onedrive_auth.py` 的个人账号、PKCE 与身份；`test_onedrive_provider.py` 的分页、真实 ID、路径提示、批子项、并发上限、明确拒绝、坏元数据和未知；`test_storage_connections.py` 的通用授权提交保护。 | [OneDrive 验收](../../DEVELOPMENT.md#onedrive-provider-与-oauth-验收)。覆盖 `provider/cloud`、`provider/onedrive` 与授权、目录、改名接口的单测及并发竞态测试，已通过用户运行验收。 |
| **Google Drive**。阶段 09 已通过用户验收。 | `test_google_drive_auth.py` 的密钥隔离、状态校验、换号、迟到提交、失败保存及刷新；`test_google_drive_provider.py` 的 My Drive 限制、祖先与分页、multipart、只重试明确拒绝、未知核对和权限。 | [Google Drive 验收](../../DEVELOPMENT.md#google-drive-provider-与-oauth-验收)。覆盖 `provider/cloud`、`provider/googledrive`、`provider` 跨端接口测试与授权、目录、改名 HTTP 接口的单测及并发竞态测试，已通过用户运行验收。 |
| **发布、前端与扩展联调**。阶段 10 已完成代码与静态核对，待用户运行验收。 | `test_logging.py` 的脱敏场景、[基线后端验收](https://github.com/runoobjerry/Rename_Studio/blob/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/docs/backend/TEST.md)的实际启动与关闭场景，以及现存前端、扩展测试。 | 核对同进程根路径和 `/api`、`go:embed` 单二进制启动与复用、WebUI 静态文件、OAuth 弹窗、导航账号与实时目录、复核失败、未知恢复、用户状态保留和打包排除项。[单二进制打包验收](../../DEVELOPMENT.md#单二进制打包与冒烟验收) · [前端测试](../../frontend/TEST.md) · [扩展验证](../../browser-extensions/DEVELOPMENT.md#验证) |

## 测试设计约定

`provider_fixtures.py` 中的虚构 Provider 配置和可控冷却时钟可作为协议测试设计依据。客户端契约优先从基线提取脱敏的 HTTP 请求及响应样本。并发测试使用可控同步点复现顺序，写入测试使用临时目录或本地 HTTP 替身。按任务保留现有测试断言所验证的行为。
