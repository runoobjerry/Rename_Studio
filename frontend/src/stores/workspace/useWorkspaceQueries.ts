import { createContext, useContext, useEffect, useMemo } from "react";
import { useIsMutating, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { useShallow } from "zustand/react/shallow";
import {
  fetchRules,
  fetchStorageAuthStatus,
  fetchStorageFiles,
  fetchStorageProviders,
  fetchStorages,
} from "../../api/client";
import { useAppSettings } from "../../features/settings/useAppSettings";
import { NavigationError } from "../../integrations/browser/navigation";
import type { DirectoryListing } from "../../types";
import { hasDirectoryStructureChanged } from "./directoryStructure";
import { deriveStorageContext, getExternalFilesKey, type DerivedStorageContext } from "./selectors";
import type { WorkspaceStoreApi } from "./types";

export interface WorkspaceQuerySnapshot {
  ctx: DerivedStorageContext;
  storages: ReturnType<typeof useQuery<Awaited<ReturnType<typeof fetchStorages>>>>;
  providerDefinitions: ReturnType<typeof useQuery<Awaited<ReturnType<typeof fetchStorageProviders>>>>;
  providerDefinitionError: Error | null;
  cloudStatus: ReturnType<typeof useQuery<Awaited<ReturnType<typeof fetchStorageAuthStatus>>>>;
  files: ReturnType<typeof useQuery<DirectoryListing>>;
  definitions: ReturnType<typeof useQuery<Awaited<ReturnType<typeof fetchRules>>>>;
  appSettings: ReturnType<typeof useAppSettings>;
  appSettingsReady: boolean;
  settingsLoading: boolean;
  activeMutations: number;
}

export const WorkspaceQueryContext = createContext<WorkspaceQuerySnapshot | null>(null);

export function useWorkspaceQueryContext(): WorkspaceQuerySnapshot {
  const ctx = useContext(WorkspaceQueryContext);
  if (!ctx) throw new Error("useWorkspaceQueryContext requires WorkspaceStoreProvider");
  return ctx;
}

export function useWorkspaceQueries(
  store: WorkspaceStoreApi,
  options: { autoRestoreCloud?: boolean } = {},
): WorkspaceQuerySnapshot {
  const { autoRestoreCloud = true } = options;
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const appSettings = useAppSettings();
  const activeMutations = useIsMutating();

  const {
    storageId,
    location,
    parentLocation,
    restoredDirectSession,
    restoredCloudSession,
    externalFlow,
    pauseFileQueries,
    isExecuting,
  } = useStore(
    store,
    useShallow((s) => ({
      storageId: s.storageId,
      location: s.location,
      parentLocation: s.parentLocation,
      restoredDirectSession: s.restoredDirectSession,
      restoredCloudSession: s.restoredCloudSession,
      externalFlow: s.externalFlow,
      pauseFileQueries: Boolean(s.pendingRenameRecord),
      isExecuting: Boolean(s.pendingRenameRecord) || s.executionStatus === "pending" || s.singleStatus === "pending",
    })),
  );

  const externalPending = externalFlow.kind === "opening";
  const externalFilesKey = getExternalFilesKey(externalFlow);

  useEffect(() => {
    store.getState().commands.onSessionInitialized();
  }, [store]);

  const storages = useQuery({ queryKey: ["storages"], queryFn: fetchStorages });
  const providerDefinitions = useQuery({ queryKey: ["storage-providers"], queryFn: fetchStorageProviders });
  const definitions = useQuery({ queryKey: ["rules"], queryFn: fetchRules });

  const activeStorage = storages.data?.find((storage) => storage.storage_id === storageId);
  const cloudStatus = useQuery({
    queryKey: ["storage-auth", storageId, activeStorage?.revision],
    queryFn: () => fetchStorageAuthStatus(storageId),
    enabled:
      providerDefinitions.isSuccess &&
      Boolean(activeStorage) &&
      providerDefinitions.data?.find((entry) => entry.provider_type === activeStorage?.provider_type)?.browser_auth === true,
    ...(externalPending ? { staleTime: Infinity } : {}),
  });

  const ctx = useMemo(
    () =>
      deriveStorageContext(
        { storageId, location, restoredDirectSession, restoredCloudSession, externalFlow },
        storages.data,
        providerDefinitions.data,
        providerDefinitions.isSuccess,
        cloudStatus.data,
      ),
    [
      storageId,
      location,
      restoredDirectSession,
      restoredCloudSession,
      externalFlow,
      storages.data,
      providerDefinitions.data,
      providerDefinitions.isSuccess,
      cloudStatus.data,
    ],
  );

  const providerDefinitionError =
    providerDefinitions.error ??
    (ctx.activeStorage && providerDefinitions.isSuccess && !ctx.providerDefinition
      ? new Error(t("errors:storageServiceInfoUnavailable"))
      : null);

  const files = useQuery({
    queryKey: ctx.directoryKey,
    queryFn: async (context) => {
      const state = store.getState();
      const unknown = state.unknownExecution;
      const verify =
        Boolean(unknown) &&
        unknown!.storageId === storageId &&
        JSON.stringify(unknown!.location) === JSON.stringify(location);
      const refresh = verify || state.commands.getManualRefreshKey() === JSON.stringify(context.queryKey);
      const signal = refresh ? context.signal : undefined;
      const target = state.externalFlow.kind !== "idle" ? state.externalFlow.target : null;
      const hasExternalKey = state.externalFlow.kind !== "idle";

      const result = refresh
        ? await fetchStorageFiles(storageId, location, true)
        : hasExternalKey
          ? await fetchStorageFiles(storageId, location, true, undefined, true)
          : parentLocation
            ? await fetchStorageFiles(storageId, location, false, parentLocation)
            : await fetchStorageFiles(storageId, location);

      if (target) {
        const { storage } = target;
        if (
          result.storage_id !== storage.storage_id ||
          result.revision !== storage.revision ||
          !result.location ||
          !["root", "id"].includes(result.location.kind)
        ) {
          throw new NavigationError("cancelled");
        }
        target.validateListing(result);
      }

      if (
        refresh &&
        !signal?.aborted &&
        result.storage_id === storageId &&
        result.revision === ctx.activeStorage?.revision &&
        hasDirectoryStructureChanged(queryClient, storageId, result)
      ) {
        queryClient.removeQueries({
          queryKey: ["files", storageId, result.revision],
          predicate: (query) => JSON.stringify(query.queryKey) !== JSON.stringify(context.queryKey),
        });
      }

      if (
        verify &&
        unknown &&
        !signal?.aborted &&
        result.storage_id === storageId &&
        result.revision === ctx.activeStorage?.revision
      ) {
        store.getState().commands.confirmDirectoryVerified(unknown);
      }

      return result;
    },
    ...(externalFilesKey ? { retry: false } : {}),
    ...(externalPending ? { staleTime: Infinity } : {}),
    enabled: !pauseFileQueries && Boolean(ctx.activeStorage) && ctx.locationReady,
  });

  // 1. Sync storages & provider definitions -> prune session / fallback active storage / validate external nav
  useEffect(() => {
    if (!storages.isSuccess) return;
    store.getState().commands.onStoragesSynced(storages.data, providerDefinitions.data, providerDefinitions.isSuccess);
  }, [
    store, storages.isSuccess, storages.data, providerDefinitions.isSuccess, providerDefinitions.data,
    storageId, cloudStatus.isSuccess, cloudStatus.data, externalFlow.kind,
  ]);

  // 2. Restore direct (non-OAuth) session when provider metadata becomes ready
  useEffect(() => {
    store.getState().commands.onDirectSessionReady();
  }, [store, ctx.metadataReady, ctx.activeStorage, storageId, ctx.directSession, restoredDirectSession, externalFlow.kind]);

  // 3. Auto-restore cloud session when provider metadata + auth + appSettings are ready
  const appSettingsReady = appSettings.isSuccess || appSettings.isError;
  useEffect(() => {
    if (!autoRestoreCloud) return;
    store.getState().commands.onCloudSessionReady();
  }, [
    store, autoRestoreCloud, externalFlow.kind, isExecuting, ctx.metadataReady,
    ctx.requiresAuth, ctx.cloudSession, restoredCloudSession, appSettingsReady,
  ]);

  // 4. Sync auth status transitions for external navigation
  useEffect(() => {
    store.getState().commands.onAuthSynced(cloudStatus.isPending, cloudStatus.error);
  }, [store, cloudStatus.data, cloudStatus.isPending, cloudStatus.isSuccess, cloudStatus.error, externalFlow.kind]);

  // 5. Sync directory settlement -> persist session, reconcile selection, resolve/fail external nav
  useEffect(() => {
    store.getState().commands.onDirectorySettled({
      data: files.data,
      isSuccess: files.isSuccess,
      isFetching: files.isFetching,
      isError: files.isError,
      error: files.error,
    });
  }, [
    store, files.data, files.dataUpdatedAt, files.isSuccess, files.isFetching,
    files.isError, files.error, ctx.locationReady, externalFlow.kind,
  ]);

  // 6. Sync workspace session change -> clear selection & invalidate preview
  useEffect(() => {
    store.getState().commands.onWorkspaceSessionChanged(ctx.workspaceSession);
  }, [store, ctx.workspaceSession, isExecuting]);

  const settingsLoading =
    storages.isPending ||
    providerDefinitions.isPending ||
    (ctx.metadataReady && ctx.requiresAuth && cloudStatus.isPending);

  return useMemo(
    () => ({
      ctx,
      storages,
      providerDefinitions,
      providerDefinitionError,
      cloudStatus,
      files,
      definitions,
      appSettings,
      appSettingsReady,
      settingsLoading,
      activeMutations,
    }),
    [
      ctx, storages, providerDefinitions, providerDefinitionError, cloudStatus, files,
      definitions, appSettings, appSettingsReady, settingsLoading, activeMutations,
    ],
  );
}
