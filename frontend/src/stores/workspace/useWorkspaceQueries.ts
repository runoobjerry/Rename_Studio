import { createContext, useContext, useMemo } from "react";
import { useIsMutating, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { useShallow } from "zustand/react/shallow";
import {
  fetchRules,
  fetchStorageAuthStatus,
  fetchStorageProviders,
  fetchStorages,
} from "../../api/client";
import { useAppSettings } from "../../features/settings/useAppSettings";
import type { DirectoryListing } from "../../types";
import { fetchWorkspaceDirectory } from "./fetchWorkspaceDirectory";
import { deriveStorageContext, getExternalFilesKey, type DerivedStorageContext } from "./selectors";
import type { WorkspaceStoreApi } from "./types";
import { useWorkspaceStoreSync } from "./useWorkspaceStoreSync";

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
): WorkspaceQuerySnapshot {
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
      isExecuting: Boolean(s.pendingRenameRecord),
    })),
  );

  const externalPending = externalFlow.kind === "opening";
  const externalFilesKey = getExternalFilesKey(externalFlow);

  const storages = useQuery({ queryKey: ["storages"], queryFn: fetchStorages });
  const providerDefinitions = useQuery({ queryKey: ["storage-providers"], queryFn: fetchStorageProviders });
  const definitions = useQuery({ queryKey: ["rules"], queryFn: fetchRules });

  const activeStorage = storages.data?.find((storage) => storage.storage_id === storageId);
  const activeProviderDefinition = activeStorage
    ? providerDefinitions.data?.find((entry) => entry.provider_type === activeStorage.provider_type)
    : undefined;
  const cloudStatus = useQuery({
    queryKey: ["storage-auth", storageId, activeStorage?.revision],
    queryFn: () => fetchStorageAuthStatus(storageId),
    enabled: providerDefinitions.isSuccess && activeProviderDefinition?.browser_auth === true,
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

  const providerDefinitionError = useMemo(
    () =>
      providerDefinitions.error ??
      (ctx.activeStorage && providerDefinitions.isSuccess && !ctx.providerDefinition
        ? new Error(t("errors:storageServiceInfoUnavailable"))
        : null),
    [providerDefinitions.error, ctx.activeStorage, providerDefinitions.isSuccess, ctx.providerDefinition, t],
  );

  const files = useQuery({
    queryKey: ctx.directoryKey,
    queryFn: (context) =>
      fetchWorkspaceDirectory({
        store,
        queryClient,
        storageId,
        revision: ctx.activeStorage?.revision,
        location,
        parentLocation,
        context,
      }),
    ...(externalFilesKey ? { retry: false } : {}),
    ...(externalPending ? { staleTime: Infinity } : {}),
    enabled: !isExecuting && Boolean(ctx.activeStorage) && ctx.locationReady,
  });

  const appSettingsReady = appSettings.isSuccess || appSettings.isError;
  useWorkspaceStoreSync({
    store,
    storageId,
    restoredDirectSession,
    restoredCloudSession,
    externalFlowKind: externalFlow.kind,
    isExecuting,
    ctx,
    storages,
    providerDefinitions,
    cloudStatus,
    files,
    appSettingsReady,
  });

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
