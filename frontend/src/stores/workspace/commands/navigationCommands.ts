import { pickStorageFolder } from "../../../api/client";
import { readDefaultCloudLocation } from "../../../features/files/defaultCloudLocation";
import type { FileSort } from "../../../features/files/fileSort";
import { NavigationError, type ExternalNavigationTarget } from "../../../integrations/browser/navigation";
import { clearWorkspaceSession } from "../../../workspace/workspaceSession";
import type { AuthorizationStatus, DirectoryListing, StorageLocation } from "../../../types";
import { rootNavigationReset, type WorkspaceRuntime } from "./runtime";

export function createNavigationCommands(rt: WorkspaceRuntime) {
  const { deps, set, get, handles } = rt;
  const { queryClient, notify, saveAppSettings } = deps;

  const setLocation = (next: StorageLocation, parent?: StorageLocation) => {
    rt.cancelExternalNavigation();
    set({ location: next, parentLocation: next.kind === "id" ? parent : undefined });
  };

  const setPath = (value: string) => setLocation(value ? { kind: "path", value } : { kind: "root" });

  const selectStorage = (nextStorageId: string) => {
    rt.cancelExternalNavigation();
    if (nextStorageId === get().storageId) return;
    set({ storageId: nextStorageId, ...rootNavigationReset });
  };

  const resetWorkspaceSession = () => {
    handles.sessionCache = { version: 1, activeStorageId: "default-local", locations: {} };
    if (!clearWorkspaceSession()) rt.warnSessionUnavailable();
    rt.cancelExternalNavigation();
    set({ storageId: "default-local", ...rootNavigationReset });
  };

  const restoreDefaultCloudPath = () => {
    if (handles.pendingExternalOp || get().externalFlow.kind === "opening") return;
    const { ctx, appSettingsState } = rt.readServerContext();
    if (!ctx.metadataReady || !ctx.requiresAuth) return;
    const { storageId } = get();
    const saved = handles.sessionCache.locations[storageId];
    const rememberedLocation =
      ctx.cloudAuthorized &&
      ctx.activeStorage &&
      saved?.revision === ctx.activeStorage.revision &&
      saved.accountId === (ctx.cloudAccountId ?? null) &&
      ctx.supportsLocation(saved.location)
        ? saved.location
        : undefined;
    const defaultLocation: StorageLocation =
      ctx.cloudAuthorized && ctx.cloudAccountId && appSettingsState?.data
        ? readDefaultCloudLocation(appSettingsState.data.preferences, storageId, ctx.cloudAccountId)
        : { kind: "root" };
    if (!rememberedLocation && appSettingsState?.status === "error") {
      notify({ key: "files:notifications.defaultUnavailable" }, "warning");
    }
    const restoredLocation = rememberedLocation ?? defaultLocation;
    rt.cancelExternalNavigation();
    set({
      location: ctx.supportsLocation(restoredLocation) ? restoredLocation : { kind: "root" },
      parentLocation: undefined,
      restoredCloudSession: ctx.cloudSession,
    });
  };

  const setDefaultCloudPath = () => {
    const { ctx, filesState } = rt.readServerContext();
    if (
      !ctx.cloudAccountId ||
      !ctx.cloudReady ||
      filesState?.status !== "success" ||
      filesState?.fetchStatus === "fetching" ||
      filesState?.error ||
      !filesState?.data?.location
    ) {
      return;
    }
    const { storageId } = get();
    void saveAppSettings({
      cloud_default_locations: {
        [storageId]: { account_id: ctx.cloudAccountId, location: filesState.data.location },
      },
    })
      .then(() => notify({ key: "files:notifications.defaultSaved" }))
      .catch((error: Error) =>
        notify({ key: "files:notifications.defaultSaveFailed", error, errorContext: "settings" }, "error"),
      );
  };

  const refreshFiles = () => {
    const { ctx, filesState } = rt.readServerContext();
    const keyString = JSON.stringify(ctx.directoryKey);
    if (!ctx.locationReady || filesState?.fetchStatus === "fetching" || handles.manualRefreshOp?.key === keyString) {
      return;
    }
    const operation = { key: keyString };
    handles.manualRefreshOp = operation;
    void queryClient.refetchQueries({ queryKey: ctx.directoryKey, exact: true }).then(() => {
      if (handles.manualRefreshOp !== operation) return;
      handles.manualRefreshOp = null;
      const latestState = queryClient.getQueryState<DirectoryListing>(ctx.directoryKey);
      if (latestState?.error) {
        notify(
          { key: "files:notifications.refreshFailed", error: latestState.error, errorContext: "directory" },
          "error",
        );
      } else {
        notify({ key: "files:notifications.refreshed" });
      }
    });
  };

  const pickLocalRoot = async () => {
    const { storageId, pickingLocalRoot } = get();
    if (pickingLocalRoot) return;
    set({ pickingLocalRoot: true, pickLocalRootError: null });
    try {
      const settings = await pickStorageFolder(storageId);
      if (!settings.selected) return;
      await queryClient.invalidateQueries({ queryKey: ["storages"] });
      setPath("");
      rt.resetForStorageChange();
      notify({ key: "files:notifications.rootSelected" });
      await queryClient.invalidateQueries({ queryKey: ["files", storageId] });
    } catch (error) {
      set({ pickLocalRootError: error as Error });
      notify({ key: "files:notifications.pickFailed", error: error as Error }, "error");
    } finally {
      set({ pickingLocalRoot: false });
    }
  };

  const navigateLocation = (next: StorageLocation, parent?: StorageLocation) => {
    const { ctx, filesState } = rt.readServerContext();
    if (
      !ctx.locationReady ||
      !ctx.supportsLocation(next) ||
      filesState?.fetchStatus === "fetching" ||
      rt.isExecutingNow() ||
      get().pickingLocalRoot ||
      ctx.activeStorage?.busy
    ) {
      return;
    }
    setLocation(next, parent);
  };

  const navigatePath = (nextPath: string) =>
    navigateLocation(nextPath ? { kind: "path", value: nextPath } : { kind: "root" });

  const changeSort = (nextSort: FileSort) => {
    if (rt.isExecutingNow()) return;
    set({ sort: nextSort });
    rt.invalidatePreviewForChanges();
  };

  /**
   * Synchronously validates pre-flight guards and reserves the navigation slot before
   * returning a Promise, so callers can reject duplicates before emitting "accepted".
   */
  const openExternalTarget = (
    target: ExternalNavigationTarget,
    beforeSwitch: () => void,
    guard: () => void,
  ): Promise<void> => {
    const { filesState } = rt.readServerContext();
    if (handles.pendingExternalOp || get().externalFlow.kind === "opening" || filesState?.fetchStatus === "fetching") {
      throw new NavigationError("busy");
    }
    const { storage } = target;
    const auth = queryClient.getQueryData<AuthorizationStatus>([
      "storage-auth",
      storage.storage_id,
      storage.revision,
    ]);
    if (auth && !auth.connected) throw new NavigationError("auth_required");
    if (auth && !target.matchesAccount(auth.account_id)) throw new NavigationError("cancelled");

    return new Promise<void>((resolve, reject) => {
      const filesKey = crypto.randomUUID();
      handles.pendingExternalOp = { target, guard, resolve, reject };
      set({
        storageId: storage.storage_id,
        location: target.location,
        parentLocation: undefined,
        restoredCloudSession: JSON.stringify([
          storage.storage_id,
          storage.revision,
          auth?.account_id ?? storage.account_id,
        ]),
        restoredDirectSession: null,
        externalFlow: { kind: "opening", target, filesKey },
      });
      beforeSwitch();
    });
  };

  return {
    selectStorage,
    setLocation,
    setPath,
    navigateLocation,
    navigatePath,
    changeSort,
    restoreDefaultCloudPath,
    setDefaultCloudPath,
    refreshFiles,
    pickLocalRoot,
    resetWorkspaceSession,
    openExternalTarget,
    cancelExternalNavigation: rt.cancelExternalNavigation,
    getManualRefreshKey: () => handles.manualRefreshOp?.key ?? null,
  };
}
