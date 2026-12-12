import { releaseStoragePreview } from "../../../api/client";
import { defaultFileSort } from "../../../features/files/fileSort";
import { NavigationError, type ExternalNavigationTarget } from "../../../integrations/browser/navigation";
import { readWorkspaceSession, writeWorkspaceSession, type WorkspaceSession } from "../../../workspace/workspaceSession";
import type {
  AppSettings,
  AuthorizationStatus,
  DirectoryListing,
  StorageInfo,
  StorageLocation,
  StorageProviderDefinition,
} from "../../../types";
import { deriveStorageContext } from "../selectors";
import type {
  NavigationSlice,
  PreviewSlice,
  SingleRenameSlice,
  WorkspaceDataState,
  WorkspaceStoreDeps,
} from "../types";

export function releasePreviewSilently(storageId: string, previewId: string) {
  void releaseStoragePreview(storageId, previewId).catch(() => {
    // 清理失败由服务端过期回收兜底，无需打扰用户。
  });
}

export interface PendingExternalOp {
  target: ExternalNavigationTarget;
  guard: () => void;
  resolve: () => void;
  reject: (error: Error) => void;
}

export const idleExecutionState = {
  retainedUnknownOutcome: null,
  executionStatus: "idle" as const,
  executionData: undefined,
  executionError: null,
  executionPreviewId: undefined,
};

export const clearedSingleTarget = { singleTarget: null, singleError: null };
export const idleSingleState: SingleRenameSlice = { ...clearedSingleTarget, singleStatus: "idle" };

export const initialPreviewState: PreviewSlice = {
  previewEpoch: 0,
  previewSyncedSession: null,
  previewStatus: "idle",
  acceptedPreview: null,
  previewError: null,
  ...idleExecutionState,
};

export const rootNavigationReset = {
  location: { kind: "root" } as StorageLocation,
  parentLocation: undefined,
  restoredDirectSession: null,
  restoredCloudSession: null,
};

export function createInitialNavigationState(initialStorageId: string): NavigationSlice {
  return {
    storageId: initialStorageId,
    ...rootNavigationReset,
    sort: defaultFileSort,
    resetEpoch: 0,
    resetPending: false,
    pickingLocalRoot: false,
    pickLocalRootError: null,
    externalFlow: { kind: "idle" },
  };
}

export type SetDataState = (
  partial: Partial<WorkspaceDataState> | ((state: WorkspaceDataState) => Partial<WorkspaceDataState>),
) => void;

export interface WorkspaceRuntimeHandles {
  sessionCache: WorkspaceSession;
  sessionWarningShown: boolean;
  pendingExternalOp: PendingExternalOp | null;
  manualRefreshOp: { key: string } | null;
  retainedSnapshot: { storageId: string; previewId: string } | null;
  pendingPreviewContextKey: string | null;
  previewRequestSeq: number;
  disposed: boolean;
}

export function createWorkspaceRuntime(
  deps: WorkspaceStoreDeps,
  initialSessionRead: ReturnType<typeof readWorkspaceSession>,
  set: SetDataState,
  get: () => WorkspaceDataState,
) {
  const { queryClient, notify } = deps;
  const handles: WorkspaceRuntimeHandles = {
    sessionCache: initialSessionRead.session,
    sessionWarningShown: false,
    pendingExternalOp: null,
    manualRefreshOp: null,
    retainedSnapshot: null,
    pendingPreviewContextKey: null,
    previewRequestSeq: 0,
    disposed: false,
  };

  const warnSessionUnavailable = () => {
    if (handles.sessionWarningShown) return;
    handles.sessionWarningShown = true;
    notify({ key: "files:notifications.sessionUnavailable" }, "warning");
  };

  const saveSession = () => {
    if (!writeWorkspaceSession(handles.sessionCache)) warnSessionUnavailable();
  };

  const readServerContext = () => {
    const state = get();
    const storagesData = queryClient.getQueryData<StorageInfo[]>(["storages"]);
    const providersState = queryClient.getQueryState<StorageProviderDefinition[]>(["storage-providers"]);
    const providersData = providersState?.data;
    const providersIsSuccess = providersState?.status === "success";
    const activeStorage = storagesData?.find((s) => s.storage_id === state.storageId);
    const cloudStatusState = queryClient.getQueryState<AuthorizationStatus>([
      "storage-auth",
      state.storageId,
      activeStorage?.revision,
    ]);
    const ctx = deriveStorageContext(
      state,
      storagesData,
      providersData,
      providersIsSuccess,
      cloudStatusState?.data,
    );
    const filesState = queryClient.getQueryState<DirectoryListing>(ctx.directoryKey);
    const appSettingsState = queryClient.getQueryState<AppSettings>(["app-settings"]);
    return { ctx, filesState, appSettingsState };
  };

  const isCurrentSession = (session: string): boolean =>
    !handles.disposed && readServerContext().ctx.workspaceSession === session;

  const isExecutingNow = (): boolean => {
    const { pendingRenameRecord, executionStatus, singleStatus } = get();
    return Boolean(pendingRenameRecord) || executionStatus === "pending" || singleStatus === "pending";
  };

  const releaseRetainedSnapshot = () => {
    const retained = handles.retainedSnapshot;
    handles.retainedSnapshot = null;
    if (retained) releasePreviewSilently(retained.storageId, retained.previewId);
  };

  const invalidatePreviewForChanges = () => {
    handles.pendingPreviewContextKey = null;
    set((state) => ({
      previewEpoch: state.previewEpoch + 1,
      ...(state.previewStatus === "pending" ? { previewStatus: "idle" as const } : {}),
    }));
  };

  const resetSingleRename = () => set(clearedSingleTarget);

  const invalidateBatchPreview = () => {
    releaseRetainedSnapshot();
    handles.pendingPreviewContextKey = null;
    set((state) => ({
      previewEpoch: state.previewEpoch + 1,
      previewStatus: "idle",
      acceptedPreview: null,
      previewError: null,
      ...idleExecutionState,
    }));
  };

  const resetForStorageChange = () => {
    get().clearSelection();
    invalidateBatchPreview();
    resetSingleRename();
  };

  const cancelExternalNavigation = () => {
    const op = handles.pendingExternalOp;
    handles.pendingExternalOp = null;
    if (get().externalFlow.kind !== "idle") set({ externalFlow: { kind: "idle" } });
    if (op) op.reject(new NavigationError("cancelled"));
  };

  return {
    deps,
    initialSessionRead,
    set,
    get,
    handles,
    warnSessionUnavailable,
    saveSession,
    readServerContext,
    isCurrentSession,
    isExecutingNow,
    releaseRetainedSnapshot,
    invalidatePreviewForChanges,
    resetSingleRename,
    invalidateBatchPreview,
    resetForStorageChange,
    cancelExternalNavigation,
  };
}

export type WorkspaceRuntime = ReturnType<typeof createWorkspaceRuntime>;
