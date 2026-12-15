import { useTranslation } from "react-i18next";
import FolderOpenIcon from "@mui/icons-material/FolderOpen";
import { Stack, TextField, Tooltip } from "@mui/material";
import { PanelIconButton } from "../../components/PanelIconButton";
import type { StorageConfigField, StorageInfo, StorageProviderDefinition } from "../../types";

export const storageSettingsBodySx = {
  "& .MuiInputBase-root, & .MuiInputLabel-root, & .MuiButton-root": {
    fontSize: "body2.fontSize",
  },
  "& .MuiChip-root, & .MuiAlert-message": {
    fontSize: "caption.fontSize",
  },
} as const;

export type ConfigDraft = Record<string, string>;

export function readConfigDraft(fields: StorageConfigField[], config: StorageInfo["config"]): ConfigDraft {
  return Object.fromEntries(fields.filter((field) => field.target === "config").map((field) => {
    const value = config[field.key];
    return [field.key, typeof value === "string" ? value : ""];
  }));
}

export function buildConfig(fields: StorageConfigField[], draft: ConfigDraft): StorageInfo["config"] {
  return Object.fromEntries(fields.filter((field) => field.target === "config").map((field) => {
    const value = (draft[field.key] ?? "").trim();
    return [field.key, field.nullable && !value ? null : value];
  }));
}

export function missingRequiredConfig(fields: StorageConfigField[], draft: ConfigDraft): boolean {
  return fields.some((field) => field.target === "config" && field.required && !draft[field.key]?.trim());
}

export function secretPayload(fields: StorageConfigField[], secret: string): { client_secret?: string } {
  // 密钥保持顶层只写语义；编辑时留空不提交，交由服务端保留已有凭据。
  return fields.some((field) => field.target === "client_secret") && secret.trim()
    ? { client_secret: secret.trim() } : {};
}

export function ConfigFields({
  providerDefinition,
  draft,
  clientSecret,
  disabled,
  creating = false,
  hasClientSecret = false,
  onChange,
  onSecretChange,
  onPick,
}: {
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
