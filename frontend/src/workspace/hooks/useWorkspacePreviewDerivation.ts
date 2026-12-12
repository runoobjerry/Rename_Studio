import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useShallow } from "zustand/react/shallow";
import { sortFileItems } from "../../features/files/fileSort";
import {
  buildPreviewContextKey,
  deriveBatchExecutionErrors,
  deriveCanRename,
  deriveCanSingleRename,
  derivePreviewData,
  filterRenamableSelectedFiles,
  useWorkspaceQueryContext,
  useWorkspaceStore,
} from "../../stores/workspace";

export function useWorkspacePreviewDerivation() {
  const { t } = useTranslation();
  const { ctx, files } = useWorkspaceQueryContext();

  const state = useWorkspaceStore(
    useShallow((s) => ({
      sort: s.sort,
      selectedIds: s.selectedIds,
      rules: s.rules,
      externalPending: s.externalFlow.kind === "opening",
      pickingLocalRoot: s.pickingLocalRoot,
      unknownExecution: s.unknownExecution,
      pendingRenameRecord: s.pendingRenameRecord,
      previewEpoch: s.previewEpoch,
      previewSyncedSession: s.previewSyncedSession,
      acceptedPreview: s.acceptedPreview,
      pendingPreview: s.pendingPreview,
      executionData: s.executionData,
      executionError: s.executionError,
      executionPreviewId: s.executionPreviewId,
      singleError: s.singleError,
      commands: s.commands,
    })),
  );

  const isExecuting = Boolean(state.pendingRenameRecord);
  const isCurrentWorkspace = state.previewSyncedSession === ctx.workspaceSession;

  const browserItems = useMemo(() => sortFileItems(files.data?.items ?? [], state.sort), [files.data, state.sort]);
  const selectedFiles = useMemo(
    () => filterRenamableSelectedFiles(browserItems, state.selectedIds),
    [browserItems, state.selectedIds],
  );
  const previewContextKey = useMemo(
    () => buildPreviewContextKey(ctx.workspaceSession, selectedFiles, state.rules, state.sort),
    [ctx.workspaceSession, selectedFiles, state.rules, state.sort],
  );
  const previewData = useMemo(
    () =>
      derivePreviewData(
        {
          previewSyncedSession: state.previewSyncedSession,
          acceptedPreview: state.acceptedPreview,
          previewEpoch: state.previewEpoch,
        },
        ctx.workspaceSession,
        previewContextKey,
      ),
    [state.previewSyncedSession, state.acceptedPreview, state.previewEpoch, ctx.workspaceSession, previewContextKey],
  );

  const canRename = deriveCanRename(ctx, state.externalPending, state.pickingLocalRoot);
  const batchError = isCurrentWorkspace ? state.executionError : null;
  const { revalidationError, executeError } = deriveBatchExecutionErrors(
    batchError,
    state.unknownExecution?.previewId,
    state.executionPreviewId,
    t,
  );

  return {
    ...state,
    canSingleRename: deriveCanSingleRename(state, ctx, canRename, files, selectedFiles.length),
    isExecuting,
    isCurrentWorkspace,
    browserItems,
    selectedFiles,
    previewData,
    canRename,
    revalidationError,
    executeError,
  };
}

export type WorkspaceModel = ReturnType<typeof useWorkspacePreviewDerivation>;
