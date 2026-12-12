import { lazy, Suspense } from "react";
import { Box, CircularProgress } from "@mui/material";
import { useTranslation } from "react-i18next";
import { useShallow } from "zustand/react/shallow";
import type { ThemePreference } from "../../features/settings/useThemePreference";
import { useWorkspaceQueryContext, useWorkspaceStore } from "../../stores/workspace";

const SettingsPage = lazy(() =>
  import("../../features/settings/SettingsPage").then((module) => ({ default: module.SettingsPage })),
);

function SecondaryPageFallback() {
  const { t } = useTranslation();
  return (
    <Box sx={{ display: "grid", minHeight: 240, placeItems: "center" }}>
      <CircularProgress size={28} aria-label={t("loadingPage")} />
    </Box>
  );
}

interface WorkspaceSettingsContainerProps {
  preference: ThemePreference;
  onPreferenceChange: (preference: ThemePreference) => void;
  onBack: () => void;
}

export function WorkspaceSettingsContainer({
  preference,
  onPreferenceChange,
  onBack,
}: WorkspaceSettingsContainerProps) {
  const { t } = useTranslation("settings");
  const { storages, activeMutations } = useWorkspaceQueryContext();

  const { storageId, unknownExecution, isExecuting, isPreviewing, pickingLocalRoot, resetPending, resetEpoch, commands } =
    useWorkspaceStore(
      useShallow((s) => ({
        storageId: s.storageId,
        unknownExecution: s.unknownExecution,
        isExecuting: Boolean(s.pendingRenameRecord) || s.executionStatus === "pending" || s.singleStatus === "pending",
        isPreviewing: s.previewStatus === "pending",
        pickingLocalRoot: s.pickingLocalRoot,
        resetPending: s.resetPending,
        resetEpoch: s.resetEpoch,
        commands: s.commands,
      })),
    );

  const storageBusy = storages.data?.some((storage) => storage.busy) ?? false;
  let resetDisabledReason: string | undefined;
  if (unknownExecution) {
    resetDisabledReason = t("files:verification.required");
  } else if (isExecuting || isPreviewing || pickingLocalRoot || storageBusy) {
    resetDisabledReason = t("resetBusy");
  } else if (activeMutations > 0) {
    resetDisabledReason = t("resetSaving");
  }

  return (
    <Suspense fallback={<SecondaryPageFallback />}>
      <SettingsPage
        executingStorageId={isExecuting ? storageId : undefined}
        preference={preference}
        onPreferenceChange={onPreferenceChange}
        onBack={() => {
          commands.cancelExternalNavigation();
          onBack();
        }}
        onFactoryReset={() => commands.factoryReset(activeMutations, storageBusy)}
        resetDisabledReason={resetDisabledReason}
        resetPending={resetPending}
        resetEpoch={resetEpoch}
      />
    </Suspense>
  );
}
