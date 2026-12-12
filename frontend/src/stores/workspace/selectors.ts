import type { TFunction } from "i18next";
import { ApiError } from "../../api/client";
import { errorMessage, translateMessage } from "../../i18n/messages";
import { sortFileItems, type FileSort } from "../../features/files/fileSort";
import type {
  AuthorizationStatus,
  FileItem,
  PreviewResponse,
  RuleSpec,
  StorageInfo,
  StorageLocation,
  StorageProviderDefinition,
} from "../../types";
import type {
  NavigationSlice,
  PreviewSlice,
  SingleRenameSlice,
  SingleRenameTarget,
} from "./types";

function buildDirectoryKey(
  storageId: string,
  revision: number | undefined,
  location: StorageLocation,
  externalFilesKey?: string | null,
): readonly unknown[] {
  const key = ["files", storageId, revision, location];
  return externalFilesKey ? [...key, externalFilesKey] : key;
}

export function getExternalFilesKey(externalFlow: NavigationSlice["externalFlow"]): string | null {
  return externalFlow.kind === "idle" ? null : externalFlow.filesKey;
}

export interface DerivedStorageContext {
  activeStorage: StorageInfo | undefined;
  providerType: string;
  providerDefinition: StorageProviderDefinition | undefined;
  metadataReady: boolean;
  requiresAuth: boolean;
  supportsLocalPicker: boolean;
  supportsLocation: (value: StorageLocation) => boolean;
  cloudAccountId: string | null | undefined;
  cloudAuthorized: boolean;
  cloudSession: string | null;
  cloudReady: boolean;
  directSession: string | null;
  locationReady: boolean;
  workspaceSession: string;
  directoryKey: readonly unknown[];
  storageName: string;
}

export function deriveStorageContext(
  nav: Pick<
    NavigationSlice,
    "storageId" | "location" | "restoredDirectSession" | "restoredCloudSession" | "externalFlow"
  >,
  storagesData: StorageInfo[] | undefined,
  providersData: StorageProviderDefinition[] | undefined,
  providersIsSuccess: boolean,
  cloudStatusData: AuthorizationStatus | undefined,
): DerivedStorageContext {
  const { storageId, location, restoredDirectSession, restoredCloudSession, externalFlow } = nav;
  const activeStorage = storagesData?.find((storage) => storage.storage_id === storageId);
  const providerType = activeStorage?.provider_type ?? "";
  const providerDefinition = providersData?.find((entry) => entry.provider_type === providerType);
  const metadataReady = providersIsSuccess && Boolean(providerDefinition);
  const requiresAuth = providerDefinition?.browser_auth === true;
  const supportsLocalPicker = metadataReady && providerDefinition?.local_picker === true;
  const supportsLocation = (value: StorageLocation) =>
    providerDefinition?.locations.includes(value.kind) === true;
  // 保留已知账号身份；元数据刷新失败只暂停读取，不把它误判为账号断开。
  const cloudAccountId = requiresAuth ? cloudStatusData?.account_id : null;
  const cloudAuthorized = requiresAuth && cloudStatusData?.connected === true;
  const cloudSession = cloudAuthorized
    ? JSON.stringify([storageId, activeStorage?.revision, cloudAccountId ?? null])
    : null;
  const cloudReady = metadataReady && cloudAuthorized && restoredCloudSession === cloudSession;
  const directSession =
    providerDefinition?.browser_auth === false && activeStorage
      ? JSON.stringify([storageId, activeStorage.revision])
      : null;
  const directReady = directSession !== null && restoredDirectSession === directSession;
  const locationReady = metadataReady && supportsLocation(location) && (directReady || cloudReady);
  const workspaceKey = JSON.stringify([storageId, activeStorage?.revision, location]);
  const workspaceSession = JSON.stringify([workspaceKey, cloudSession]);
  const directoryKey = buildDirectoryKey(
    storageId,
    activeStorage?.revision,
    location,
    getExternalFilesKey(externalFlow),
  );
  const storageName = activeStorage?.name ?? storageId;

  return {
    activeStorage,
    providerType,
    providerDefinition,
    metadataReady,
    requiresAuth,
    supportsLocalPicker,
    supportsLocation,
    cloudAccountId,
    cloudAuthorized,
    cloudSession,
    cloudReady,
    directSession,
    locationReady,
    workspaceSession,
    directoryKey,
    storageName,
  };
}

export function filterRenamableSelectedFiles(
  sortedItems: readonly FileItem[],
  selectedIds: readonly string[],
): FileItem[] {
  if (!selectedIds.length || !sortedItems.length) return [];
  const selected = new Set(selectedIds);
  return sortedItems.filter((item) => item.can_rename !== false && selected.has(item.id));
}

export function selectRenamableSelectedFiles(
  items: readonly FileItem[],
  sort: FileSort,
  selectedIds: readonly string[],
): FileItem[] {
  if (!selectedIds.length || !items.length) return [];
  return filterRenamableSelectedFiles(sortFileItems(items, sort), selectedIds);
}

export function buildPreviewContextKey(
  workspaceSession: string,
  selectedFiles: readonly Pick<FileItem, "id" | "name">[],
  rules: readonly RuleSpec[],
  sort: FileSort,
): string {
  return JSON.stringify([
    workspaceSession,
    selectedFiles.map(({ id, name }) => [id, name]),
    rules,
    sort,
  ]);
}

export function derivePreviewData(
  preview: Pick<PreviewSlice, "previewSyncedSession" | "acceptedPreview" | "previewEpoch">,
  workspaceSession: string,
  previewContextKey: string,
): PreviewResponse | undefined {
  if (preview.previewSyncedSession !== workspaceSession) return undefined;
  const accepted = preview.acceptedPreview;
  if (!accepted || accepted.session !== workspaceSession) return undefined;
  return accepted.epoch === preview.previewEpoch && accepted.contextKey === previewContextKey
    ? accepted.response
    : { ...accepted.response, valid: false };
}

export function derivePreviewError(
  preview: Pick<PreviewSlice, "previewError" | "previewEpoch">,
  t: TFunction,
): string | undefined {
  const errState = preview.previewError;
  if (!errState || errState.epoch !== preview.previewEpoch) return undefined;
  let message = errorMessage(errState.error, t);
  if (errState.error instanceof ApiError && errState.error.code === "VALIDATION_ERROR") {
    const fileIds = errState.error.details.file_ids;
    if (Array.isArray(fileIds)) {
      const names = fileIds.flatMap((id: unknown) => {
        const name = typeof id === "string" ? errState.fileNames.get(id) : undefined;
        return name === undefined ? [] : [name];
      });
      if (names.length) message += `\n${names.map((name) => `• ${name}`).join("\n")}`;
    }
  }
  return message;
}

function isSingleRenameMissingFile(singleError: SingleRenameSlice["singleError"]): boolean {
  return Boolean(
    singleError &&
      typeof singleError === "object" &&
      "code" in singleError &&
      singleError.code === "NOT_FOUND",
  );
}

export function deriveSingleRenameTarget(
  single: Pick<SingleRenameSlice, "singleTarget" | "singleStatus" | "singleError">,
  workspaceSession: string,
  selectedFile: FileItem | undefined,
): SingleRenameTarget | null {
  const { singleTarget, singleStatus, singleError } = single;
  if (!singleTarget || singleTarget.workspaceSession !== workspaceSession) return null;
  if (singleStatus === "pending" || isSingleRenameMissingFile(singleError)) return singleTarget;
  if (!selectedFile || selectedFile.id !== singleTarget.file.id || selectedFile.name !== singleTarget.file.name) {
    return null;
  }
  return singleTarget;
}

export function formatSingleRenameError(
  singleError: SingleRenameSlice["singleError"],
  t: TFunction,
): string | undefined {
  if (!singleError) return undefined;
  return typeof singleError === "object" && "message" in singleError
    ? errorMessage(singleError, t, "singleRename")
    : translateMessage(singleError, t);
}

export function deriveCanRename(
  ctx: Pick<DerivedStorageContext, "metadataReady" | "providerDefinition">,
  externalPending: boolean,
  pickingLocalRoot: boolean,
): boolean {
  return !externalPending && ctx.metadataReady && ctx.providerDefinition?.can_rename === true && !pickingLocalRoot;
}

export function deriveReadyStorage(
  ctx: Pick<DerivedStorageContext, "activeStorage" | "locationReady">,
  canRename: boolean,
  filesIsFetching: boolean,
  filesError: Error | null,
): StorageInfo | undefined {
  return ctx.activeStorage && canRename && ctx.locationReady && !ctx.activeStorage.busy && !filesIsFetching && !filesError
    ? ctx.activeStorage
    : undefined;
}

export function deriveCanSingleRename(params: {
  ctx: Pick<DerivedStorageContext, "activeStorage" | "locationReady">;
  canRename: boolean;
  filesIsSuccess: boolean;
  filesIsFetching: boolean;
  filesError: Error | null;
  previewStatus: PreviewSlice["previewStatus"];
  executionStatus: PreviewSlice["executionStatus"];
  hasUnknownExecution: boolean;
  hasPendingRenameRecord: boolean;
  selectedCount: number;
  singleStatus: SingleRenameSlice["singleStatus"];
  singleError: SingleRenameSlice["singleError"];
}): boolean {
  return (
    params.canRename &&
    params.ctx.locationReady &&
    Boolean(params.ctx.activeStorage) &&
    !params.ctx.activeStorage?.busy &&
    params.filesIsSuccess &&
    !params.filesIsFetching &&
    !params.filesError &&
    params.previewStatus !== "pending" &&
    params.executionStatus !== "pending" &&
    !params.hasUnknownExecution &&
    !params.hasPendingRenameRecord &&
    params.selectedCount === 1 &&
    params.singleStatus !== "pending" &&
    !isSingleRenameMissingFile(params.singleError)
  );
}

export function deriveBatchExecutionErrors(
  batchError: Error | null,
  unknownPreviewId: string | undefined,
  executionPreviewId: string | undefined,
  t: TFunction,
): { revalidationError: string | undefined; executeError: string | undefined } {
  const revalidationError =
    batchError instanceof ApiError && batchError.details.execution_started === false
      ? errorMessage(batchError, t)
      : undefined;
  const executeError = batchError
    ? unknownPreviewId === executionPreviewId
      ? t("files:verification.required")
      : errorMessage(batchError, t)
    : undefined;
  return { revalidationError, executeError };
}
