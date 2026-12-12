import { finishRenameRecord, type PendingRenameRecord, type RenameSubmission } from "../../features/rename/renameRecord";
import type { SingleExecuteItem } from "../../types";
import type { TaskSlice, WorkspaceDataState } from "./types";
import type { SetDataState } from "./commands/runtime";

export function createTaskSlice(): TaskSlice {
  return {
    selectedIds: [],
    rules: [],
    unknownExecution: null,
    pendingRenameRecord: null,
    latestRenameRecord: null,
  };
}

export function createTaskActions(set: SetDataState, get: () => WorkspaceDataState) {
  function startRenameRecord(submission: RenameSubmission) {
    if (get().pendingRenameRecord || get().unknownExecution) return null;
    const record = { ...structuredClone(submission), submittedAt: Date.now() };
    set({ pendingRenameRecord: record });
    return record;
  }

  function settleRenameRecord(
    record: PendingRenameRecord,
    outcomes: readonly SingleExecuteItem[] | null,
    changes: Partial<WorkspaceDataState>,
  ) {
    if (get().pendingRenameRecord !== record) return;
    // 写入前拒绝时保留上一条记录。缺失结果按未知归档。
    set({
      ...changes,
      pendingRenameRecord: null,
      ...(outcomes === null ? {} : { latestRenameRecord: finishRenameRecord(record, outcomes) }),
    });
  }

  return { startRenameRecord, settleRenameRecord };
}
