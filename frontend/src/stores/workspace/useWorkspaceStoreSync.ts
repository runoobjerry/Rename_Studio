import { useEffect } from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import type {
  AuthorizationStatus,
  DirectoryListing,
  StorageInfo,
  StorageProviderDefinition,
} from "../../types";
import type { DerivedStorageContext } from "./selectors";
import type { ExternalFlow, WorkspaceStoreApi } from "./types";

export interface UseWorkspaceStoreSyncParams {
  store: WorkspaceStoreApi;
  storageId: string;
  restoredDirectSession: string | null;
  restoredCloudSession: string | null;
  externalFlowKind: ExternalFlow["kind"];
  isExecuting: boolean;
  ctx: DerivedStorageContext;
  storages: UseQueryResult<StorageInfo[]>;
  providerDefinitions: UseQueryResult<StorageProviderDefinition[]>;
  cloudStatus: UseQueryResult<AuthorizationStatus>;
  files: UseQueryResult<DirectoryListing>;
  appSettingsReady: boolean;
}

export function useWorkspaceStoreSync({
  store,
  storageId,
  restoredDirectSession,
  restoredCloudSession,
  externalFlowKind,
  isExecuting,
  ctx,
  storages,
  providerDefinitions,
  cloudStatus,
  files,
  appSettingsReady,
}: UseWorkspaceStoreSyncParams): void {
  // 0. Notify store once initial persisted session has been read
  useEffect(() => {
    store.getState().commands.onSessionInitialized();
  }, [store]);

  // 1. Sync storages & provider definitions -> prune session / fallback active storage / validate external nav
  useEffect(() => {
    if (!storages.isSuccess) return;
    store.getState().commands.onStoragesSynced(storages.data, providerDefinitions.data, providerDefinitions.isSuccess);
  }, [
    store, storages.isSuccess, storages.data, providerDefinitions.isSuccess, providerDefinitions.data,
    storageId, cloudStatus.isSuccess, cloudStatus.data, externalFlowKind,
  ]);

  // 2. Restore direct (non-OAuth) session when provider metadata becomes ready
  useEffect(() => {
    store.getState().commands.onDirectSessionReady();
  }, [store, ctx.metadataReady, ctx.activeStorage, storageId, ctx.directSession, restoredDirectSession, externalFlowKind]);

  // 3. Auto-restore cloud session when provider metadata + auth + appSettings are ready
  useEffect(() => {
    store.getState().commands.onCloudSessionReady();
  }, [
    store, externalFlowKind, isExecuting, ctx.metadataReady,
    ctx.requiresAuth, ctx.cloudSession, restoredCloudSession, appSettingsReady,
  ]);

  // 4. Sync auth status transitions for external navigation
  useEffect(() => {
    store.getState().commands.onAuthSynced(cloudStatus.isPending, cloudStatus.error);
  }, [store, cloudStatus.data, cloudStatus.isPending, cloudStatus.isSuccess, cloudStatus.error, externalFlowKind]);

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
    files.isError, files.error, ctx.locationReady, externalFlowKind,
  ]);

  // 6. Sync workspace session change -> clear selection & invalidate preview
  useEffect(() => {
    store.getState().commands.onWorkspaceSessionChanged(ctx.workspaceSession);
  }, [store, ctx.workspaceSession, isExecuting]);
}
