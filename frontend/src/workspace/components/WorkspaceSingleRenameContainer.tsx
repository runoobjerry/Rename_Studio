import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useShallow } from "zustand/react/shallow";
import { SingleRenameDialog } from "../../features/rename/SingleRenameDialog";
import {
  deriveCanRename,
  deriveCanSingleRename,
  deriveSingleRenameTarget,
  formatSingleRenameError,
  selectRenamableSelectedFiles,
  useWorkspaceQueryContext,
  useWorkspaceStore,
} from "../../stores/workspace";

export function WorkspaceSingleRenameContainer() {
  const hasTarget = useWorkspaceStore((s) => s.singleTarget !== null);
  return hasTarget ? <WorkspaceSingleRenameDialog /> : null;
}

function WorkspaceSingleRenameDialog() {
  const { t } = useTranslation();
  const { ctx, files } = useWorkspaceQueryContext();

  const {
    sort,
    selectedIds,
    externalPending,
    pickingLocalRoot,
    unknownExecution,
    pendingRenameRecord,
    previewStatus,
    executionStatus,
    singleTarget,
    singleStatus,
    singleError,
    commands,
  } = useWorkspaceStore(
    useShallow((s) => ({
      sort: s.sort,
      selectedIds: s.selectedIds,
      externalPending: s.externalFlow.kind === "opening",
      pickingLocalRoot: s.pickingLocalRoot,
      unknownExecution: s.unknownExecution,
      pendingRenameRecord: s.pendingRenameRecord,
      previewStatus: s.previewStatus,
      executionStatus: s.executionStatus,
      singleTarget: s.singleTarget,
      singleStatus: s.singleStatus,
      singleError: s.singleError,
      commands: s.commands,
    })),
  );

  const selectedFile = useMemo(() => {
    if (!ctx.locationReady) return undefined;
    const matches = selectRenamableSelectedFiles(files.data?.items ?? [], sort, selectedIds);
    return matches.length === 1 ? matches[0] : undefined;
  }, [ctx.locationReady, files.data, sort, selectedIds]);

  const activeTarget = deriveSingleRenameTarget(
    { singleTarget, singleStatus, singleError },
    ctx.workspaceSession,
    selectedFile,
  );
  if (!activeTarget) return null;

  const canRename = deriveCanRename(ctx, externalPending, pickingLocalRoot);
  const canApply = deriveCanSingleRename({
    ctx,
    canRename,
    filesIsSuccess: files.isSuccess,
    filesIsFetching: files.isFetching,
    filesError: files.error,
    previewStatus,
    executionStatus,
    hasUnknownExecution: Boolean(unknownExecution),
    hasPendingRenameRecord: Boolean(pendingRenameRecord),
    selectedCount: selectedFile ? 1 : 0,
    singleStatus,
    singleError,
  });

  return (
    <SingleRenameDialog
      initialName={activeTarget.name}
      isDirectory={activeTarget.file.is_directory}
      extension={activeTarget.extension}
      isRenaming={singleStatus === "pending"}
      canApply={canApply}
      error={formatSingleRenameError(singleError, t)}
      onApply={commands.applySingleRename}
      onClose={commands.closeSingleRename}
    />
  );
}
