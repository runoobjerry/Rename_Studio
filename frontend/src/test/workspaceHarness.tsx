import type { ReactNode } from "react";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, vi } from "vitest";
import * as api from "../api/client";
import { sortFileItems } from "../features/files/fileSort";
import { i18n } from "../i18n";
import {
  buildPreviewContextKey,
  deriveBatchExecutionErrors,
  deriveCanRename,
  deriveCanSingleRename,
  derivePreviewData,
  deriveSingleRenameTarget,
  formatSingleRenameError,
  selectRenamableSelectedFiles,
  useWorkspaceQueryContext,
  useWorkspaceStoreApi,
  WorkspaceStoreProvider,
  type WorkspaceStoreApi,
} from "../stores/workspace";
import type { AppSettings } from "../types";
import { appSettings, listing, previewResponse, providerDefinitions, status, storages } from "./fixtures";

export { listing, status } from "./fixtures";
export const notify = vi.fn();
export let client: QueryClient;
export let serverSettings: AppSettings;

export const activeStoreRef: { current: WorkspaceStoreApi | null } = { current: null };

export function getWorkspaceStore(): WorkspaceStoreApi {
  if (!activeStoreRef.current) {
    throw new Error("No active WorkspaceStore instance in this test");
  }
  return activeStoreRef.current;
}

// 各测试入口显式启用生命周期；导入数据或 Hook 辅助函数没有注册副作用。
export function installWorkspaceTestHooks() {
  beforeEach(() => {
    // 只重置 API 边界，保留全局 setup 刚安装的语言和 Canvas 环境。
    for (const value of Object.values(api)) if (vi.isMockFunction(value)) value.mockReset();
    notify.mockReset();
    activeStoreRef.current = null;
    window.localStorage.clear();
    window.sessionStorage.clear();
    client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    serverSettings = appSettings();
    vi.mocked(api.fetchAppSettings).mockImplementation(async () => serverSettings);
    vi.mocked(api.patchAppSettings).mockImplementation(async (patch) => {
      const locations = { ...serverSettings.preferences.cloud_default_locations };
      for (const [id, location] of Object.entries(patch.cloud_default_locations ?? {})) {
        if (location) locations[id] = location;
        else delete locations[id];
      }
      serverSettings = {
        preferences: {
          ...serverSettings.preferences,
          ...patch,
          cloud_default_locations: locations,
        },
      };
      return serverSettings;
    });
    vi.mocked(api.fetchStorages).mockResolvedValue(storages());
    vi.mocked(api.fetchStorageProviders).mockResolvedValue(providerDefinitions());
    vi.mocked(api.fetchStorageAuthStatus).mockResolvedValue(status("account-a"));
    vi.mocked(api.fetchStorageFiles).mockImplementation(async (storageId, location) => ({
      ...listing(),
      storage_id: storageId,
      provider: storages().find((storage) => storage.storage_id === storageId)?.provider_type ?? "local",
      location,
      path: location.kind === "root" ? "" : location.value,
      parent_path: location.kind === "root" ? null : "",
    }));
    vi.mocked(api.releaseStoragePreview).mockResolvedValue(undefined);
    vi.mocked(api.createStoragePreview).mockImplementation(async (_storage, _location, ids) => previewResponse(ids));
    vi.mocked(api.fetchRules).mockResolvedValue([]);
    vi.mocked(api.factoryResetAppSettings).mockImplementation(async () => {
      serverSettings = appSettings();
      vi.mocked(api.fetchStorages).mockResolvedValue([{ ...storages()[0], revision: 2 }]);
      return serverSettings;
    });
  });
  afterEach(() => {
    cleanup();
    activeStoreRef.current = null;
    client.clear();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });
}

export function renderWorkspaceHarness() {
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <WorkspaceStoreProvider storeRef={activeStoreRef} autoRestoreCloud={false}>
        {children}
      </WorkspaceStoreProvider>
    </QueryClientProvider>
  );
  return renderHook(() => ({ store: useWorkspaceStoreApi(), queries: useWorkspaceQueryContext() }), { wrapper });
}

export type WorkspaceHarness = ReturnType<typeof renderWorkspaceHarness>;

export function readBrowserItems(hook: WorkspaceHarness) {
  const { store, queries } = hook.result.current;
  return sortFileItems(queries.files.data?.items ?? [], store.getState().sort);
}

export function readPreviewData(hook: WorkspaceHarness) {
  const { store, queries } = hook.result.current;
  const state = store.getState();
  const selectedFiles = selectRenamableSelectedFiles(queries.files.data?.items ?? [], state.sort, state.selectedIds);
  const contextKey = buildPreviewContextKey(queries.ctx.workspaceSession, selectedFiles, state.rules, state.sort);
  return derivePreviewData(state, queries.ctx.workspaceSession, contextKey);
}

export function readExecutionData(hook: WorkspaceHarness) {
  const { store, queries } = hook.result.current;
  const state = store.getState();
  return state.previewSyncedSession === queries.ctx.workspaceSession ? state.executionData : undefined;
}

export function readBatchErrors(hook: WorkspaceHarness) {
  const { store, queries } = hook.result.current;
  const state = store.getState();
  const batchError = state.previewSyncedSession === queries.ctx.workspaceSession ? state.executionError : null;
  return deriveBatchExecutionErrors(batchError, state.unknownExecution?.previewId, state.executionPreviewId, i18n.t);
}

export function isWorkspaceExecuting(hook: WorkspaceHarness) {
  const { pendingRenameRecord, executionStatus, singleStatus } = hook.result.current.store.getState();
  return Boolean(pendingRenameRecord) || executionStatus === "pending" || singleStatus === "pending";
}

export function readSingleRenameState(hook: WorkspaceHarness) {
  const { store, queries } = hook.result.current;
  const state = store.getState();
  const { ctx, files } = queries;
  const selectedFiles = selectRenamableSelectedFiles(files.data?.items ?? [], state.sort, state.selectedIds);
  const selectedFile = ctx.locationReady && selectedFiles.length === 1 ? selectedFiles[0] : undefined;
  const canRename = deriveCanRename(ctx, state.externalFlow.kind === "opening", state.pickingLocalRoot);
  return {
    target: deriveSingleRenameTarget(state, ctx.workspaceSession, selectedFile),
    error: formatSingleRenameError(state.singleError, i18n.t),
    canSingleRename: deriveCanSingleRename({
      ctx,
      canRename,
      filesIsSuccess: files.isSuccess,
      filesIsFetching: files.isFetching,
      filesError: files.error,
      previewStatus: state.previewStatus,
      executionStatus: state.executionStatus,
      hasUnknownExecution: Boolean(state.unknownExecution),
      hasPendingRenameRecord: Boolean(state.pendingRenameRecord),
      selectedCount: selectedFiles.length,
      singleStatus: state.singleStatus,
      singleError: state.singleError,
    }),
  };
}

// 使用真实 QueryClient、WorkspaceStoreProvider（工厂隔离 Store）与 useWorkspaceQueries。
export async function setupWorkspace(count = 2) {
  vi.mocked(api.fetchStorageFiles).mockResolvedValue(listing(count));
  const hook = renderWorkspaceHarness();
  await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
  await waitFor(() => expect(client.getQueryState(["app-settings"])?.status).toBe("success"));
  act(() => hook.result.current.store.getState().commands.selectAllFiles(listing(count).items.map((file) => file.id)));
  return hook;
}

export async function openCloud(hook: WorkspaceHarness) {
  const { commands } = hook.result.current.store.getState();
  act(() => commands.selectStorage("user-onedrive"));
  await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
  act(() => commands.restoreDefaultCloudPath());
  await waitFor(() => expect(hook.result.current.queries.ctx.cloudReady).toBe(true));
  await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
}

export async function preview(hook: WorkspaceHarness) {
  act(() => hook.result.current.store.getState().commands.requestPreview(true));
  await waitFor(() => expect(readPreviewData(hook)).toMatchObject({ preview_id: "task-preview", valid: true }));
}
