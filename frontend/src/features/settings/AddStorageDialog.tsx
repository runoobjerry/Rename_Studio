import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Alert, Button, Dialog, DialogActions, DialogContent, DialogTitle, MenuItem, Stack, TextField,
} from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { createStorage, pickLocalFolderDraft } from "../../api/client";
import { errorMessage, useNotification } from "../../components/NotificationProvider";
import type { StorageProviderDefinition } from "../../types";
import { ConfigFields } from "./StorageConfigFields";
import {
  buildConfig, missingRequiredConfig, secretPayload, storageSettingsBodySx,
  type ConfigDraft,
} from "./storageConfigHelpers";

export interface AddStorageDialogProps {
  providerDefinitions: {
    data?: StorageProviderDefinition[];
    isError: boolean;
    error: Error | null;
  };
  onClose: () => void;
}

export function AddStorageDialog({ providerDefinitions, onClose }: AddStorageDialogProps) {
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
