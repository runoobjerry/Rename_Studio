import { useEffect, useLayoutEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import { useNotification } from "../../components/NotificationProvider";
import { useWorkspaceStoreApi, type WorkspaceStoreState } from "../../stores/workspace";
import type { StorageInfo, StorageProviderDefinition } from "../../types";
import { matchBrowserTarget, NavigationError, registerBrowserNavigator } from "./navigation";
import { installBrowserBridge } from "./browserBridge";
import { navigationAdapters } from "./adapters";

interface BrowserNavigationOptions {
  onBeforeSwitch: () => void;
}

function isWorkspaceBusy(state: WorkspaceStoreState): boolean {
  return (
    state.previewStatus === "pending" ||
    Boolean(state.pendingRenameRecord) ||
    state.executionStatus === "pending" ||
    state.singleStatus === "pending" ||
    state.pickingLocalRoot ||
    state.resetPending
  );
}

export function useBrowserNavigation({ onBeforeSwitch }: BrowserNavigationOptions) {
  const notify = useNotification();
  const queryClient = useQueryClient();
  const store = useWorkspaceStoreApi();

  const onBeforeSwitchRef = useRef(onBeforeSwitch);
  useLayoutEffect(() => {
    onBeforeSwitchRef.current = onBeforeSwitch;
  });

  useEffect(
    () =>
      store.subscribe(
        (state) => isWorkspaceBusy(state) || Boolean(state.unknownExecution),
        (blocked) => {
          if (blocked) store.getState().commands.cancelExternalNavigation();
        },
      ),
    [store],
  );

  useEffect(
    () =>
      registerBrowserNavigator(async (request, onAccepted) => {
        const rejected = (code: string) => ({
          version: 1 as const,
          request_id: request.request_id,
          status: "rejected" as const,
          code,
        });
        const guard = () => {
          const state = store.getState();
          if (state.unknownExecution) throw new NavigationError("outcome_unresolved");
          const storagesData = queryClient.getQueryData<StorageInfo[]>(["storages"]);
          const activeStorage = storagesData?.find((entry) => entry.storage_id === state.storageId);
          if (isWorkspaceBusy(state) || activeStorage?.busy) throw new NavigationError("busy");
        };
        try {
          guard();
          const storagesState = queryClient.getQueryState<StorageInfo[]>(["storages"]);
          const providersState = queryClient.getQueryState<StorageProviderDefinition[]>(["storage-providers"]);
          if (
            storagesState?.status !== "success" ||
            !storagesState.data ||
            providersState?.status !== "success" ||
            !providersState.data
          ) {
            throw new NavigationError("busy");
          }
          const target = matchBrowserTarget(request, storagesState.data, providersState.data);
          const result = store.getState().commands.openExternalTarget(
            target,
            () => {
              store.getState().commands.resetForStorageChange();
              onBeforeSwitchRef.current();
            },
            guard,
          );
          onAccepted?.({ version: 1, request_id: request.request_id, status: "accepted" });
          await result;
          notify({
            key: "files:externalNavigation.opened",
            values: { host: navigationAdapters[request.type].sourceHost },
          });
          return {
            version: 1,
            request_id: request.request_id,
            status: "opened",
            storage_id: target.storage.storage_id,
          };
        } catch (error) {
          let code: string;
          if (error instanceof NavigationError) code = error.code;
          else if (error instanceof ApiError) code = error.code ?? "provider_error";
          else if (error instanceof Error && "status" in error && error.status === 0) code = "network_error";
          else throw error;
          notify(
            {
              key: code === "outcome_unresolved" ? "files:verification.required" : "files:externalNavigation.rejected",
              values: { code },
            },
            "warning",
          );
          return rejected(code);
        }
      }),
    [notify, queryClient, store],
  );

  useEffect(
    () =>
      installBrowserBridge((code) => {
        notify(
          {
            key: code === "result_timeout" ? "files:externalNavigation.unconfirmed" : "files:externalNavigation.rejected",
            values: { code },
          },
          "warning",
        );
      }),
    [notify],
  );
}
