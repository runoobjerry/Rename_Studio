import { ApiError, executeStorageSingleRename } from "../../../api/client";
import { isInDirectory } from "../../../features/files/directoryIdentity";
import type { PendingRenameRecord } from "../../../features/rename/renameRecord";
import type { DirectoryListing, FileItem } from "../../../types";
import { deriveCanRename, deriveCanSingleRename, selectRenamableSelectedFiles } from "../selectors";
import type { SingleRenameTarget } from "../types";
import { idleSingleState, type WorkspaceRuntime } from "./runtime";

export function createSingleRenameCommands(rt: WorkspaceRuntime) {
  const { deps, set, get, handles } = rt;
  const { queryClient, notify } = deps;

  const recordSingleUnknown = (record: PendingRenameRecord, operationId: string) => {
    const [item] = record.items;
    get().setUnknownExecution({
      storageId: record.storageId,
      location: record.location,
      previewId: operationId,
      items: [
        {
          file_id: item.before.id,
          original_name: item.before.name,
          new_name: item.targetName,
          changed: true,
          valid: true,
          conflict: false,
          error: null,
        },
      ],
    });
  };

  const computeSingleRenameAvailability = () => {
    const state = get();
    const { ctx, filesState } = rt.readServerContext();
    const selectedFiles = selectRenamableSelectedFiles(filesState?.data?.items ?? [], state.sort, state.selectedIds);
    const selectedFile = ctx.locationReady && selectedFiles.length === 1 ? selectedFiles[0] : undefined;
    const canRename = deriveCanRename(ctx, state.externalFlow.kind === "opening", state.pickingLocalRoot);
    const canSingleRename = deriveCanSingleRename({
      ctx,
      canRename,
      filesIsSuccess: filesState?.status === "success",
      filesIsFetching: filesState?.fetchStatus === "fetching",
      filesError: filesState?.error ?? null,
      previewStatus: state.previewStatus,
      executionStatus: state.executionStatus,
      hasUnknownExecution: Boolean(state.unknownExecution),
      hasPendingRenameRecord: Boolean(state.pendingRenameRecord),
      selectedCount: selectedFiles.length,
      singleStatus: state.singleStatus,
      singleError: state.singleError,
    });
    return { ctx, selectedFile, canSingleRename };
  };

  const openSingleRename = (fileId: string) => {
    const { ctx, selectedFile, canSingleRename } = computeSingleRenameAvailability();
    if (!canSingleRename || !selectedFile || selectedFile.id !== fileId) return;
    const dot = selectedFile.is_directory ? -1 : selectedFile.name.lastIndexOf(".");
    const extension = dot > 0 ? selectedFile.name.slice(dot) : "";
    set({
      singleTarget: {
        file: structuredClone(selectedFile),
        name: extension ? selectedFile.name.slice(0, dot) : selectedFile.name,
        extension,
        workspaceSession: ctx.workspaceSession,
        revision: ctx.activeStorage!.revision,
      },
      singleError: null,
    });
  };

  const closeSingleRename = () => {
    if (get().pendingRenameRecord || get().singleStatus === "pending") return;
    rt.resetSingleRename();
  };

  const applySingleRename = (name: string, extension: string) => {
    const state = get();
    const { ctx, selectedFile, canSingleRename } = computeSingleRenameAvailability();
    const target = state.singleTarget;
    if (
      !target ||
      target.workspaceSession !== ctx.workspaceSession ||
      !canSingleRename ||
      selectedFile?.id !== target.file.id ||
      selectedFile.name !== target.file.name ||
      !name.trim()
    ) {
      return;
    }
    const targetName = name + (target.file.is_directory ? "" : extension);
    if (targetName === target.file.name) return;
    const { file, revision } = target;
    const record = get().startRenameRecord({
      operationId: crypto.randomUUID(),
      kind: "single",
      storageId: state.storageId,
      revision,
      location: state.location,
      items: [{ before: { id: file.id, name: file.name }, targetName }],
    });
    if (!record) return;

    const directoryKey = ["files", state.storageId, ctx.activeStorage?.revision, state.location] as const;
    set({ singleError: null, singleStatus: "pending" });
    rt.invalidateBatchPreview();

    void (async () => {
      try {
        await queryClient.cancelQueries({ queryKey: directoryKey, exact: true });
        const [item] = record.items;
        const result = await executeStorageSingleRename(record.storageId, {
          operation_id: record.operationId,
          file_id: item.before.id,
          original_name: item.before.name,
          target_name: item.targetName,
          location: record.location,
          revision: record.revision,
        });
        const outcome = result.items.find((entry) => entry.file_id === target.file.id);
        const unknown =
          !outcome || outcome.status === "unknown" || (outcome.status === "renamed" && !outcome.current_file);
        if (unknown) recordSingleUnknown(record, result.operation_id);
        get().settleRenameRecord(record, result.items);
        if (!rt.isCurrentSession(target.workspaceSession)) {
          void queryClient.invalidateQueries({ queryKey: directoryKey, exact: true, refetchType: "none" });
          if (!handles.disposed) set({ singleStatus: "idle" });
          return;
        }
        if (!outcome) {
          set({ singleStatus: "idle", singleError: { key: "files:verification.required" } });
          return;
        }
        const metadata = outcome.current_file;
        const listing = queryClient.getQueryData<DirectoryListing>(directoryKey);
        const membership = metadata ? isInDirectory(listing, metadata) : null;
        const missingFile = outcome.status === "failed" && outcome.error_code === "NOT_FOUND";
        const parentPath = metadata?.parent_path ?? target.file.parent_path;
        const current: FileItem | undefined =
          metadata && membership === true
            ? {
                ...metadata,
                parent_path: parentPath,
                path: metadata.path ?? (parentPath ? `${parentPath}/${metadata.name}` : metadata.name),
              }
            : undefined;
        if (missingFile || metadata) {
          queryClient.setQueryData<DirectoryListing>(directoryKey, (existing) =>
            existing && {
              ...existing,
              items: existing.items.flatMap((entry) => {
                if (entry.id !== target.file.id) return [entry];
                return current && !missingFile ? [current] : [];
              }),
            },
          );
          if (metadata && membership === null) {
            void queryClient.invalidateQueries({ queryKey: directoryKey, exact: true, refetchType: "none" });
          }
        }
        if (metadata || missingFile) {
          get().setSelectedIds(
            get().selectedIds.flatMap((id) => {
              if (id !== target.file.id) return [id];
              return current && !missingFile ? [current.id] : [];
            }),
          );
        }
        if (unknown) {
          set({ singleStatus: "idle", singleError: { key: "files:verification.required" } });
          return;
        }
        if (outcome.status === "renamed") {
          set(idleSingleState);
          notify(
            membership === false
              ? { key: "files:notifications.renamedElsewhere" }
              : { key: "files:notifications.completed", values: { count: 1 } },
            "success",
          );
        } else {
          const nextError =
            outcome.error_code || outcome.error
              ? {
                  message: outcome.error ?? "",
                  code: outcome.error_code,
                  details: outcome.details ?? undefined,
                  operation: "write" as const,
                }
              : { key: "files:quickRename.failed" as const };
          const nextTarget: SingleRenameTarget = current ? { ...target, file: current } : target;
          set({ singleStatus: "idle", singleError: nextError, singleTarget: nextTarget });
        }
      } catch (error) {
        const rejected =
          error instanceof ApiError &&
          (error.details.execution_started === false ||
            (error.code !== null && error.status >= 400 && error.status < 500));
        if (!rejected) recordSingleUnknown(record, record.operationId);
        get().settleRenameRecord(record, rejected ? null : []);
        if (!handles.disposed) {
          if (rt.isCurrentSession(target.workspaceSession)) {
            set({
              singleStatus: "idle",
              singleError: rejected ? (error as Error) : { key: "files:verification.required", error: error as Error },
            });
          } else {
            set({ singleStatus: "idle" });
          }
        }
      }
    })();
  };

  return {
    openSingleRename,
    closeSingleRename,
    applySingleRename,
  };
}
