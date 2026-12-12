import { createContext, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { useNotification } from "../../components/NotificationProvider";
import { createWorkspaceStore } from "./createWorkspaceStore";
import { useWorkspaceQueries, WorkspaceQueryContext } from "./useWorkspaceQueries";
import type { WorkspaceStoreApi, WorkspaceStoreState } from "./types";

const WorkspaceStoreContext = createContext<WorkspaceStoreApi | null>(null);

interface WorkspaceStoreProviderProps {
  children: ReactNode;
  storeRef?: { current: WorkspaceStoreApi | null };
  autoRestoreCloud?: boolean;
}

export function WorkspaceStoreProvider({
  children,
  storeRef,
  autoRestoreCloud = true,
}: WorkspaceStoreProviderProps) {
  const queryClient = useQueryClient();
  const notify = useNotification();
  const { t } = useTranslation();

  const translateRef = useRef(t);
  const factoryResetRef = useRef<() => ReturnType<ReturnType<typeof useWorkspaceQueries>["appSettings"]["factoryReset"]>>(
    () => Promise.reject(new Error("WorkspaceStoreProvider not mounted")),
  );
  const saveAppSettingsRef = useRef<ReturnType<typeof useWorkspaceQueries>["appSettings"]["save"]>(
    () => Promise.reject(new Error("WorkspaceStoreProvider not mounted")),
  );

  const [store] = useState<WorkspaceStoreApi>(() =>
    createWorkspaceStore({
      queryClient,
      notify,
      getTranslate: () => translateRef.current,
      factoryResetSettings: () => factoryResetRef.current(),
      saveAppSettings: (changes) => saveAppSettingsRef.current(changes),
    }),
  );

  const querySnapshot = useWorkspaceQueries(store, { autoRestoreCloud });

  useLayoutEffect(() => {
    translateRef.current = t;
    factoryResetRef.current = querySnapshot.appSettings.factoryReset;
    saveAppSettingsRef.current = querySnapshot.appSettings.save;
  });

  useLayoutEffect(() => {
    if (storeRef) storeRef.current = store;
    return () => {
      if (storeRef && storeRef.current === store) storeRef.current = null;
    };
  }, [store, storeRef]);

  useEffect(() => {
    store.getState().commands.activate();
    return () => {
      store.getState().commands.dispose();
    };
  }, [store]);

  return (
    <WorkspaceStoreContext.Provider value={store}>
      <WorkspaceQueryContext.Provider value={querySnapshot}>
        {children}
      </WorkspaceQueryContext.Provider>
    </WorkspaceStoreContext.Provider>
  );
}

export function useWorkspaceStoreApi(): WorkspaceStoreApi {
  const store = useContext(WorkspaceStoreContext);
  if (!store) throw new Error("useWorkspaceStoreApi requires WorkspaceStoreProvider");
  return store;
}

export function useWorkspaceStore<T>(selector: (state: WorkspaceStoreState) => T): T {
  const store = useWorkspaceStoreApi();
  return useStore(store, selector);
}
