import type { RuleSpec } from "../../types";

export const DEFAULT_RULES: Record<string, RuleSpec> = {
  padding: {
    type: "padding",
    enabled: true,
    config: {
      mode: "number",
      length: 3,
      fill_character: "_",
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

export function cloneRule(rule: RuleSpec): RuleSpec {
  return { ...rule, config: { ...rule.config } };
}
