import type { QueryClient, QueryFunctionContext } from "@tanstack/react-query";
import { fetchStorageFiles } from "../../api/client";
import { NavigationError } from "../../integrations/browser/navigation";
import type { DirectoryListing, StorageLocation } from "../../types";
import { hasDirectoryStructureChanged } from "./directoryStructure";
import { matchesVerification } from "./selectors";
import type { WorkspaceStoreApi } from "./types";

export interface FetchWorkspaceDirectoryParams {
  store: WorkspaceStoreApi;
  queryClient: QueryClient;
  storageId: string;
  revision: number | undefined;
  location: StorageLocation;
  parentLocation: StorageLocation | undefined;
  context: Pick<QueryFunctionContext, "queryKey" | "signal">;
}

export async function fetchWorkspaceDirectory({
  store,
  queryClient,
  storageId,
  revision,
  location,
  parentLocation,
  context,
}: FetchWorkspaceDirectoryParams): Promise<DirectoryListing> {
  const state = store.getState();
  const unknown = state.unknownExecution;
  const verify = Boolean(unknown && matchesVerification(unknown, storageId, revision, location));
  const queryKeyJson = JSON.stringify(context.queryKey);
  const refresh = verify || state.commands.getManualRefreshKey() === queryKeyJson;
  const signal = refresh ? context.signal : undefined;
  const externalTarget = state.externalFlow.kind !== "idle" ? state.externalFlow.target : null;

  const result = refresh
    ? await fetchStorageFiles(storageId, location, true)
    : externalTarget
      ? await fetchStorageFiles(storageId, location, true, undefined, true)
      : parentLocation
        ? await fetchStorageFiles(storageId, location, false, parentLocation)
        : await fetchStorageFiles(storageId, location);

  if (externalTarget) {
    const { storage } = externalTarget;
    if (
      result.storage_id !== storage.storage_id ||
      result.revision !== storage.revision ||
      !result.location ||
      !["root", "id"].includes(result.location.kind)
    ) {
      throw new NavigationError("cancelled");
    }
    externalTarget.validateListing(result);
  }

  const matchesCurrentTarget =
    !signal?.aborted &&
    result.storage_id === storageId &&
    result.revision === revision;

  if (refresh && matchesCurrentTarget && hasDirectoryStructureChanged(queryClient, storageId, result)) {
    queryClient.removeQueries({
      queryKey: ["files", storageId, result.revision],
      predicate: (query) => JSON.stringify(query.queryKey) !== queryKeyJson,
    });
  }

  if (verify && unknown && matchesCurrentTarget) {
    store.getState().commands.confirmDirectoryVerified(unknown);
  }

  return result;
}
