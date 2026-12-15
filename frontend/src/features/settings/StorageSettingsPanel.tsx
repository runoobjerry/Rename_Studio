import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import EditIcon from "@mui/icons-material/Edit";
import AddIcon from "@mui/icons-material/Add";
import ErrorIcon from "@mui/icons-material/Error";
import Verified from "@mui/icons-material/Verified";
import {
  Button, Card, Chip, Divider, Skeleton, Stack, Table, TableBody,
  TableCell, TableContainer, TableHead, TableRow, Tooltip, Typography,
  type ChipProps,
} from "@mui/material";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { fetchStorageProviders, fetchStorages } from "../../api/client";
import { PanelIconButton } from "../../components/PanelIconButton";
import type { StorageInfo, StorageProviderDefinition } from "../../types";
import { AddStorageDialog } from "./AddStorageDialog";
import { storageSettingsBodySx } from "./storageConfigHelpers";
import { StorageEditDialog } from "./StorageEditDialog";
import { useStorageOAuth, type StorageOAuthState } from "./useStorageOAuth";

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
    return {
      label: status.data.account_email || status.data.account_display_name || t("storage:authorized"),
      color: "success",
      icon: <Verified />,
    };
  }
  return { label: t("storage:unauthorized"), color: "warning", icon: <ErrorIcon /> };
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
