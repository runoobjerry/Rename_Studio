# Frontend Agent Instructions

## 实现约定

- 遵守[前端架构依赖与状态归属](../docs/frontend/ARCHITECTURE.md#依赖与状态归属)及[禁止依赖](../docs/frontend/ARCHITECTURE.md#禁止依赖)；不在展示组件重复实现业务状态机或直接发起 API 请求。
- 区分服务端查询缓存、选择与规则状态、执行记录及组件局部展示状态。排序、筛选与虚拟化基于完整集合；DOM、显示名与提示文案不承担资源身份或结果判断。
- 修改选择、规则、排序、连接、账号、revision 或文件身份时，同步处理预览失效、快照释放、迟到响应和缓存更新。未知保护独立于当前视图，切换页面或关闭警告不能清除。
- 规则字段沿用现有显式适配方式；通用连接 UI 消费 Provider 能力与字段元数据。
- UI 复用 MUI、主题和共享控件，交互细节遵循 [UI 设计规范](../docs/frontend/UI_DESIGN.md)。固定文案、通知、Tooltip、ARIA 使用 `react-i18next`，同步维护 `en-US` 与 `zh-CN`；模块常量保存键，展示时翻译，文件名等用户数据保持原值。
- 错误展示从结构化字段选择提示，展示层不决定是否重试或改变执行结果。OAuth 保留来源、窗口和连接身份校验。

## 测试约定

- 不为纯样式、图标、静态资源、布局或文案等静态呈现额外添加仅用于测试的 `data-testid` 属性。
- 按职责划分测试层级：Hook 测试保留真实 `QueryClient` 与 Store，组件测试验证用户入口，工作台测试验证跨模块接线；只模拟 API 或浏览器等外部边界。
- 复用 [fixtures](src/test/fixtures.ts)、[deferred](src/test/deferred.ts) 与现有 [test harness](src/test)；可变场景显式安装与清理生命周期，不并发共享。异步断言等待目标 DOM 状态更新。

## 按任务阅读

| 任务 | 阅读入口 |
| --- | --- |
| 调整连接、目录浏览或会话位置恢复 | [依赖与状态归属](../docs/frontend/ARCHITECTURE.md#依赖与状态归属)、[连接与目录](../docs/frontend/ARCHITECTURE.md#连接与目录)、[目录 API](../docs/api/directories/list.md) |
| 修改选择、预览、批量或单项执行与未知核对 | [选择、预览与执行](../docs/frontend/ARCHITECTURE.md#选择预览与执行)、[修改记录与未知结果](../docs/frontend/ARCHITECTURE.md#修改记录与未知结果)、[执行结果契约](../docs/api/executions/index.md#execution-outcomes) |
| 修改设置、偏好、连接配置或 OAuth 授权 | [设置与语言](../docs/frontend/ARCHITECTURE.md#设置与语言)、[连接设置与授权](../docs/frontend/ARCHITECTURE.md#连接设置与授权) |
| 修改 UI 交互、i18n 文案或错误展示 | [UI 设计规范](../docs/frontend/UI_DESIGN.md)、[文案与错误](../docs/frontend/ARCHITECTURE.md#文案与错误)、[共享错误](../docs/api/common/errors.md) |
| 扩展新规则、Provider 或定位前端测试 | [扩展位置](../docs/frontend/ARCHITECTURE.md#扩展位置)、[前端测试与验收](../docs/frontend/TEST.md) |
