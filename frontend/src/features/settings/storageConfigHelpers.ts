import type { StorageConfigField, StorageInfo } from "../../types";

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
