import { createStore } from "zustand/vanilla";
import { subscribeWithSelector } from "zustand/middleware";
import { clearSavedRuleDefaults } from "../../features/rules/ruleDefaults";
import { clearRuleEditorPreferences } from "../../features/rules/ruleEditorPreferences";
import { clearMotionPreferences } from "../../features/settings/motionPreferences";
import { settingsFailureMessage } from "../../features/settings/settingsMessages";
import { NavigationError } from "../../integrations/browser/navigation";
import { readWorkspaceSession } from "../../workspace/workspaceSession";
import { createNavigationCommands } from "./commands/navigationCommands";
import { createPreviewBatchCommands } from "./commands/previewBatchCommands";
import { createQuerySyncCommands } from "./commands/querySyncCommands";
import {
  createInitialNavigationState,
  createWorkspaceRuntime,
  idleSingleState,
  initialPreviewState,
  type SetDataState,
} from "./commands/runtime";
import { createSingleRenameCommands } from "./commands/singleRenameCommands";
import { createTaskSlice } from "./taskSlice";
import type { WorkspaceDataState, WorkspaceStoreApi, WorkspaceStoreDeps, WorkspaceStoreState } from "./types";

function createWorkspaceCommands(
  deps: WorkspaceStoreDeps,
  initialSessionRead: ReturnType<typeof readWorkspaceSession>,
  set: SetDataState,
  get: () => WorkspaceDataState,
) {
  const rt = createWorkspaceRuntime(deps, initialSessionRead, set, get);
  const { queryClient, notify, factoryResetSettings } = deps;
  const { restoreDefaultCloudPath, resetWorkspaceSession, ...navigation } = createNavigationCommands(rt);
  const previewBatch = createPreviewBatchCommands(rt);
  const singleRename = createSingleRenameCommands(rt);
  const querySync = createQuerySyncCommands(rt, { restoreDefaultCloudPath });

  const factoryReset = async (activeMutations: number, storageBusy: boolean): Promise<boolean> => {
    const state = get();
    if (
      state.resetPending ||
      state.unknownExecution ||
      rt.isExecutingNow() ||
      Boolean(state.pendingPreview) ||
      state.pickingLocalRoot ||
      storageBusy ||
      activeMutations > 0
    ) {
      return false;
    }
    set({ resetPending: true });
    try {
      try {
        await factoryResetSettings();
      } catch (error) {
        notify(settingsFailureMessage(error as Error, "reset"), "error");
        return false;
      }
      await queryClient.cancelQueries({ predicate: (query) => query.queryKey[0] !== "app-settings" });
      rt.resetForStorageChange();
      set({ rules: [] });
      clearSavedRuleDefaults();
      clearRuleEditorPreferences();
      clearMotionPreferences();
      resetWorkspaceSession();
      set((s) => ({ resetEpoch: s.resetEpoch + 1 }));
      queryClient.removeQueries({
        predicate: (query) => query.queryKey[0] !== "app-settings" && query.queryKey[0] !== "rules",
      });
      void queryClient.invalidateQueries({ queryKey: ["storages"] });
      notify({ key: "settings:resetDone" }, "success");
      return true;
    } finally {
      set({ resetPending: false });
    }
  };

  const activate = () => {
    rt.handles.disposed = false;
  };

  const dispose = () => {
    rt.handles.disposed = true;
    rt.releaseRetainedSnapshot();
    const op = rt.handles.pendingExternalOp;
    rt.handles.pendingExternalOp = null;
    if (op) op.reject(new NavigationError("cancelled"));
  };

  return {
    ...navigation,
    ...previewBatch,
    ...singleRename,
    ...querySync,
    factoryReset,
    activate,
    dispose,
  };
}

export type WorkspaceCommands = ReturnType<typeof createWorkspaceCommands>;

export function createWorkspaceStore(deps: WorkspaceStoreDeps): WorkspaceStoreApi {
  const initialSessionRead = readWorkspaceSession();
  return createStore<WorkspaceStoreState>()(
    subscribeWithSelector((set, get) => ({
      ...createTaskSlice(),
      ...initialPreviewState,
      ...idleSingleState,
      ...createInitialNavigationState(initialSessionRead.session.activeStorageId),
      commands: createWorkspaceCommands(deps, initialSessionRead, set, get),
    })),
  );
}
