import type { RuleSpec } from "../../types";

export const DEFAULT_RULES: Record<string, RuleSpec> = {
  padding: {
    type: "padding",
    enabled: true,
    config: {
      mode: "number",
      length: 3,
      fill_character: "",
      side: "left",
    },
  },
  replace: {
    type: "replace",
    enabled: true,
    config: {
      search: "",
      replacement: "",
      occurrence: "all",
      case_sensitive: true,
      whole_word: false,
      ignore_extension: true,
    },
  },
  remove: {
    type: "remove",
    enabled: true,
    config: {
      search: "",
      occurrence: "all",
      case_sensitive: true,
      whole_word: false,
      ignore_extension: true,
    },
  },
  insert: {
    type: "insert",
    enabled: true,
    config: {
      text: "",
      position: "prefix",
      index: 1,
      from_right: false,
      anchor: "",
    },
  },
  delete: {
    type: "delete",
    enabled: true,
    config: {
      from_mode: "position",
      from_position: 1,
      from_delimiter: "",
      until_mode: "count",
      until_count: 1,
      until_delimiter: "",
      delete_current_name: false,
      ignore_extension: true,
      from_right: false,
      keep_delimiters: false,
    },
  },
  case: {
    type: "case",
    enabled: true,
    config: {
      mode: "capitalize_words",
      fragments: "",
      preserve_case: false,
      ignore_extension: true,
      extension_case: "none",
    },
  },
  serialize: {
    type: "serialize",
    enabled: true,
    config: {
      numbering_system: "decimal",
      start: 1,
      repeat: 1,
      step: 1,
      reset_every: null,
      pad_length: null,
      position: "prefix",
      index: 1,
      from_right: false,
      ignore_extension: true,
    },
  },
  user_input: {
    type: "user_input",
    enabled: true,
    config: {
      text: "",
      position: "replace",
      ignore_extension: true,
    },
  },
};

const RULE_DEFAULTS_STORAGE_KEY = "rename_studio.rule_defaults";

const TRANSIENT_TEXT_FIELDS: Partial<Record<string, ReadonlySet<string>>> = {
  replace: new Set(["search", "replacement"]),
  remove: new Set(["search"]),
  insert: new Set(["text", "anchor"]),
  delete: new Set(["from_delimiter", "until_delimiter"]),
  case: new Set(["fragments"]),
  user_input: new Set(["text"]),
};

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isCompatibleDefaultValue(baseValue: unknown, candidate: unknown): boolean {
  if (baseValue === null) {
    return candidate === null || (typeof candidate === "number" && Number.isFinite(candidate));
  }
  if (typeof baseValue === "number") {
    return typeof candidate === "number" && Number.isFinite(candidate);
  }
  return typeof candidate === typeof baseValue;
}

export function filterPersistableRuleConfig(
  type: string,
  config: Record<string, unknown>,
): Record<string, unknown> {
  const base = DEFAULT_RULES[type]?.config;
  if (!base) return {};
  const transient = TRANSIENT_TEXT_FIELDS[type];
  const filtered: Record<string, unknown> = {};
  for (const [key, baseValue] of Object.entries(base)) {
    if (transient?.has(key)) continue;
    if (Object.prototype.hasOwnProperty.call(config, key) && isCompatibleDefaultValue(baseValue, config[key])) {
      filtered[key] = config[key];
    }
  }
  return filtered;
}

function readSavedRuleDefaults(): Record<string, Record<string, unknown>> {
  try {
    const raw = window.localStorage.getItem(RULE_DEFAULTS_STORAGE_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!isPlainObject(parsed)) return {};
    const saved: Record<string, Record<string, unknown>> = {};
    for (const [type, value] of Object.entries(parsed)) {
      if (isPlainObject(value)) saved[type] = value;
    }
    return saved;
  } catch {
    return {};
  }
}

export function saveRuleDefault(type: string, config: Record<string, unknown>): boolean {
  if (DEFAULT_RULES[type] === undefined) return false;
  const filtered = filterPersistableRuleConfig(type, config);
  const next = { ...readSavedRuleDefaults(), [type]: filtered };
  try {
    window.localStorage.setItem(RULE_DEFAULTS_STORAGE_KEY, JSON.stringify(next));
    return true;
  } catch {
    return false;
  }
}

export function clearSavedRuleDefaults(): boolean {
  try {
    window.localStorage.removeItem(RULE_DEFAULTS_STORAGE_KEY);
    return true;
  } catch {
    return false;
  }
}

export function createRuleFromDefault(type: string, useSavedDefaults: boolean): RuleSpec {
  const base = DEFAULT_RULES[type];
  if (!useSavedDefaults) return cloneRule(base);
  const saved = readSavedRuleDefaults()[type];
  if (!saved) return cloneRule(base);
  return {
    ...base,
    config: { ...base.config, ...filterPersistableRuleConfig(type, saved) },
  };
}

export function cloneRule(rule: RuleSpec): RuleSpec {
  return { ...rule, config: { ...rule.config } };
}
