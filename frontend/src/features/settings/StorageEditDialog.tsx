import { useState, type ComponentType } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import AccountCircleIcon from "@mui/icons-material/AccountCircle";
import GoogleIcon from "@mui/icons-material/Google";
import MicrosoftIcon from "@mui/icons-material/Microsoft";
import {
  Alert, Box, Button, Dialog, DialogActions, DialogContent, DialogTitle,
  Divider, Stack, TextField, Tooltip, Typography,
} from "@mui/material";
import type { SxProps, Theme } from "@mui/material/styles";
import { useMutation } from "@tanstack/react-query";
import { deleteStorage, disconnectStorage, pickStorageFolder, updateStorage } from "../../api/client";
import baiduIcon from "../../assets/icons/ui/baidu.svg";
import { errorMessage, useNotification } from "../../components/NotificationProvider";
import { translateMessage, type LocalizedMessage } from "../../i18n/messages";
import type { StorageInfo, StorageProviderDefinition } from "../../types";
import { ConfigFields } from "./StorageConfigFields";
import {
  buildConfig, missingRequiredConfig, readConfigDraft, secretPayload,
  storageSettingsBodySx,
} from "./storageConfigHelpers";
import type { StorageOAuthState } from "./useStorageOAuth";

const baiduIconSx = {
  display: "inline-block",
  width: "1em",
  height: "1em",
  fontSize: "1.5rem",
  bgcolor: "currentColor",
  mask: `url("${baiduIcon}") center / contain no-repeat`,
  WebkitMask: `url("${baiduIcon}") center / contain no-repeat`,
} as const;

function BaiduIcon({ sx }: { sx?: SxProps<Theme> }) {
  return (
    <Box
      component="span"
      aria-hidden="true"
      sx={sx ? [baiduIconSx, ...(Array.isArray(sx) ? sx : [sx])] : baiduIconSx}
    />
  );
}

type AuthorizationIconComponent = ComponentType<{ sx?: SxProps<Theme> }>;

const authorizationIcons = new Map<string, AuthorizationIconComponent>([
  ["google_drive", GoogleIcon],
  ["onedrive", MicrosoftIcon],
  ["baidu_netdisk", BaiduIcon],
]);

function deriveAuthCopy(status: StorageOAuthState["status"], providerType: string, t: TFunction) {
  if (status.isPending) {
    return { title: t("storage:authLoading"), description: t("storage:accountLoading") };
  }
  if (status.error) {
    return { title: t("storage:authReadFailed"), description: t("storage:authReadHelp") };
  }
  if (status.data?.connected) {
    return {
      title: status.data.account_display_name ?? t(`providers:${providerType}.accountLabel`, { defaultValue: providerType }),
      description: status.data.account_email ?? t("storage:noEmail"),
    };
  }
  return { title: t("storage:unauthorized"), description: t("storage:signInHelp") };
}

function StorageAuthSection({ providerType, oauth, busy, onDisconnect }: {
  providerType: string;
  oauth: StorageOAuthState;
  busy: boolean;
  onDisconnect: () => void;
}) {
  const { t } = useTranslation();
  const authCopy = deriveAuthCopy(oauth.status, providerType, t);
  const AuthorizationIcon: AuthorizationIconComponent = authorizationIcons.get(providerType) ?? AccountCircleIcon;

  return (
    <>
      <Divider />
      <Stack direction="row" spacing={1.5} sx={{ alignItems: "center" }}>
        <AuthorizationIcon sx={{ color: oauth.authorized ? "text.primary" : "text.disabled", flexShrink: 0 }} />
        <Box sx={{ flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>
          <Typography variant="body2" sx={{ lineHeight: 1.5 }}>{authCopy.title}</Typography>
          <Typography variant="caption" component="div" color="text.secondary" sx={{ lineHeight: 1.3 }}>
            {oauth.awaitingAuth && !oauth.status.error ? t("storage:completeAuthInPopup") : authCopy.description}
          </Typography>
        </Box>
        {oauth.status.data?.connected ? (
          <Button variant="text" color="error" disabled={busy} sx={{ flexShrink: 0 }} onClick={onDisconnect}>
            {t("storage:signOut")}
          </Button>
        ) : (
          <Button variant="text" disabled={busy || !oauth.status.data?.configured} sx={{ flexShrink: 0 }}
            onClick={oauth.beginAuthorization}>
            {oauth.awaitingAuth ? t("storage:awaitingAuth") : t("storage:signIn")}
          </Button>
        )}
      </Stack>
    </>
  );
}

export interface StorageEditDialogProps {
  storage: StorageInfo;
  providerDefinition: StorageProviderDefinition;
  executing: boolean;
  verifying: boolean;
  oauth: StorageOAuthState;
  refresh: () => void;
  onClose: () => void;
}

export function StorageEditDialog({
  storage,
  providerDefinition,
  executing,
  verifying,
  oauth,
  refresh,
  onClose,
}: StorageEditDialogProps) {
  const { t } = useTranslation();
  const notify = useNotification();
  const [storageName, setStorageName] = useState(storage.name);
  const [draft, setDraft] = useState(() => readConfigDraft(providerDefinition.config_fields, storage.config));
  const [clientSecret, setClientSecret] = useState("");

  const operation = useMutation({
    gcTime: 0,
    mutationFn: (action: { run: () => Promise<unknown>; message: LocalizedMessage; severity?: "success" | "warning" }) => action.run(),
    onSuccess: (_result, action) => {
      setClientSecret("");
      refresh();
      notify(action.message, action.severity);
    },
    onError: (error) => notify({ error, errorContext: "storage" }, "error"),
  });

  const pick = useMutation({
    mutationFn: (_fieldKey: string) => pickStorageFolder(storage.storage_id),
    onSuccess: (result, fieldKey) => {
      if (!result.selected) return;
      setDraft((current) => ({ ...current, [fieldKey]: result.root_path }));
      refresh();
      notify({ key: "files:notifications.rootSelected" });
    },
    onError: (error) => notify({ error, errorContext: "storage" }, "error"),
  });

  const renaming = executing || storage.busy;
  const busy = verifying || renaming || operation.isPending || pick.isPending || oauth.isPending;
  const isDefault = storage.storage_id === "default-local";
  const requestError = operation.error ?? pick.error ?? oauth.status.error;
  const nameTooLong = Array.from(storageName.trim()).length > 20;
  const saveDisabled = busy || !storageName.trim() || nameTooLong || missingRequiredConfig(providerDefinition.config_fields, draft);
  const requestErrorMessage = oauth.authError !== undefined
    ? translateMessage(oauth.authError, t)
    : requestError ? errorMessage(requestError, t, "storage") : "";

  const save = () => {
    if (nameTooLong) return;
    operation.mutate({
      run: () => updateStorage(storage.storage_id, {
        name: storageName.trim(),
        config: buildConfig(providerDefinition.config_fields, draft),
        ...secretPayload(providerDefinition.config_fields, clientSecret),
      }),
      message: { key: "storage:updated" },
    });
  };

  const closeEditor = () => {
    if (!busy) onClose();
  };

  const disconnectAccount = () => {
    operation.mutate({
      run: () => disconnectStorage(storage.storage_id),
      message: { key: "storage:signedOut" },
    });
  };

  const removeStorage = () => {
    operation.mutate({
      run: () => deleteStorage(storage.storage_id),
      message: { key: "storage:deleted", values: { storageName: storage.name } },
      severity: "warning",
    }, { onSuccess: onClose });
  };

  return (
    <Dialog open fullWidth maxWidth="sm" sx={storageSettingsBodySx}
      aria-labelledby={`edit-storage-${storage.storage_id}-title`} onClose={closeEditor}>
      <DialogTitle id={`edit-storage-${storage.storage_id}-title`}>{t("storage:dialogTitle", { storageName: storage.name })}</DialogTitle>
      <DialogContent dividers>
        <Stack spacing={2}>
          <TextField variant="standard" label={t("storage:name")} size="small" value={storageName} disabled={busy}
            error={nameTooLong} helperText={nameTooLong ? t("errors:storageNameLength") : undefined}
            onChange={(event) => setStorageName(event.target.value)} />
          <ConfigFields providerDefinition={providerDefinition} draft={draft} clientSecret={clientSecret}
            disabled={busy} hasClientSecret={storage.has_client_secret}
            onChange={(key, value) => setDraft((current) => ({ ...current, [key]: value }))}
            onSecretChange={setClientSecret} onPick={(key) => pick.mutate(key)} />
          <Box sx={{ display: "flex", justifyContent: "flex-end" }}>
            <Button variant="text" disabled={saveDisabled} onClick={save}>{t("common:save")}</Button>
          </Box>
          {providerDefinition.browser_auth && (
            <StorageAuthSection providerType={providerDefinition.provider_type} oauth={oauth} busy={busy}
              onDisconnect={disconnectAccount} />
          )}
          {(requestError || oauth.authError) && <Alert severity="error">{requestErrorMessage}</Alert>}
          {renaming && <Alert severity="info">{t("storage:busyHelp")}</Alert>}
        </Stack>
      </DialogContent>
      <DialogActions sx={{ px: 3, py: 2 }}>
        <Tooltip title={isDefault ? t("storage:defaultCannotDelete") : t("storage:deleteHelp")}
          slotProps={{ tooltip: { sx: { fontSize: "caption.fontSize" } } }}>
          <span>
            <Button color="error" disabled={busy || isDefault} onClick={removeStorage}>{t("common:delete")}</Button>
          </span>
        </Tooltip>
        <Box sx={{ flex: 1 }} />
        {oauth.awaitingAuth
          ? <Button onClick={oauth.stopWaitingForAuth}>{t("storage:stopWaitingForAuth")}</Button>
          : <Button disabled={busy} onClick={closeEditor}>{t("common:close")}</Button>}
      </DialogActions>
    </Dialog>
  );
}
