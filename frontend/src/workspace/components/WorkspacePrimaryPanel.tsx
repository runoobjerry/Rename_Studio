import { useMemo } from "react";
import { Alert, Box, Button, Skeleton, Typography } from "@mui/material";
import { useTranslation } from "react-i18next";
import { useShallow } from "zustand/react/shallow";
import { errorMessage } from "../../components/NotificationProvider";
import { FileBrowser, FileBrowserHeading } from "../../features/files/FileBrowser";
import { PreviewPanel } from "../../features/rename/PreviewPanel";
import {
  deriveCanSingleRename,
  derivePreviewError,
  useWorkspaceQueryContext,
  useWorkspaceStore,
} from "../../stores/workspace";
import { useWorkspacePreviewDerivation } from "../hooks/useWorkspacePreviewDerivation";
import { useWorkspaceTableSplit } from "../hooks/useWorkspaceTableSplit";
import { StorageLocationPanel } from "./StorageLocationPanel";

interface WorkspacePrimaryPanelProps {
  compactNavigation: boolean;
  onOpenNavigation: () => void;
}

export function WorkspacePrimaryPanel({ compactNavigation, onOpenNavigation }: WorkspacePrimaryPanelProps) {
  const { t } = useTranslation();
  const tableSplit = useWorkspaceTableSplit(true);
  const { ctx, cloudStatus, files, settingsLoading } = useWorkspaceQueryContext();

  const {
    sort,
    selectedIds,
    externalPending,
    pickingLocalRoot,
    unknownExecution,
    pendingRenameRecord,
    previewEpoch,
    previewStatus,
    executionStatus,
    executionData,
    singleStatus,
    commands,
    isExecuting,
    isCurrentWorkspace,
    browserItems,
    selectedFiles,
    previewData,
    canRename,
    revalidationError,
    executeError,
  } = useWorkspacePreviewDerivation();

  const { pickLocalRootError, retainedUnknownOutcome, previewErrorState, singleError } = useWorkspaceStore(
    useShallow((s) => ({
      pickLocalRootError: s.pickLocalRootError,
      retainedUnknownOutcome: s.retainedUnknownOutcome,
      previewErrorState: s.previewError,
      singleError: s.singleError,
    })),
  );

  const previewError = useMemo(
    () => derivePreviewError({ previewError: previewErrorState, previewEpoch }, t),
    [previewErrorState, previewEpoch, t],
  );

  const canSingleRename = deriveCanSingleRename({
    ctx,
    canRename,
    filesIsSuccess: files.isSuccess,
    filesIsFetching: files.isFetching,
    filesError: files.error,
    previewStatus,
    executionStatus,
    hasUnknownExecution: Boolean(unknownExecution),
    hasPendingRenameRecord: Boolean(pendingRenameRecord),
    selectedCount: selectedFiles.length,
    singleStatus,
    singleError,
  });

  return (
    <div className="workspace-primary" ref={tableSplit.columnRef}>
      <StorageLocationPanel
        compactNavigation={compactNavigation}
        listing={ctx.locationReady ? files.data : undefined}
        rootLabel={ctx.storageName}
        requiresAuth={ctx.metadataReady && ctx.requiresAuth}
        supportsLocalPicker={ctx.supportsLocalPicker}
        navigationDisabled={
          externalPending ||
          files.isFetching ||
          !ctx.locationReady ||
          !ctx.activeStorage ||
          isExecuting ||
          pickingLocalRoot ||
          ctx.activeStorage.busy
        }
        defaultPathDisabled={
          !ctx.cloudAccountId ||
          !ctx.cloudReady ||
          !files.isSuccess ||
          files.isFetching ||
          Boolean(files.error) ||
          cloudStatus.isError
        }
        browseDisabled={!ctx.activeStorage || pickingLocalRoot || isExecuting || ctx.activeStorage.busy}
        isPickingFolder={pickingLocalRoot}
        pickerError={pickLocalRootError}
        onOpenNavigation={onOpenNavigation}
        onNavigate={commands.navigateLocation}
        onSetDefaultPath={commands.setDefaultCloudPath}
        onBrowse={() => void commands.pickLocalRoot()}
      />
      {files.data && ctx.locationReady ? (
        <FileBrowser
          onNavigateLocation={commands.navigateLocation}
          listing={files.data}
          items={browserItems}
          onRename={commands.openSingleRename}
          renameDisabled={!canSingleRename}
          sort={sort}
          onSortChange={(next) => {
            commands.cancelExternalNavigation();
            commands.changeSort(next);
          }}
          storageName={ctx.storageName}
          selectedIds={selectedIds}
          disabled={externalPending || isExecuting || files.isFetching || Boolean(ctx.activeStorage?.busy)}
          isRefreshing={files.isFetching}
          refreshError={files.error ? errorMessage(files.error, t, "directory") : undefined}
          onNavigate={commands.navigatePath}
          onRefresh={commands.refreshFiles}
          onToggle={commands.toggleFile}
          onSelectAll={commands.selectAllFiles}
          onClearSelection={commands.clearFiles}
          onInvertSelection={commands.invertFiles}
        />
      ) : (
        <section className="browser" aria-labelledby="files-title">
          <FileBrowserHeading loading={!files.error && (settingsLoading || files.isFetching)} />
          <div className="panel file-table-wrap">
            {files.error ? (
              <Alert
                severity="error"
                sx={{ m: 2 }}
                action={
                  <Button color="inherit" size="small" disabled={files.isFetching} onClick={commands.refreshFiles}>
                    {t("common:retry")}
                  </Button>
                }
              >
                {t("files:workspace.directoryFailed", { message: errorMessage(files.error, t, "directory") })}
              </Alert>
            ) : settingsLoading || files.isFetching ? (
              <Box sx={{ p: 2 }} aria-busy="true">
                <Typography role="status" variant="body2" sx={{ mb: 1 }}>
                  {settingsLoading ? t("files:workspace.loadingStorages") : t("files:workspace.loadingDirectory")}
                </Typography>
                {[0, 1, 2, 3].map((row) => (
                  <Skeleton key={row} height="var(--app-table-row-height)" />
                ))}
              </Box>
            ) : (
              <p className="empty-state">
                {ctx.metadataReady && ctx.requiresAuth && cloudStatus.isSuccess && !cloudStatus.data.connected
                  ? t("files:workspace.authorizeToBrowse", {
                      service: t(`providers:${ctx.providerType}.name`, { defaultValue: ctx.providerType }),
                    })
                  : t("files:workspace.unavailable")}
              </p>
            )}
          </div>
        </section>
      )}
      <div className="file-table-resize" aria-hidden="true" {...tableSplit.handleProps} />
      <PreviewPanel
        preview={previewData}
        execution={isCurrentWorkspace ? executionData : undefined}
        unknownExecution={unknownExecution ?? (isCurrentWorkspace ? retainedUnknownOutcome : null)}
        verificationPending={Boolean(unknownExecution)}
        storageName={ctx.storageName}
        error={previewError}
        executeError={revalidationError ? undefined : executeError}
      />
    </div>
  );
}
