import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { fetchStorageAuthStatus, startStorageAuth } from "../../api/client";
import { useNotification } from "../../components/NotificationProvider";
import type { NotificationMessage } from "../../i18n/messages";

function parseHttpUrl(raw: string): URL | null {
  try {
    const parsed = new URL(raw);
    return parsed.protocol === "https:" || parsed.protocol === "http:" ? parsed : null;
  } catch {
    return null;
  }
}

function parseAuthCallbackMessage(data: unknown, storageId: string): { status: "connected" | "failed"; errorMessage: NotificationMessage } | null {
  if (
    typeof data !== "object" || data === null ||
    !("type" in data) || data.type !== "storage-auth" ||
    !("storage_id" in data) || data.storage_id !== storageId ||
    !("status" in data) || (data.status !== "connected" && data.status !== "failed")
  ) return null;

  let errorMessage: NotificationMessage = { key: "storage:authFailed" };
  if (
    data.status === "failed" &&
    "error_code" in data && data.error_code === "STORAGE_ACCOUNT_ALREADY_CONNECTED" &&
    "details" in data && typeof data.details === "object" && data.details !== null &&
    "storage_name" in data.details && typeof data.details.storage_name === "string"
  ) {
    errorMessage = { key: "storage:accountAlreadyAuthorized", values: { storageName: data.details.storage_name } };
  }
  return { status: data.status, errorMessage };
}

interface UseStorageOAuthOptions {
  storageId: string;
  revision: number;
  requiresAuth: boolean;
  refresh: () => void;
}

export function useStorageOAuth({ storageId, revision, requiresAuth, refresh }: UseStorageOAuthOptions) {
  const notify = useNotification();
  const [awaitingAuth, setAwaitingAuth] = useState(false);
  const [authError, setAuthError] = useState<NotificationMessage>();
  const popup = useRef<Window | null>(null);
  const callbackOrigin = useRef<string>();
  const mounted = useRef(true);

  const status = useQuery({
    queryKey: ["storage-auth", storageId, revision],
    queryFn: () => fetchStorageAuthStatus(storageId),
    enabled: requiresAuth,
    refetchInterval: awaitingAuth ? 2_000 : false,
    refetchIntervalInBackground: true,
  });

  const closePopup = () => {
    const authWindow = popup.current;
    popup.current = null;
    authWindow?.close();
  };

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      closePopup();
    };
  }, []);

  const connect = useMutation({
    mutationFn: () => startStorageAuth(storageId),
    onSuccess: (result) => {
      const redirectUrl = parseHttpUrl(result.redirect_uri);
      const authorizationUrl = parseHttpUrl(result.authorization_url);
      if (!mounted.current || !redirectUrl || !authorizationUrl) {
        closePopup();
        if (mounted.current) setAuthError({ key: "storage:authFailed" });
        return;
      }
      callbackOrigin.current = redirectUrl.origin;
      if (popup.current) popup.current.location.href = result.authorization_url;
      setAwaitingAuth(true);
      refresh();
    },
    onError: (error) => {
      closePopup();
      if (mounted.current) setAuthError({ error, errorContext: "storage" });
    },
  });

  useEffect(() => {
    const receive = (event: MessageEvent) => {
      if (!popup.current || event.source !== popup.current || event.origin !== callbackOrigin.current) return;
      const parsed = parseAuthCallbackMessage(event.data, storageId);
      if (!parsed) return;
      setAwaitingAuth(false);
      popup.current = null;
      setAuthError(parsed.status === "failed" ? parsed.errorMessage : undefined);
      if (parsed.status === "connected") notify({ key: "storage:authorizedNotice" });
      refresh();
    };
    window.addEventListener("message", receive);
    return () => window.removeEventListener("message", receive);
  }, [storageId, notify, refresh]);

  const authorized = status.isSuccess && status.data.connected;
  useEffect(() => {
    // Cross-origin isolation can sever the popup reference and prevent the callback message.
    if (!awaitingAuth || !popup.current || !authorized) return;
    popup.current = null;
    setAwaitingAuth(false);
    notify({ key: "storage:authorizedNotice" });
    refresh();
  }, [awaitingAuth, authorized, notify, refresh]);

  const beginAuthorization = () => {
    popup.current = window.open("about:blank", `storage-auth-${storageId}`, "popup,width=600,height=720");
    if (!popup.current) {
      setAuthError({ key: "storage:popupBlocked" });
      return;
    }
    setAuthError(undefined);
    connect.mutate();
  };

  const stopWaitingForAuth = () => {
    closePopup();
    setAwaitingAuth(false);
    refresh();
  };

  return {
    status,
    authorized,
    awaitingAuth,
    authError,
    isPending: connect.isPending || awaitingAuth,
    beginAuthorization,
    stopWaitingForAuth,
  };
}

export type StorageOAuthState = ReturnType<typeof useStorageOAuth>;
