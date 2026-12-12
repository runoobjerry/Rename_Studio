import { NavigationError, type ExternalNavigationTarget } from "../../../integrations/browser/navigation";
import type {
  AuthorizationStatus,
  DirectoryListing,
  StorageInfo,
  StorageProviderDefinition,
} from "../../../types";
import { buildPreviewContextKey, selectRenamableSelectedFiles } from "../selectors";
import { rootNavigationReset, type WorkspaceRuntime } from "./runtime";

export function createQuerySyncCommands(
  rt: WorkspaceRuntime,
  actions: { restoreDefaultCloudPath: () => void },
) {
  const { deps, initialSessionRead, set, get, handles } = rt;
  const { queryClient } = deps;

  const onSessionInitialized = () => {
    if (initialSessionRead.unavailable) rt.warnSessionUnavailable();
  };

  const resolveValidExternalStorage = (
    storagesList: StorageInfo[] | undefined,
    stateStorageId: string,
    target: ExternalNavigationTarget,
  ): StorageInfo | undefined => {
    const { storage } = target;
    const current = storagesList?.find((entry) => entry.storage_id === storage.storage_id);
    if (
      !current ||
      current.revision !== storage.revision ||
      current.busy ||
      !target.matchesAccount(current.account_id) ||
      stateStorageId !== storage.storage_id
    ) {
      return undefined;
    }
    return current;
  };

  const onStoragesSynced = (
    storagesList: StorageInfo[],
    providers: StorageProviderDefinition[] | undefined,
    providersReady: boolean,
  ) => {
    const state = get();
    if (state.externalFlow.kind === "opening" && handles.pendingExternalOp) {
      if (!resolveValidExternalStorage(storagesList, state.storageId, handles.pendingExternalOp.target)) {
        rt.cancelExternalNavigation();
      }
      return;
    }

    const storageById = new Map(storagesList.map((entry) => [entry.storage_id, entry]));
    const providerByType = providers
      ? new Map(providers.map((entry) => [entry.provider_type, entry]))
      : undefined;

    const activeStorage = storageById.get(state.storageId);
    if (!activeStorage) {
      set({ storageId: "default-local", ...rootNavigationReset, externalFlow: { kind: "idle" } });
    } else if (handles.sessionCache.activeStorageId !== state.storageId) {
      handles.sessionCache.activeStorageId = state.storageId;
      rt.saveSession();
    }

    const cloudAuthState = activeStorage
      ? queryClient.getQueryState<AuthorizationStatus>(["storage-auth", state.storageId, activeStorage.revision])
      : undefined;
    const cloudStatusIsSuccess = cloudAuthState?.status === "success";
    const cloudAuthorized = cloudAuthState?.data?.connected === true;
    const cloudAccountId = cloudAuthState?.data?.account_id;

    let changed = false;
    for (const [id, saved] of Object.entries(handles.sessionCache.locations)) {
      const storage = storageById.get(id);
      if (!storage || saved.revision !== storage.revision) {
        delete handles.sessionCache.locations[id];
        changed = true;
        continue;
      }
      const savedProviderDefinition = providerByType?.get(storage.provider_type);
      if (!providersReady || !savedProviderDefinition) continue;
      const hasAuthStatus = id === state.storageId && savedProviderDefinition.browser_auth && cloudStatusIsSuccess;
      const accountId = savedProviderDefinition.browser_auth
        ? hasAuthStatus
          ? (cloudAccountId ?? null)
          : storage.account_id
        : null;
      if (
        !savedProviderDefinition.locations.includes(saved.location.kind) ||
        saved.accountId !== accountId ||
        (hasAuthStatus && !cloudAuthorized)
      ) {
        delete handles.sessionCache.locations[id];
        changed = true;
      }
    }
    if (changed) rt.saveSession();
  };

  const onDirectSessionReady = () => {
    const state = get();
    if (handles.pendingExternalOp || state.externalFlow.kind === "opening") return;
    const { ctx } = rt.readServerContext();
    if (
      !ctx.metadataReady ||
      !ctx.activeStorage ||
      ctx.directSession === null ||
      state.restoredDirectSession === ctx.directSession
    ) {
      return;
    }
    const saved = handles.sessionCache.locations[state.storageId];
    rt.cancelExternalNavigation();
    set({
      location:
        saved?.revision === ctx.activeStorage.revision &&
        saved.accountId === null &&
        ctx.supportsLocation(saved.location)
          ? saved.location
          : { kind: "root" },
      parentLocation: undefined,
      restoredDirectSession: ctx.directSession,
    });
  };

  const onCloudSessionReady = () => {
    const state = get();
    if (state.externalFlow.kind === "opening" || rt.isExecutingNow()) return;
    const { ctx, appSettingsState } = rt.readServerContext();
    const appSettingsReady = appSettingsState?.status === "success" || appSettingsState?.status === "error";
    if (!ctx.metadataReady || !ctx.requiresAuth || !appSettingsReady || state.restoredCloudSession === ctx.cloudSession) {
      return;
    }
    actions.restoreDefaultCloudPath();
    rt.resetForStorageChange();
  };

  const onAuthSynced = (isPending: boolean, error: Error | null) => {
    const state = get();
    if (state.externalFlow.kind !== "opening" || !handles.pendingExternalOp || isPending) return;
    const { ctx } = rt.readServerContext();
    if (!ctx.cloudAuthorized) {
      const op = handles.pendingExternalOp;
      handles.pendingExternalOp = null;
      set({ externalFlow: { kind: "idle" } });
      op.reject(error ?? new NavigationError("auth_required"));
      return;
    }
    if (ctx.cloudSession !== state.restoredCloudSession) rt.cancelExternalNavigation();
  };

  const onDirectorySettled = ({
    data,
    isSuccess,
    isFetching,
    isError,
    error,
  }: {
    data?: DirectoryListing;
    isSuccess: boolean;
    isFetching: boolean;
    isError: boolean;
    error: Error | null;
  }) => {
    const state = get();
    const { ctx } = rt.readServerContext();

    // 1. Handle opening external navigation
    if (state.externalFlow.kind === "opening" && handles.pendingExternalOp) {
      const op = handles.pendingExternalOp;
      const current = resolveValidExternalStorage(
        queryClient.getQueryData<StorageInfo[]>(["storages"]),
        state.storageId,
        op.target,
      );
      if (!current) {
        rt.cancelExternalNavigation();
        return;
      }
      if (isError && !isFetching) {
        handles.pendingExternalOp = null;
        set({
          externalFlow: {
            kind: "failed",
            target: state.externalFlow.target,
            filesKey: state.externalFlow.filesKey,
          },
        });
        op.reject(error ?? new NavigationError("cancelled"));
        return;
      }
      if (!isSuccess || isFetching || !ctx.locationReady || !data?.location) return;
      try {
        op.guard();
      } catch (guardError) {
        handles.pendingExternalOp = null;
        set({ externalFlow: { kind: "idle" } });
        op.reject(guardError as Error);
        return;
      }
      const canonical = data.location;
      queryClient.setQueryData(["files", state.storageId, current.revision, canonical], data);
      handles.sessionCache.locations[state.storageId] = {
        revision: current.revision,
        accountId: ctx.cloudAccountId ?? null,
        location: canonical,
      };
      rt.saveSession();
      handles.pendingExternalOp = null;
      set({ location: canonical, parentLocation: undefined, externalFlow: { kind: "idle" } });
      op.resolve();
      return;
    }

    // 2. Handle manual retry recovery after failed external navigation
    if (state.externalFlow.kind === "failed" && isSuccess && !isFetching && data?.location) {
      queryClient.setQueryData(["files", state.storageId, ctx.activeStorage?.revision, data.location], data);
      set({ location: data.location, parentLocation: undefined, externalFlow: { kind: "idle" } });
      return;
    }

    // 3. Ordinary directory success: persist session + reconcile selection + check preview invalidation
    if (state.externalFlow.kind === "idle" && isSuccess && !isFetching && ctx.locationReady && data) {
      if (ctx.activeStorage && data.location) {
        handles.sessionCache.locations[state.storageId] = {
          revision: ctx.activeStorage.revision,
          accountId: ctx.cloudAccountId ?? null,
          location: data.location,
        };
        rt.saveSession();
      }
      const renamableIds = new Set(data.items.filter((item) => item.can_rename !== false).map((item) => item.id));
      const { selectedIds, pendingRenameRecord } = get();
      if (pendingRenameRecord?.kind !== "single") {
        const next = selectedIds.filter((id) => renamableIds.has(id));
        if (next.length !== selectedIds.length) set({ selectedIds: next });
      }

      // If an accepted or in-flight preview exists for this session and any selected item's name changed under the same file ID,
      // bump previewEpoch so even reverting the name or late arrival cannot resurrect the old preview.
      const currentState = get();
      const { acceptedPreview, pendingPreview, previewEpoch } = currentState;
      const trackedContextKey = pendingPreview?.contextKey ??
        (acceptedPreview?.session === ctx.workspaceSession && acceptedPreview.epoch === previewEpoch
          ? acceptedPreview.contextKey
          : null);
      if (trackedContextKey !== null) {
        const selectedFiles = selectRenamableSelectedFiles(data.items, currentState.sort, currentState.selectedIds);
        const nextContextKey = buildPreviewContextKey(
          ctx.workspaceSession,
          selectedFiles,
          currentState.rules,
          currentState.sort,
        );
        if (nextContextKey !== trackedContextKey) rt.invalidatePreviewForChanges();
      }
    }
  };

  const onWorkspaceSessionChanged = (workspaceSession: string) => {
    if (rt.isExecutingNow() || get().previewSyncedSession === workspaceSession) return;
    set({ previewSyncedSession: workspaceSession });
    rt.resetForStorageChange();
  };

  return {
    onSessionInitialized,
    onStoragesSynced,
    onDirectSessionReady,
    onCloudSessionReady,
    onAuthSynced,
    onDirectorySettled,
    onWorkspaceSessionChanged,
  };
}
