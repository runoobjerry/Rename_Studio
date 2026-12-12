import { ApiError, createStoragePreview, executePreview } from "../../../api/client";
import { isRenameNotAttempted } from "../../../features/rename/renameRecord";
import type { DirectoryListing, RuleSpec } from "../../../types";
import {
  buildPreviewContextKey,
  deriveCanRename,
  derivePreviewData,
  deriveReadyStorage,
  selectRenamableSelectedFiles,
} from "../selectors";
import type { UnknownExecution } from "../types";
import { clearedSingleTarget, idleExecutionState, releasePreviewSilently, type WorkspaceRuntime } from "./runtime";

export function createPreviewBatchCommands(rt: WorkspaceRuntime) {
  const { deps, set, get, handles } = rt;
  const { queryClient, notify, getTranslate } = deps;

  const startPreview = (reportUnknown = true) => {
    const state = get();
    const { ctx, filesState } = rt.readServerContext();
    const canRename = deriveCanRename(ctx, state.externalFlow.kind === "opening", state.pickingLocalRoot);
    const readyStorage = deriveReadyStorage(
      ctx,
      canRename,
      filesState?.fetchStatus === "fetching",
      filesState?.error ?? null,
    );
    const isCurrentWorkspace = state.previewSyncedSession === ctx.workspaceSession;
    const previewListing =
      readyStorage && isCurrentWorkspace && !rt.isExecutingNow() && state.previewStatus !== "pending"
        ? filesState?.data
        : undefined;
    if (!previewListing) return;
    if (state.unknownExecution) {
      if (reportUnknown) notify({ key: "files:verification.required" }, "warning");
      return;
    }
    const targets = selectRenamableSelectedFiles(previewListing.items, state.sort, state.selectedIds);
    if (!targets.length) return;

    rt.resetSingleRename();
    const { storageId, rules, sort } = state;
    const { workspaceSession } = ctx;
    const requestEpoch = state.previewEpoch + 1;
    const requestSeq = ++handles.previewRequestSeq;
    const contextKey = buildPreviewContextKey(workspaceSession, targets, rules, sort);
    const fileIds = targets.map((item) => item.id);
    const fileNames = new Map(targets.map((item) => [item.id, item.name]));
    const previousId = handles.retainedSnapshot?.storageId === storageId ? handles.retainedSnapshot.previewId : undefined;
    const targetLocation = previewListing.location ?? state.location;
    handles.pendingPreviewContextKey = contextKey;

    set({ previewEpoch: requestEpoch, previewStatus: "pending", previewError: null, ...idleExecutionState });

    void (previousId
      ? createStoragePreview(storageId, targetLocation, fileIds, rules, previousId)
      : createStoragePreview(storageId, targetLocation, fileIds, rules)
    ).then(
      (result) => {
        fileNames.clear();
        if (handles.disposed || get().previewEpoch !== requestEpoch || requestSeq !== handles.previewRequestSeq) {
          if (handles.retainedSnapshot?.previewId === previousId) handles.retainedSnapshot = null;
          releasePreviewSilently(storageId, result.preview_id);
          if (!handles.disposed && requestSeq === handles.previewRequestSeq && get().previewStatus === "pending") {
            set({ previewStatus: "idle" });
          }
          return;
        }
        handles.pendingPreviewContextKey = null;
        handles.retainedSnapshot = { storageId, previewId: result.preview_id };
        set({
          previewStatus: "ready",
          acceptedPreview: { session: workspaceSession, contextKey, epoch: requestEpoch, response: result },
          previewError: null,
        });
      },
      (error: Error) => {
        if (handles.disposed || get().previewEpoch !== requestEpoch || requestSeq !== handles.previewRequestSeq) {
          if (!handles.disposed && requestSeq === handles.previewRequestSeq && get().previewStatus === "pending") {
            set({ previewStatus: "idle" });
          }
          return;
        }
        handles.pendingPreviewContextKey = null;
        set({ previewStatus: "error", previewError: { epoch: requestEpoch, error, fileNames } });
      },
    );
  };

  const executeBatchRename = (previewId: string) => {
    const state = get();
    const { ctx, filesState } = rt.readServerContext();
    const canRename = deriveCanRename(ctx, state.externalFlow.kind === "opening", state.pickingLocalRoot);
    const readyStorage = deriveReadyStorage(
      ctx,
      canRename,
      filesState?.fetchStatus === "fetching",
      filesState?.error ?? null,
    );
    if (
      !readyStorage ||
      state.previewStatus === "pending" ||
      rt.isExecutingNow() ||
      state.executionPreviewId === previewId
    ) {
      return;
    }
    const selectedFiles = selectRenamableSelectedFiles(filesState?.data?.items ?? [], state.sort, state.selectedIds);
    const previewContextKey = buildPreviewContextKey(ctx.workspaceSession, selectedFiles, state.rules, state.sort);
    const previewData = derivePreviewData(state, ctx.workspaceSession, previewContextKey);
    if (!previewData || previewData.preview_id !== previewId || !previewData.valid) return;

    const record = get().startRenameRecord({
      operationId: previewId,
      kind: "batch",
      storageId: state.storageId,
      revision: readyStorage.revision,
      location: state.location,
      items: previewData.items.map((item) => ({
        before: { id: item.file_id, name: item.original_name },
        targetName: item.new_name,
      })),
    });
    if (!record) return;

    const previewItems = previewData.items;
    const { workspaceSession } = ctx;
    const directoryKey = ["files", state.storageId, readyStorage.revision, state.location] as const;

    set({
      executionStatus: "pending",
      executionData: undefined,
      executionError: null,
      executionPreviewId: previewId,
    });

    void (async () => {
      try {
        await queryClient.cancelQueries({ queryKey: directoryKey, exact: true });
        const result = await executePreview(record.operationId);
        const outcomes = new Map(result.items.map((item) => [item.file_id, item]));
        const unknown = previewItems.filter((item) => {
          const outcome = outcomes.get(item.file_id);
          return !outcome || outcome.status === "unknown";
        });
        if (unknown.length) {
          get().setUnknownExecution({
            storageId: record.storageId,
            location: record.location,
            previewId: result.preview_id,
            items: unknown,
          });
        }
        get().settleRenameRecord(record, result.items);
        if (!rt.isCurrentSession(workspaceSession)) {
          void queryClient.invalidateQueries({ queryKey: directoryKey, exact: true, refetchType: "none" });
          if (!handles.disposed) set({ executionStatus: "success", executionData: result });
          return;
        }
        const confirmed = new Map(
          result.items.filter((item) => item.current_file).map((item) => [item.file_id, item.current_file!]),
        );
        queryClient.setQueryData<DirectoryListing>(directoryKey, (listing) =>
          listing && { ...listing, items: listing.items.map((item) => confirmed.get(item.id) ?? item) },
        );
        const t = getTranslate();
        const { renamed, skipped, failed: failedCount } = result.counts;
        if (result.status === "completed" && unknown.length === 0) {
          notify({ key: "files:notifications.completed", values: { count: renamed } }, "success");
        } else {
          const counts = [
            ["renamed", renamed],
            ["skipped", skipped],
            ["failed", failedCount],
            ["unknown", unknown.length],
          ] as const;
          const results = counts
            .filter(([, count]) => count > 0)
            .map(([key, count]) => t(`files:notifications.${key}Count`, { count }))
            .join(t("files:notifications.resultSeparator"));
          notify({ key: "files:notifications.ended", values: { results } }, "warning");
        }
        const retainedIds = new Set(
          result.items
            .filter((item) => item.status === "failed" || isRenameNotAttempted(item))
            .map((item) => item.file_id),
        );
        get().setSelectedIds(
          get()
            .selectedIds.filter((id) => retainedIds.has(id))
            .map((id) => confirmed.get(id)?.id ?? id),
        );
        set({ executionStatus: "success", executionData: result, executionError: null });
      } catch (error) {
        const rejected =
          error instanceof ApiError &&
          (error.details.execution_started === false ||
            ["PREVIEW_EXPIRED", "PREVIEW_NOT_FOUND", "STORAGE_CONNECTION_CHANGED", "STORAGE_BUSY"].includes(
              error.code ?? "",
            ));
        if (rejected) {
          get().settleRenameRecord(record, null);
        } else {
          get().setUnknownExecution({
            storageId: record.storageId,
            location: record.location,
            previewId: record.operationId,
            items: previewItems,
          });
          get().settleRenameRecord(record, []);
          if (rt.isCurrentSession(workspaceSession)) {
            const t = getTranslate();
            notify(
              {
                key: "files:notifications.ended",
                values: { results: t("files:notifications.unknownCount", { count: previewItems.length }) },
              },
              "warning",
            );
          }
        }
        if (!handles.disposed) set({ executionStatus: "error", executionError: error as Error });
      } finally {
        void queryClient.invalidateQueries({ queryKey: ["storages"], exact: true });
      }
    })();
  };

  const changeSelection = (update: () => void) => {
    if (rt.isExecutingNow()) return;
    update();
    rt.invalidatePreviewForChanges();
  };

  const toggleFile = (fileId: string) => changeSelection(() => get().toggleSelected(fileId));
  const selectAllFiles = (ids: string[]) => changeSelection(() => get().setSelectedIds(ids));
  const clearFiles = () => changeSelection(() => get().clearSelection());
  const invertFiles = (ids: string[]) =>
    changeSelection(() => {
      const selected = new Set(get().selectedIds);
      get().setSelectedIds(ids.filter((id) => !selected.has(id)));
    });

  const onRulesChange = (nextRules: RuleSpec[], refreshPreview = false) => {
    if (rt.isExecutingNow()) return;
    if (nextRules !== get().rules) {
      get().setRules(nextRules);
      rt.invalidatePreviewForChanges();
    }
    if (refreshPreview) startPreview(false);
  };

  const confirmDirectoryVerified = (unknown: UnknownExecution) => {
    const state = get();
    if (
      handles.disposed ||
      state.pendingRenameRecord ||
      state.unknownExecution !== unknown ||
      unknown.storageId !== state.storageId ||
      JSON.stringify(unknown.location) !== JSON.stringify(state.location)
    ) {
      return;
    }
    set((s) => ({
      previewEpoch: s.previewEpoch + 1,
      retainedUnknownOutcome: unknown,
      ...clearedSingleTarget,
      unknownExecution: null,
    }));
  };

  return {
    toggleFile,
    selectAllFiles,
    clearFiles,
    invertFiles,
    onRulesChange,
    requestPreview: startPreview,
    executeBatchRename,
    resetForStorageChange: rt.resetForStorageChange,
    confirmDirectoryVerified,
  };
}
