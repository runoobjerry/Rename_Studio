import type { StateCreator } from "zustand/vanilla";
import { finishRenameRecord } from "../../features/rename/renameRecord";
import type { TaskSlice, WorkspaceStoreState } from "./types";

export const createTaskSlice: StateCreator<WorkspaceStoreState, [], [], TaskSlice> = (set, get) => ({
  selectedIds: [],
  rules: [],
  unknownExecution: null,
  pendingRenameRecord: null,
  latestRenameRecord: null,

  toggleSelected: (fileId) => {
    const state = get();
    state.setSelectedIds(
      state.selectedIds.includes(fileId)
        ? state.selectedIds.filter((id) => id !== fileId)
        : [...state.selectedIds, fileId],
    );
  },

  setSelectedIds: (selectedIds) => set({ selectedIds }),

  clearSelection: () => set({ selectedIds: [] }),

  reconcileSelection: (renamableIds) => {
    const { selectedIds, pendingRenameRecord, singleStatus } = get();
    if (singleStatus === "pending" || pendingRenameRecord?.kind === "single") return;
    const next = selectedIds.filter((id) => renamableIds.has(id));
    if (next.length !== selectedIds.length) {
      set({ selectedIds: next });
    }
  },

  setRules: (rules) => set({ rules }),

  setUnknownExecution: (unknownExecution) => set({ unknownExecution }),

  startRenameRecord: (submission) => {
    if (get().pendingRenameRecord || get().unknownExecution) return null;
    const record = { ...structuredClone(submission), submittedAt: Date.now() };
    set({ pendingRenameRecord: record });
    return record;
  },

  settleRenameRecord: (record, outcomes) =>
    set((state) => {
      if (state.pendingRenameRecord !== record) return {};
      // null 表示请求在写入前被拒绝；空结果仍可能已写入，按未知保存。
      return outcomes === null
        ? { pendingRenameRecord: null }
        : { pendingRenameRecord: null, latestRenameRecord: finishRenameRecord(record, outcomes) };
    }),
});
