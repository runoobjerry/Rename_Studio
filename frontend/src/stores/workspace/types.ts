import type { QueryClient } from "@tanstack/react-query";
import type { StoreApi } from "zustand/vanilla";
import type { TFunction } from "i18next";
import type { NotificationMessage } from "../../i18n/messages";
import type { FileSort } from "../../features/files/fileSort";
import type { PendingRenameRecord, RenameRecord, RenameSubmission } from "../../features/rename/renameRecord";
import type { ExternalNavigationTarget } from "../../integrations/browser/navigation";
import type {
  AppSettings,
  ExecuteResponse,
  FileItem,
  PreviewItem,
  PreviewResponse,
  RuleSpec,
  StorageLocation,
} from "../../types";
import type { WorkspaceCommands } from "./createWorkspaceStore";

export type { WorkspaceCommands };

export type NotifySeverity = "success" | "info" | "warning" | "error";
export type NotifyFn = (message: NotificationMessage, severity?: NotifySeverity) => void;

export interface WorkspaceStoreDeps {
  queryClient: QueryClient;
  notify: NotifyFn;
  getTranslate: () => TFunction;
  factoryResetSettings: () => Promise<AppSettings>;
  saveAppSettings: (changes: {
    cloud_default_locations?: Record<string, { account_id: string; location: StorageLocation } | null>;
  }) => Promise<AppSettings>;
}

export interface UnknownExecution extends Pick<RenameSubmission, "storageId" | "revision" | "location"> {
  previewId: string;
  items: PreviewItem[];
}

export type ExternalFlow =
  | { kind: "idle" }
  | { kind: "opening"; target: ExternalNavigationTarget; filesKey: string }
  | { kind: "failed"; target: ExternalNavigationTarget; filesKey: string };

export interface AcceptedPreview {
  session: string;
  contextKey: string;
  epoch: number;
  response: PreviewResponse;
}

export interface PreviewErrorState {
  epoch: number;
  error: Error;
  fileNames: Map<string, string>;
}

export interface SingleRenameTarget {
  file: FileItem;
  name: string;
  extension: string;
  workspaceSession: string;
  revision: number;
}

export type SingleRenameError =
  | NotificationMessage
  | { message: string; code?: string | null; details?: Record<string, unknown>; operation?: "read" | "write" };

export interface TaskSlice {
  selectedIds: string[];
  rules: RuleSpec[];
  unknownExecution: UnknownExecution | null;
  pendingRenameRecord: PendingRenameRecord | null;
  latestRenameRecord: RenameRecord | null;
}

export interface PreviewSlice {
  previewEpoch: number;
  previewSyncedSession: string | null;
  pendingPreview: { epoch: number; contextKey: string } | null;
  acceptedPreview: AcceptedPreview | null;
  previewError: PreviewErrorState | null;
  retainedUnknownOutcome: UnknownExecution | null;
  executionData: ExecuteResponse | undefined;
  executionError: Error | null;
  executionPreviewId: string | undefined;
}

export interface SingleRenameSlice {
  singleTarget: SingleRenameTarget | null;
  singleError: SingleRenameError | null;
}

export interface NavigationSlice {
  storageId: string;
  location: StorageLocation;
  parentLocation: StorageLocation | undefined;
  restoredDirectSession: string | null;
  restoredCloudSession: string | null;
  sort: FileSort;
  resetEpoch: number;
  resetPending: boolean;
  pickingLocalRoot: boolean;
  pickLocalRootError: Error | null;
  externalFlow: ExternalFlow;
}

export type WorkspaceDataState = TaskSlice & PreviewSlice & SingleRenameSlice & NavigationSlice;

export type WorkspaceStoreState = WorkspaceDataState & {
  commands: WorkspaceCommands;
};

export type WorkspaceStoreApi = StoreApi<WorkspaceStoreState> & {
  subscribe: {
    (listener: (selectedState: WorkspaceStoreState, prevSelectedState: WorkspaceStoreState) => void): () => void;
    <U>(
      selector: (state: WorkspaceStoreState) => U,
      listener: (selectedState: U, prevSelectedState: U) => void,
      options?: { equalityFn?: (a: U, b: U) => boolean; fireImmediately?: boolean },
    ): () => void;
  };
};
