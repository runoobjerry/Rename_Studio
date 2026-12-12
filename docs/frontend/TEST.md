# 前端测试

## 测试定位与验证

| 修改范围 | 测试入口 |
| --- | --- |
| 目录恢复、刷新、连接与账号隔离 | [目录与会话工作流](../../frontend/src/workspace/hooks/useWorkspaceStorage.test.ts)、[工作台存储接线](../../frontend/src/WorkspaceApp.storage.test.tsx) |
| 预览失效、排序、批量结果与未知保护 | [Store 与并发预览](../../frontend/src/stores/workspace/createWorkspaceStore.test.ts)、[批量工作流](../../frontend/src/features/rename/useRenameWorkflow.test.ts)、[工作台接线](../../frontend/src/WorkspaceApp.test.tsx) |
| 单项身份合并、移动、未知与输入 | [单项工作流](../../frontend/src/features/rename/useSingleRenameWorkflow.test.ts)、[Dialog](../../frontend/src/features/rename/SingleRenameDialog.test.tsx) |
| 全集选择、虚拟化与导航 | [FileBrowser](../../frontend/src/features/files/FileBrowser.test.tsx)、[虚拟列表](../../frontend/src/features/files/FileBrowser.virtual.test.tsx)、[面包屑](../../frontend/src/features/files/LocationBreadcrumbs.test.tsx) |
| 规则编辑、结果展示与执行确认 | [RuleFields](../../frontend/src/features/rules/RuleFields.test.tsx)、[RuleEditor](../../frontend/src/features/rules/RuleEditor.test.tsx)、[PreviewPanel](../../frontend/src/features/rename/PreviewPanel.test.tsx)、[RenameActions](../../frontend/src/features/rename/RenameActions.test.tsx) |
| 设置、授权、语言、主题与重置 | [连接面板](../../frontend/src/features/settings/StorageSettingsPanel.test.tsx)、[主题](../../frontend/src/features/settings/useThemePreference.test.ts)、[偏好接线](../../frontend/src/WorkspaceApp.preferences.test.tsx)、[语言 Provider](../../frontend/src/i18n/LanguageProvider.test.tsx) |
| API、错误、通知与外部导航 | [API client](../../frontend/src/api/client.test.ts)、[错误展示](../../frontend/src/i18n/errorPresentation.test.ts)、[通知](../../frontend/src/components/NotificationProvider.test.tsx)、[消息桥](../../frontend/src/integrations/browser/browserBridge.test.ts)、[能力匹配](../../frontend/src/integrations/browser/navigation.test.ts)、[导航接线](../../frontend/src/WorkspaceApp.externalNavigation.test.tsx) |
| 翻译检查器与 CI 分流 | [检查器测试](../../frontend/scripts/check-i18n.test.mjs)、[分流测试](../../frontend/scripts/ci-scope.test.mjs) |
| 执行响应丢失手动模拟 | [TEST_MANUAL.MD](TEST_MANUAL.MD) |

测试辅助工具位于 [src/test](../../frontend/src/test)。
