import { useTranslation } from "react-i18next";
import { SingleRenameDialog } from "../../features/rename/SingleRenameDialog";
import {
  deriveSingleRenameTarget,
  formatSingleRenameError,
  useWorkspaceQueryContext,
  useWorkspaceStore,
} from "../../stores/workspace";
import type { WorkspaceModel } from "../hooks/useWorkspacePreviewDerivation";

export function WorkspaceSingleRenameContainer({ model }: { model: WorkspaceModel }) {
  const { t } = useTranslation();
  const { ctx } = useWorkspaceQueryContext();
  const singleTarget = useWorkspaceStore((s) => s.singleTarget);
  const { selectedFiles, singleError, pendingRenameRecord, commands, canSingleRename } = model;
  const activeTarget = deriveSingleRenameTarget(
    { singleTarget, pendingRenameRecord, singleError },
    ctx.workspaceSession,
    ctx.locationReady && selectedFiles.length === 1 ? selectedFiles[0] : undefined,
  );
  if (!activeTarget) return null;

  return (
    <SingleRenameDialog
      initialName={activeTarget.name}
      isDirectory={activeTarget.file.is_directory}
      extension={activeTarget.extension}
      isRenaming={pendingRenameRecord?.kind === "single"}
      canApply={canSingleRename}
      error={formatSingleRenameError(singleError, t)}
      onApply={commands.applySingleRename}
      onClose={commands.closeSingleRename}
    />
  );
}
