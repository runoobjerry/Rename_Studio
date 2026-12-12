import { RenameActionsWithProgress } from "../../features/rename/RenameActionsWithProgress";
import { RuleEditor } from "../../features/rules/RuleEditor";
import { deriveReadyStorage, useWorkspaceQueryContext } from "../../stores/workspace";
import { useWorkspacePreviewDerivation } from "../hooks/useWorkspacePreviewDerivation";

export function WorkspaceRulesPanel() {
  const { ctx, files, definitions, appSettings } = useWorkspaceQueryContext();
  const compactRuleEditor = appSettings.data?.preferences.compact_rule_editor ?? false;

  const {
    rules,
    unknownExecution,
    previewStatus,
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
  } = useWorkspacePreviewDerivation();

  const isPreviewing = previewStatus === "pending";
  const readyStorage = deriveReadyStorage(ctx, canRename, files.isFetching, files.error);
  const previewListing = readyStorage && isCurrentWorkspace && !isExecuting && !isPreviewing ? files.data : undefined;

  return (
    <div className="workspace-rules">
      <RuleEditor
        key={compactRuleEditor ? "compact" : "inline"}
        definitions={definitions.data ?? []}
        isLoading={definitions.isPending}
        rules={rules}
        onChange={(next) => {
          commands.cancelExternalNavigation();
          commands.onRulesChange(next);
        }}
        compact={
          compactRuleEditor
            ? {
                confirmDisabled: isExecuting || isPreviewing,
                onConfirm: (next) => {
                  if (next !== rules) commands.cancelExternalNavigation();
                  commands.onRulesChange(next, true);
                },
              }
            : undefined
        }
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
