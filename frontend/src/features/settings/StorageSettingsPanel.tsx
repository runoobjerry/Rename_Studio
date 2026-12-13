import { useCallback, useState, type ComponentType } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import EditIcon from "@mui/icons-material/Edit";
import AddIcon from "@mui/icons-material/Add";
import FolderOpenIcon from "@mui/icons-material/FolderOpen";
import ErrorIcon from "@mui/icons-material/Error";
import Verified from "@mui/icons-material/Verified";
import AccountCircleIcon from "@mui/icons-material/AccountCircle";
import GoogleIcon from "@mui/icons-material/Google";
import MicrosoftIcon from "@mui/icons-material/Microsoft";
import {
  Alert, Box, Button, Card, Dialog, DialogActions, DialogContent, DialogTitle,
  Divider, MenuItem, Stack, Chip, TextField, Typography, Table, TableBody,
  TableCell, TableContainer, TableHead, TableRow, Tooltip, Skeleton,
  type ChipProps,
} from "@mui/material";
import type { SxProps, Theme } from "@mui/material/styles";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  createStorage, deleteStorage, disconnectStorage, fetchStorageProviders,
  fetchStorages, pickLocalFolderDraft, pickStorageFolder, updateStorage,
} from "../../api/client";
import baiduIcon from "../../assets/icons/ui/baidu.svg";
import { errorMessage, useNotification } from "../../components/NotificationProvider";
import { PanelIconButton } from "../../components/PanelIconButton";
import { translateMessage, type LocalizedMessage } from "../../i18n/messages";
import type { StorageConfigField, StorageInfo, StorageProviderDefinition } from "../../types";
import { useStorageOAuth, type StorageOAuthState } from "./useStorageOAuth";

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

const storageSettingsBodySx = {
  "& .MuiInputBase-root, & .MuiInputLabel-root, & .MuiButton-root": {
    fontSize: "body2.fontSize",
  },
  "& .MuiChip-root, & .MuiAlert-message": {
    fontSize: "caption.fontSize",
  },
} as const;

type ConfigDraft = Record<string, string>;

function readConfigDraft(fields: StorageConfigField[], config: StorageInfo["config"]): ConfigDraft {
  return Object.fromEntries(fields.filter((field) => field.target === "config").map((field) => {
    const value = config[field.key];
    return [field.key, typeof value === "string" ? value : ""];
  }));
}

function buildConfig(fields: StorageConfigField[], draft: ConfigDraft): StorageInfo["config"] {
  return Object.fromEntries(fields.filter((field) => field.target === "config").map((field) => {
    const value = (draft[field.key] ?? "").trim();
    return [field.key, field.nullable && !value ? null : value];
  }));
}

function missingRequiredConfig(fields: StorageConfigField[], draft: ConfigDraft): boolean {
  return fields.some((field) => field.target === "config" && field.required && !draft[field.key]?.trim());
}

function secretPayload(fields: StorageConfigField[], secret: string): { client_secret?: string } {
  // 密钥保持顶层只写语义；编辑时留空不提交，交由服务端保留已有凭据。
  return fields.some((field) => field.target === "client_secret") && secret.trim()
    ? { client_secret: secret.trim() } : {};
}

function deriveStatusChip(
  requiresAuth: boolean,
  status: StorageOAuthState["status"],
  providerType: string,
  t: TFunction,
): { label: string; color: ChipProps["color"]; icon: ChipProps["icon"] } {
  if (!requiresAuth) {
    return {
      label: t(`providers:${providerType}.name`, { defaultValue: providerType }),
      color: "success",
      icon: <Verified />,
    };
  }
  if (status.isPending) {
    return { label: t("storage:reading"), color: "default", icon: undefined };
  }
  if (status.error) {
    return { label: t("storage:readFailed"), color: "error", icon: <ErrorIcon /> };
  }
  if (status.data?.connected) {
    return { label: status.data.account_email ?? t("storage:noEmail"), color: "success", icon: <Verified /> };
  }
  return { label: t("storage:unauthorized"), color: "warning", icon: <ErrorIcon /> };
}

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

function ConfigFields({ providerDefinition, draft, clientSecret, disabled, creating = false, hasClientSecret = false,
  onChange, onSecretChange, onPick }: {
  providerDefinition: StorageProviderDefinition;
  draft: ConfigDraft;
  clientSecret: string;
  disabled: boolean;
  creating?: boolean;
  hasClientSecret?: boolean;
  onChange: (key: string, value: string) => void;
  onSecretChange: (value: string) => void;
  onPick: (key: string) => void;
}) {
  const { t } = useTranslation();
  return <>{providerDefinition.config_fields.map((field) => {
    const secret = field.target === "client_secret";
    const pickable = providerDefinition.local_picker && field.input_type === "directory";
    const key = `providers:${providerDefinition.provider_type}.fields.${field.key}`;
    const label = t(creating ? [`${key}.createLabel`, `${key}.label`] : `${key}.label`, { defaultValue: field.key });
    const helpKeys = [`${key}.help`];
    if (creating) helpKeys.unshift(`${key}.createHelp`);
    else if (secret && hasClientSecret) helpKeys.unshift(`${key}.savedHelp`);
    const helpText = t(helpKeys, { defaultValue: "" });
    const input = (
      <TextField key={field.key} variant="standard" size="small"
        label={label}
        type={field.input_type === "password" ? "password" : "text"}
        value={secret ? clientSecret : draft[field.key] ?? ""} disabled={disabled}
        autoComplete={field.input_type === "password" ? "new-password" : undefined}
        helperText={helpText}
        onChange={(event) => secret ? onSecretChange(event.target.value) : onChange(field.key, event.target.value)}
        sx={pickable ? { flex: 1, minWidth: 0 } : undefined} />
    );
    return pickable ? (
      <Stack key={field.key} direction="row" spacing={1} sx={{ alignItems: "flex-end" }}>
        {input}
        <Tooltip title={t("storage:browse")}
          slotProps={{ tooltip: { sx: { fontSize: "caption.fontSize" } } }}>
          <span>
            <PanelIconButton aria-label={t("storage:browse")} disabled={disabled} onClick={() => onPick(field.key)}>
              <FolderOpenIcon />
            </PanelIconButton>
          </span>
        </Tooltip>
      </Stack>
    ) : input;
  })}</>;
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

function StorageEditDialog({ storage, providerDefinition, executing, verifying, oauth, refresh, onClose }: {
  storage: StorageInfo;
  providerDefinition: StorageProviderDefinition;
  executing: boolean;
  verifying: boolean;
  oauth: StorageOAuthState;
  refresh: () => void;
  onClose: () => void;
}) {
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

function StorageRow({ storage, executing, verifying, providerDefinition }: {
  storage: StorageInfo;
  executing: boolean;
  verifying: boolean;
  providerDefinition: StorageProviderDefinition;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [editing, setEditing] = useState(false);

  const refresh = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ["app-settings"] });
    void queryClient.invalidateQueries({ queryKey: ["storages"] });
    void queryClient.invalidateQueries({ queryKey: ["storage-auth", storage.storage_id] });
    void queryClient.invalidateQueries({ queryKey: ["files", storage.storage_id] });
  }, [queryClient, storage.storage_id]);

  const oauth = useStorageOAuth({
    storageId: storage.storage_id,
    revision: storage.revision,
    requiresAuth: providerDefinition.browser_auth,
    refresh,
  });

  const renaming = executing || storage.busy;
  const rowBusy = verifying || renaming || oauth.isPending;
  const chip = deriveStatusChip(providerDefinition.browser_auth, oauth.status, providerDefinition.provider_type, t);

  return <>
    <TableRow hover>
      <TableCell sx={{ maxWidth: 240, overflowWrap: "anywhere", color: "text.primary" }}>{storage.name}</TableCell>
      <TableCell>{t(`providers:${providerDefinition.provider_type}.name`, { defaultValue: providerDefinition.provider_type })}</TableCell>
      <TableCell>
        <Chip size="small" variant="outlined" color={chip.color} icon={chip.icon} label={chip.label} />
        {(renaming || verifying) && (
          <Typography variant="caption" component="div" color="text.secondary" sx={{ mt: 0.5 }}>
            {verifying ? t("files:verification.required") : t("storage:executing")}
          </Typography>
        )}
      </TableCell>
      <TableCell align="right">
        <Tooltip title={verifying ? t("files:verification.required") : rowBusy ? t("storage:busyEdit") : t("storage:edit")}
          slotProps={{ tooltip: { sx: { fontSize: "caption.fontSize" } } }}>
          <span>
            <PanelIconButton aria-label={t("storage:editLabel", { storageName: storage.name })} disabled={rowBusy} onClick={() => setEditing(true)}>
              <EditIcon />
            </PanelIconButton>
          </span>
        </Tooltip>
      </TableCell>
    </TableRow>
    {editing && (
      <StorageEditDialog
        storage={storage}
        providerDefinition={providerDefinition}
        executing={executing}
        verifying={verifying}
        oauth={oauth}
        refresh={refresh}
        onClose={() => setEditing(false)}
      />
    )}
  </>;
}

function AddStorageDialog({ providerDefinitions, onClose }: {
  providerDefinitions: {
    data?: StorageProviderDefinition[];
    isError: boolean;
    error: Error | null;
  };
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const notify = useNotification();
  const queryClient = useQueryClient();
  const [providerType, setProviderType] = useState(() => providerDefinitions.data?.[0]?.provider_type ?? "");
  const [storageName, setStorageName] = useState("");
  const [draft, setDraft] = useState<ConfigDraft>({});
  const [clientSecret, setClientSecret] = useState("");

  const create = useMutation({
    gcTime: 0,
    mutationFn: (providerDefinition: StorageProviderDefinition) => createStorage({
      provider_type: providerDefinition.provider_type, name: storageName.trim(),
      config: buildConfig(providerDefinition.config_fields, draft),
      ...secretPayload(providerDefinition.config_fields, clientSecret),
    }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["storages"] });
      notify({ key: "storage:created" });
      onClose();
    },
    onError: (error) => notify({ error, errorContext: "storage" }, "error"),
  });

  const pickDraft = useMutation({
    mutationFn: (_fieldKey: string) => pickLocalFolderDraft(),
    onSuccess: (result, fieldKey) => {
      if (result.selected) setDraft((current) => ({ ...current, [fieldKey]: result.root_path }));
    },
    onError: (error) => notify({ error, errorContext: "storage" }, "error"),
  });

  const addingBusy = create.isPending || pickDraft.isPending;
  const createError = create.error ?? pickDraft.error ?? providerDefinitions.error;
  const selectedProviderDefinition = providerDefinitions.data?.find((entry) => entry.provider_type === providerType);
  const nameTooLong = Array.from(storageName.trim()).length > 20;
  const createDisabled = addingBusy || !selectedProviderDefinition || providerDefinitions.isError || !storageName.trim() || nameTooLong ||
    missingRequiredConfig(selectedProviderDefinition.config_fields, draft);
  const selectedProviderType = selectedProviderDefinition?.provider_type ?? "";

  const closeAddDialog = () => {
    if (!addingBusy) onClose();
  };

  const changeProviderType = (nextProviderType: string) => {
    setProviderType(nextProviderType);
    setDraft({});
    setClientSecret("");
    pickDraft.reset();
  };

  const addStorage = () => {
    if (!selectedProviderDefinition || nameTooLong) return;
    create.mutate(selectedProviderDefinition);
  };

  return (
    <Dialog open fullWidth maxWidth="sm" sx={storageSettingsBodySx} aria-labelledby="add-storage-title"
      onClose={closeAddDialog}>
      <DialogTitle id="add-storage-title">{t("storage:add")}</DialogTitle>
      <DialogContent dividers>
        <Stack spacing={2}>
          <TextField variant="standard" select label={t("storage:service")} size="small" value={selectedProviderType}
            disabled={addingBusy} onChange={(event) => changeProviderType(event.target.value)}
            sx={{ width: { xs: 156, sm: 180 }, flexShrink: 0 }}>
            {(providerDefinitions.data ?? []).map((providerDefinition) => (
              <MenuItem key={providerDefinition.provider_type} value={providerDefinition.provider_type}
                sx={{ fontSize: "body2.fontSize" }}>
                {t(`providers:${providerDefinition.provider_type}.name`, { defaultValue: providerDefinition.provider_type })}
              </MenuItem>
            ))}
          </TextField>
          <TextField variant="standard" label={t("storage:name")} size="small" value={storageName} disabled={addingBusy}
            error={nameTooLong} helperText={nameTooLong ? t("errors:storageNameLength") : undefined}
            onChange={(event) => setStorageName(event.target.value)} />
          {selectedProviderDefinition && (
            <ConfigFields providerDefinition={selectedProviderDefinition} draft={draft} clientSecret={clientSecret}
              disabled={addingBusy} creating
              onChange={(key, value) => setDraft((current) => ({ ...current, [key]: value }))}
              onSecretChange={setClientSecret} onPick={(key) => pickDraft.mutate(key)} />
          )}
          {createError && <Alert severity="error">{errorMessage(createError, t, "storage")}</Alert>}
        </Stack>
      </DialogContent>
      <DialogActions sx={{ px: 3, py: 2 }}>
        <Button disabled={addingBusy} onClick={closeAddDialog}>{t("common:cancel")}</Button>
        <Button variant="text" disabled={createDisabled} onClick={addStorage}>{t("common:save")}</Button>
      </DialogActions>
    </Dialog>
  );
}

export function StorageSettingsPanel({ executingStorageId, verificationStorageId }: { executingStorageId?: string; verificationStorageId?: string }) {
  const { t } = useTranslation();
  const storages = useQuery({ queryKey: ["storages"], queryFn: fetchStorages });
  const providerDefinitions = useQuery({ queryKey: ["storage-providers"], queryFn: fetchStorageProviders });
  const [adding, setAdding] = useState(false);

  return <>
    <Card variant="outlined" sx={storageSettingsBodySx}>
      <Stack direction="row" sx={{ alignItems: "center", justifyContent: "space-between", gap: 2, p: { xs: 2, sm: 2.5 } }}>
        <Typography component="h3" variant="body2" sx={{ fontWeight: 500 }}>{t("storage:saved")}</Typography>
        <Button variant="outlined" size="small" startIcon={<AddIcon />} onClick={() => setAdding(true)}>
          {t("storage:add")}
        </Button>
      </Stack>
      <Divider />
      {storages.isPending ? (
        <Stack sx={{ p: 2 }} spacing={1}>
          <Skeleton height={36} />
          <Skeleton height={36} />
        </Stack>
      ) : (
        <TableContainer>
          <Table
            size="small"
            aria-label={t("storage:saved")}
            sx={{
              minWidth: 500,
              "& th": { color: "text.secondary", fontWeight: 500 },
              "& th, & td": { px: { xs: 2, sm: 2.5 }, py: 1.5, fontSize: "body2.fontSize" },
              "& td": { whiteSpace: "normal" },
              "& tbody tr:last-child td": { borderBottom: 0 },
            }}
          >
            <TableHead>
              <TableRow>
                <TableCell>{t("storage:name")}</TableCell>
                <TableCell>{t("storage:service")}</TableCell>
                <TableCell>{t("storage:status")}</TableCell>
                <TableCell align="right" aria-label={t("storage:actions")} sx={{ width: 60 }} />
              </TableRow>
            </TableHead>
            <TableBody>
              {(storages.data ?? []).map((storage) => {
                const providerDefinition = providerDefinitions.data?.find(
                  (entry) => entry.provider_type === storage.provider_type,
                );
                if (!providerDefinition) return (
                  <TableRow key={storage.storage_id}>
                    <TableCell>{storage.name}</TableCell>
                    <TableCell>{storage.provider_type}</TableCell>
                    <TableCell colSpan={2}>
                      <Typography variant="caption" color="text.secondary">{t("errors:storageServiceInfoUnavailable")}</Typography>
                    </TableCell>
                  </TableRow>
                );
                return (
                  <StorageRow key={storage.storage_id} storage={storage}
                    verifying={storage.storage_id === verificationStorageId}
                    executing={storage.storage_id === executingStorageId} providerDefinition={providerDefinition} />
                );
              })}
              {storages.isSuccess && storages.data.length === 0 && (
                <TableRow>
                  <TableCell colSpan={4} align="center">{t("storage:empty")}</TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </TableContainer>
      )}
    </Card>
    {adding && (
      <AddStorageDialog providerDefinitions={providerDefinitions} onClose={() => setAdding(false)} />
    )}
  </>;
}
