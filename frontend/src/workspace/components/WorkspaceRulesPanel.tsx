import { RenameActionsWithProgress } from "../../features/rename/RenameActionsWithProgress";
import { RuleEditor } from "../../features/rules/RuleEditor";
import { useAutoExpandOnAdd } from "../../features/rules/ruleEditorPreferences";
import { useReducedMotionPreference } from "../../features/settings/motionPreferences";
import { deriveReadyStorage, useWorkspaceQueryContext } from "../../stores/workspace";
import type { WorkspaceModel } from "../hooks/useWorkspacePreviewDerivation";

export function WorkspaceRulesPanel({ model }: { model: WorkspaceModel }) {
  const { ctx, files, definitions } = useWorkspaceQueryContext();
  const [autoExpandOnAdd] = useAutoExpandOnAdd();
  const [reducedMotion] = useReducedMotionPreference();

  const {
    rules,
    unknownExecution,
    pendingPreview,
    executionData,
    executionPreviewId,
    commands,
    isExecuting,
    isCurrentWorkspace,
    selectedFiles,
    previewData,
    canRename,
    revalidationError,
    executeError,
  } = model;

  const isPreviewing = Boolean(pendingPreview);
  const readyStorage = deriveReadyStorage(ctx, canRename, files.isFetching, files.error);
  const previewListing = readyStorage && isCurrentWorkspace && !isExecuting && !isPreviewing ? files.data : undefined;

  return (
    <div className="workspace-rules">
      <RuleEditor
        definitions={definitions.data ?? []}
        isLoading={definitions.isPending}
        rules={rules}
        autoExpandOnAdd={autoExpandOnAdd}
        reducedMotion={reducedMotion}
        confirmDisabled={isExecuting || isPreviewing}
        onChange={(next) => {
          commands.cancelExternalNavigation();
          commands.onRulesChange(next);
        }}
        onConfirm={(next) => {
          if (next !== rules) commands.cancelExternalNavigation();
          commands.onRulesChange(next, true);
        }}
      />
      <RenameActionsWithProgress
        preview={previewData}
        storageName={ctx.activeStorage?.name ?? ""}
        canPreview={Boolean(previewListing && !unknownExecution && selectedFiles.length > 0)}
        isPreviewing={isPreviewing}
        isExecuting={isExecuting}
        isBlocked={!readyStorage || Boolean(unknownExecution)}
        hasExecuted={Boolean(isCurrentWorkspace && executionData)}
        executionPreviewId={isCurrentWorkspace ? executionPreviewId : undefined}
        executeError={executeError}
        revalidationError={revalidationError}
        onPreview={() => commands.requestPreview(true)}
        onExecute={commands.executeBatchRename}
      />
    </div>
  );
}
