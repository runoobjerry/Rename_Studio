import { useShallow } from "zustand/react/shallow";
import { useWorkspaceQueryContext, useWorkspaceStore } from "../../stores/workspace";
import { StorageSidebar } from "./StorageSidebar";

interface WorkspaceSidebarContainerProps {
  view: "workspace" | "settings";
  onSelectViewWorkspace: () => void;
  onOpenSettings: () => void;
}

export function WorkspaceSidebarContainer({
  view,
  onSelectViewWorkspace,
  onOpenSettings,
}: WorkspaceSidebarContainerProps) {
  const { storages, providerDefinitions } = useWorkspaceQueryContext();
  const { storageId, isExecuting, pickingLocalRoot, commands } = useWorkspaceStore(
    useShallow((s) => ({
      storageId: s.storageId,
      isExecuting: Boolean(s.pendingRenameRecord) || s.executionStatus === "pending" || s.singleStatus === "pending",
      pickingLocalRoot: s.pickingLocalRoot,
      commands: s.commands,
    })),
  );

  const disabled = isExecuting || pickingLocalRoot;

  return (
    <StorageSidebar
      storages={storages.data ?? []}
      providerDefinitions={providerDefinitions.data ?? []}
      isLoading={storages.isPending}
      disabled={disabled}
      view={view}
      storageId={storageId}
      onSelectStorage={(nextStorageId) => {
        if (disabled) return;
        commands.selectStorage(nextStorageId);
        onSelectViewWorkspace();
      }}
      onOpenSettings={() => {
        commands.cancelExternalNavigation();
        onOpenSettings();
      }}
    />
  );
}
