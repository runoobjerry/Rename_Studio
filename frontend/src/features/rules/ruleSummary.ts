import type { TFunction } from "i18next";

import type { RuleSpec } from "../../types";
import {
  DEFAULT_RULES,
  isPlainObject,
  MAX_SEQUENCE_INPUT,
  SERIALIZE_SYSTEM_RANGES,
} from "./ruleDefaults";

export type RuleSummaryStatus = "ready" | "incomplete" | "invalid" | "unsupported";

export interface RuleSummary {
  text: string;
  truncated: boolean;
  status: RuleSummaryStatus;
}

interface SummaryLimits {
  maxValueChars: number;
  maxTotalChars: number;
}

const CARD_LIMITS: SummaryLimits = {
  maxValueChars: 40,
  maxTotalChars: 160,
};

const TOOLTIP_LIMITS: SummaryLimits = {
  maxValueChars: 240,
  maxTotalChars: 500,
};

const INVALID = Symbol("invalid");
type ReadResult<T> = T | typeof INVALID;

const PADDING_MODES = ["number", "text"] as const;
const PADDING_SIDES = ["left", "right"] as const;
const INSERT_POSITIONS = ["prefix", "suffix", "index", "before_text", "after_text"] as const;
const DELETE_FROM_MODES = ["position", "delimiter"] as const;
const DELETE_UNTIL_MODES = ["count", "delimiter", "end"] as const;
const EXTENSION_CASES = ["none", "upper", "lower"] as const;
const SERIALIZE_POSITIONS = ["prefix", "suffix", "index", "replace"] as const;

const OCCURRENCE_KEYS = {
  all: "rules:summary.occurrence.all",
  first: "rules:summary.occurrence.first",
  last: "rules:summary.occurrence.last",
} as const;

const CASE_MODE_KEYS = {
  capitalize_words: "rules:case.modes.capitalizeWords",
  lower: "rules:case.modes.lower",
  upper: "rules:case.modes.upper",
  invert: "rules:case.modes.invert",
  capitalize_first: "rules:case.modes.capitalizeFirst",
  sentence: "rules:case.modes.sentence",
  none: "rules:case.modes.none",
} as const;

const SERIALIZE_SYSTEM_KEYS = {
  decimal: "rules:summary.serialize.systems.decimal",
  alphabetic: "rules:summary.serialize.systems.alphabetic",
  roman: "rules:summary.serialize.systems.roman",
  music: "rules:summary.serialize.systems.music",
  chinese: "rules:summary.serialize.systems.chinese",
} as const;

const USER_INPUT_POSITION_KEYS = {
  prefix: "rules:summary.userInput.prefix",
  suffix: "rules:summary.userInput.suffix",
  replace: "rules:summary.userInput.replace",
} as const;

function defaultConfig(type: string): Record<string, unknown> {
  return DEFAULT_RULES[type]?.config ?? {};
}

function readString(
  config: Record<string, unknown>,
  key: string,
  fallback: string,
): ReadResult<string> {
  const value = config[key];
  if (value === undefined) return fallback;
  return typeof value === "string" ? value : INVALID;
}

function readBoolean(
  config: Record<string, unknown>,
  key: string,
  fallback: boolean,
): ReadResult<boolean> {
  const value = config[key];
  if (value === undefined) return fallback;
  return typeof value === "boolean" ? value : INVALID;
}

function readInt(
  config: Record<string, unknown>,
  key: string,
  fallback: number,
  min: number,
  max: number,
): ReadResult<number> {
  const value = config[key];
  if (value === undefined) return fallback;
  if (typeof value !== "number" || !Number.isInteger(value) || value < min || value > max) {
    return INVALID;
  }
  return value;
}

function readOptionalInt(
  config: Record<string, unknown>,
  key: string,
  min: number,
  max: number,
): ReadResult<number | null> {
  const value = config[key];
  if (value === undefined || value === null) return null;
  if (typeof value !== "number" || !Number.isInteger(value) || value < min || value > max) {
    return INVALID;
  }
  return value;
}

function readEnum<T extends string>(
  config: Record<string, unknown>,
  key: string,
  fallback: T,
  allowed: readonly T[],
): ReadResult<T> {
  const value = config[key];
  if (value === undefined) return fallback;
  return typeof value === "string" && (allowed as readonly string[]).includes(value)
    ? (value as T)
    : INVALID;
}

function readEnumKey<M extends Record<string, string>>(
  config: Record<string, unknown>,
  key: string,
  fallback: keyof M & string,
  map: M,
): ReadResult<keyof M & string> {
  const value = config[key];
  if (value === undefined) return fallback;
  return typeof value === "string" && Object.prototype.hasOwnProperty.call(map, value)
    ? (value as keyof M & string)
    : INVALID;
}

function formatInlineValue(raw: string, maxChars: number): { value: string; truncated: boolean } {
  let result = "";
  let count = 0;
  let prevCR = false;
  for (const ch of raw) {
    if (ch === "\n" && prevCR) {
      prevCR = false;
      continue;
    }
    prevCR = ch === "\r";
    const normalized = ch === "\r" || ch === "\n" || ch === "\t" ? " " : ch;
    if (count >= maxChars) {
      return { value: `${result}…`, truncated: true };
    }
    result += normalized;
    count += 1;
  }
  return { value: result, truncated: false };
}

function extractFirstNonEmptyLine(
  text: string,
  maxChars: number,
): { value: string; truncated: boolean } | null {
  let start = 0;
  const length = text.length;
  while (start < length) {
    const newlineIndex = text.indexOf("\n", start);
    const rawEnd = newlineIndex === -1 ? length : newlineIndex;
    const end = rawEnd > start && text.charCodeAt(rawEnd - 1) === 13 ? rawEnd - 1 : rawEnd;
    if (end > start) {
      const sliceEnd = Math.min(end, start + (maxChars + 1) * 2);
      return formatInlineValue(text.slice(start, sliceEnd), maxChars);
    }
    if (newlineIndex === -1) break;
    start = newlineIndex + 1;
  }
  return null;
}

function finalizeSummary(
  text: string,
  truncated: boolean,
  status: RuleSummaryStatus,
  maxTotalChars: number,
): RuleSummary {
  const capped = formatInlineValue(text, maxTotalChars);
  return {
    text: capped.value,
    truncated: truncated || capped.truncated,
    status,
  };
}

function withModifiers(
  translate: TFunction,
  action: string,
  modifiers: string[],
): string {
  if (modifiers.length === 0) return action;
  const separator = translate("rules:summary.modifierSeparator");
  return translate("rules:summary.withModifiers", {
    action,
    modifiers: modifiers.join(separator),
  });
}

function extensionModifier(translate: TFunction, ignoreExtension: boolean): string {
  return translate(
    ignoreExtension ? "rules:summary.modifiers.skipExtension" : "rules:summary.modifiers.includeExtension",
  );
}

function invalidSummary(translate: TFunction): RuleSummary {
  return {
    text: translate("rules:summary.invalid"),
    truncated: false,
    status: "invalid",
  };
}

function incompleteSummary(translate: TFunction, key: string): RuleSummary {
  return {
    text: translate(key),
    truncated: false,
    status: "incomplete",
  };
}

function formatPaddingSummary(
  config: Record<string, unknown>,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const defaults = defaultConfig("padding");
  const mode = readEnum(config, "mode", defaults.mode as (typeof PADDING_MODES)[number], PADDING_MODES);
  const length = readInt(config, "length", defaults.length as number, 1, 255);
  const ignoreExtension = readBoolean(config, "ignore_extension", defaults.ignore_extension as boolean);
  if (mode === INVALID || length === INVALID || ignoreExtension === INVALID) {
    return invalidSummary(translate);
  }

  if (mode === "number") {
    const action = translate("rules:summary.padding.number", { length });
    return finalizeSummary(
      withModifiers(translate, action, [extensionModifier(translate, ignoreExtension)]),
      false,
      "ready",
      limits.maxTotalChars,
    );
  }

  const fillCharacter = readString(config, "fill_character", defaults.fill_character as string);
  const side = readEnum(config, "side", defaults.side as (typeof PADDING_SIDES)[number], PADDING_SIDES);
  if (fillCharacter === INVALID || side === INVALID) return invalidSummary(translate);
  if (fillCharacter === "") return incompleteSummary(translate, "rules:summary.padding.missingFillCharacter");

  const formattedChar = formatInlineValue(fillCharacter, limits.maxValueChars);
  const action = translate(
    side === "left" ? "rules:summary.padding.textLeft" : "rules:summary.padding.textRight",
    { fillCharacter: formattedChar.value, length },
  );
  return finalizeSummary(
    withModifiers(translate, action, [extensionModifier(translate, ignoreExtension)]),
    formattedChar.truncated,
    "ready",
    limits.maxTotalChars,
  );
}

function formatTextOperationSummary(
  type: "replace" | "remove",
  config: Record<string, unknown>,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const defaults = defaultConfig(type);
  const search = readString(config, "search", defaults.search as string);
  const occurrence = readEnumKey(
    config,
    "occurrence",
    defaults.occurrence as keyof typeof OCCURRENCE_KEYS,
    OCCURRENCE_KEYS,
  );
  const caseSensitive = readBoolean(config, "case_sensitive", defaults.case_sensitive as boolean);
  const wholeWord = readBoolean(config, "whole_word", defaults.whole_word as boolean);
  const ignoreExtension = readBoolean(config, "ignore_extension", defaults.ignore_extension as boolean);
  const replacement = type === "replace"
    ? readString(config, "replacement", defaults.replacement as string)
    : "";

  if (
    search === INVALID ||
    occurrence === INVALID ||
    caseSensitive === INVALID ||
    wholeWord === INVALID ||
    ignoreExtension === INVALID ||
    replacement === INVALID
  ) {
    return invalidSummary(translate);
  }

  if (search === "") {
    return incompleteSummary(
      translate,
      type === "replace" ? "rules:summary.replace.missingSearch" : "rules:summary.remove.missingSearch",
    );
  }

  const formattedSearch = formatInlineValue(search, limits.maxValueChars);
  const occurrenceLabel = translate(OCCURRENCE_KEYS[occurrence]);
  let truncated = formattedSearch.truncated;
  let action: string;

  if (type === "replace") {
    if (replacement === "") {
      action = translate("rules:summary.replace.withEmpty", {
        occurrence: occurrenceLabel,
        search: formattedSearch.value,
      });
    } else {
      const formattedReplacement = formatInlineValue(replacement, limits.maxValueChars);
      truncated = truncated || formattedReplacement.truncated;
      action = translate("rules:summary.replace.withValue", {
        occurrence: occurrenceLabel,
        search: formattedSearch.value,
        replacement: formattedReplacement.value,
      });
    }
  } else {
    action = translate("rules:summary.remove.action", {
      occurrence: occurrenceLabel,
      search: formattedSearch.value,
    });
  }

  const modifiers = [
    translate(
      caseSensitive ? "rules:summary.modifiers.caseSensitive" : "rules:summary.modifiers.caseInsensitive",
    ),
  ];
  if (wholeWord) modifiers.push(translate("rules:summary.modifiers.wholeWord"));
  modifiers.push(extensionModifier(translate, ignoreExtension));

  return finalizeSummary(
    withModifiers(translate, action, modifiers),
    truncated,
    "ready",
    limits.maxTotalChars,
  );
}

function formatInsertSummary(
  config: Record<string, unknown>,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const defaults = defaultConfig("insert");
  const text = readString(config, "text", defaults.text as string);
  const position = readEnum(
    config,
    "position",
    defaults.position as (typeof INSERT_POSITIONS)[number],
    INSERT_POSITIONS,
  );
  if (text === INVALID || position === INVALID) return invalidSummary(translate);

  let index: ReadResult<number> = 1;
  let fromRight: ReadResult<boolean> = false;
  let anchor: ReadResult<string> = "";

  if (position === "index") {
    index = readInt(config, "index", defaults.index as number, 1, 255);
    fromRight = readBoolean(config, "from_right", defaults.from_right as boolean);
  } else if (position === "before_text" || position === "after_text") {
    anchor = readString(config, "anchor", defaults.anchor as string);
  }

  if (index === INVALID || fromRight === INVALID || anchor === INVALID) {
    return invalidSummary(translate);
  }
  if (text === "") return incompleteSummary(translate, "rules:summary.insert.missingText");

  const formattedText = formatInlineValue(text, limits.maxValueChars);
  let truncated = formattedText.truncated;
  let action: string;

  if (position === "prefix") {
    action = translate("rules:summary.insert.prefix", { text: formattedText.value });
  } else if (position === "suffix") {
    action = translate("rules:summary.insert.suffix", { text: formattedText.value });
  } else if (position === "index") {
    action = translate(
      fromRight ? "rules:summary.insert.indexFromRight" : "rules:summary.insert.index",
      { index, text: formattedText.value },
    );
  } else {
    if (anchor === "") return incompleteSummary(translate, "rules:summary.insert.missingAnchor");
    const formattedAnchor = formatInlineValue(anchor, limits.maxValueChars);
    truncated = truncated || formattedAnchor.truncated;
    action = translate(
      position === "before_text" ? "rules:summary.insert.beforeText" : "rules:summary.insert.afterText",
      { anchor: formattedAnchor.value, text: formattedText.value },
    );
  }

  return finalizeSummary(action, truncated, "ready", limits.maxTotalChars);
}

function formatDeleteSummary(
  config: Record<string, unknown>,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const defaults = defaultConfig("delete");
  const deleteCurrentName = readBoolean(config, "delete_current_name", defaults.delete_current_name as boolean);
  const ignoreExtension = readBoolean(config, "ignore_extension", defaults.ignore_extension as boolean);
  if (deleteCurrentName === INVALID || ignoreExtension === INVALID) return invalidSummary(translate);

  if (deleteCurrentName) {
    const action = translate("rules:summary.delete.currentName");
    return finalizeSummary(
      withModifiers(translate, action, [extensionModifier(translate, ignoreExtension)]),
      false,
      "ready",
      limits.maxTotalChars,
    );
  }

  const fromMode = readEnum(
    config,
    "from_mode",
    defaults.from_mode as (typeof DELETE_FROM_MODES)[number],
    DELETE_FROM_MODES,
  );
  const untilMode = readEnum(
    config,
    "until_mode",
    defaults.until_mode as (typeof DELETE_UNTIL_MODES)[number],
    DELETE_UNTIL_MODES,
  );
  const fromRight = readBoolean(config, "from_right", defaults.from_right as boolean);
  const keepDelimiters = readBoolean(config, "keep_delimiters", defaults.keep_delimiters as boolean);
  if (fromMode === INVALID || untilMode === INVALID || fromRight === INVALID || keepDelimiters === INVALID) {
    return invalidSummary(translate);
  }

  const fromPosition = fromMode === "position"
    ? readInt(config, "from_position", defaults.from_position as number, 1, 255)
    : 1;
  const fromDelimiter = fromMode === "delimiter"
    ? readString(config, "from_delimiter", defaults.from_delimiter as string)
    : "";
  const untilCount = untilMode === "count"
    ? readInt(config, "until_count", defaults.until_count as number, 1, 255)
    : 1;
  const untilDelimiter = untilMode === "delimiter"
    ? readString(config, "until_delimiter", defaults.until_delimiter as string)
    : "";

  if (
    fromPosition === INVALID ||
    fromDelimiter === INVALID ||
    untilCount === INVALID ||
    untilDelimiter === INVALID
  ) {
    return invalidSummary(translate);
  }

  if (fromMode === "delimiter" && fromDelimiter === "") {
    return incompleteSummary(translate, "rules:summary.delete.missingFromDelimiter");
  }
  if (untilMode === "delimiter" && untilDelimiter === "") {
    return incompleteSummary(translate, "rules:summary.delete.missingUntilDelimiter");
  }

  let fromLabel: string;
  let truncated = false;

  if (fromMode === "position") {
    fromLabel = translate("rules:summary.delete.fromPosition", { position: fromPosition });
  } else {
    const formattedFrom = formatInlineValue(fromDelimiter, limits.maxValueChars);
    truncated = formattedFrom.truncated;
    fromLabel = translate("rules:summary.delete.fromDelimiter", { delimiter: formattedFrom.value });
  }

  let action: string;
  if (untilMode === "count") {
    action = translate("rules:summary.delete.count", { from: fromLabel, untilCount });
  } else if (untilMode === "end") {
    action = translate("rules:summary.delete.until", {
      from: fromLabel,
      until: translate("rules:summary.delete.untilEnd"),
    });
  } else {
    const formattedUntil = formatInlineValue(untilDelimiter, limits.maxValueChars);
    truncated = truncated || formattedUntil.truncated;
    action = translate("rules:summary.delete.until", {
      from: fromLabel,
      until: translate("rules:summary.delete.untilDelimiter", { delimiter: formattedUntil.value }),
    });
  }

  const modifiers: string[] = [];
  if (fromRight) modifiers.push(translate("rules:summary.modifiers.fromRight"));
  if (keepDelimiters) modifiers.push(translate("rules:summary.modifiers.keepDelimiters"));
  modifiers.push(extensionModifier(translate, ignoreExtension));

  return finalizeSummary(
    withModifiers(translate, action, modifiers),
    truncated,
    "ready",
    limits.maxTotalChars,
  );
}

function formatCaseSummary(
  config: Record<string, unknown>,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const defaults = defaultConfig("case");
  const mode = readEnumKey(
    config,
    "mode",
    defaults.mode as keyof typeof CASE_MODE_KEYS,
    CASE_MODE_KEYS,
  );
  const fragments = readString(config, "fragments", defaults.fragments as string);
  const preserveCase = readBoolean(config, "preserve_case", defaults.preserve_case as boolean);
  const ignoreExtension = readBoolean(config, "ignore_extension", defaults.ignore_extension as boolean);
  const extensionCase = readEnum(
    config,
    "extension_case",
    defaults.extension_case as (typeof EXTENSION_CASES)[number],
    EXTENSION_CASES,
  );
  if (
    mode === INVALID ||
    fragments === INVALID ||
    preserveCase === INVALID ||
    ignoreExtension === INVALID ||
    extensionCase === INVALID
  ) {
    return invalidSummary(translate);
  }

  const action = translate(CASE_MODE_KEYS[mode]);
  const canPreserveCase = mode === "capitalize_words" || mode === "capitalize_first" || mode === "sentence";
  const modifiers: string[] = [];
  let truncated = false;

  if (preserveCase && canPreserveCase) {
    modifiers.push(translate("rules:summary.modifiers.preserveCase"));
  }
  if (fragments !== "") {
    const formattedFragments = formatInlineValue(fragments, limits.maxValueChars);
    truncated = formattedFragments.truncated;
    modifiers.push(translate("rules:summary.modifiers.fixedWords", { fragments: formattedFragments.value }));
  }

  if (extensionCase === "upper") {
    modifiers.push(translate("rules:summary.modifiers.extensionUpper"));
  } else if (extensionCase === "lower") {
    modifiers.push(translate("rules:summary.modifiers.extensionLower"));
  } else {
    modifiers.push(extensionModifier(translate, ignoreExtension));
  }

  return finalizeSummary(
    withModifiers(translate, action, modifiers),
    truncated,
    "ready",
    limits.maxTotalChars,
  );
}

function formatSerializeSummary(
  config: Record<string, unknown>,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const defaults = defaultConfig("serialize");
  const system = readEnumKey(
    config,
    "numbering_system",
    defaults.numbering_system as keyof typeof SERIALIZE_SYSTEM_KEYS,
    SERIALIZE_SYSTEM_KEYS,
  );
  if (system === INVALID) return invalidSummary(translate);

  const range = SERIALIZE_SYSTEM_RANGES[system];
  const start = readInt(config, "start", defaults.start as number, range.min, range.max);
  const repeat = readInt(config, "repeat", defaults.repeat as number, 1, MAX_SEQUENCE_INPUT);
  const step = readInt(config, "step", defaults.step as number, -MAX_SEQUENCE_INPUT, MAX_SEQUENCE_INPUT);
  const resetEvery = readOptionalInt(config, "reset_every", 1, MAX_SEQUENCE_INPUT);
  const padLength = system === "decimal" ? readOptionalInt(config, "pad_length", 1, 255) : null;
  const position = readEnum(
    config,
    "position",
    defaults.position as (typeof SERIALIZE_POSITIONS)[number],
    SERIALIZE_POSITIONS,
  );
  const ignoreExtension = readBoolean(config, "ignore_extension", defaults.ignore_extension as boolean);

  if (
    start === INVALID ||
    repeat === INVALID ||
    step === INVALID ||
    resetEvery === INVALID ||
    padLength === INVALID ||
    position === INVALID ||
    ignoreExtension === INVALID
  ) {
    return invalidSummary(translate);
  }

  let index: ReadResult<number> = 1;
  let fromRight: ReadResult<boolean> = false;
  if (position === "index") {
    index = readInt(config, "index", defaults.index as number, 1, 255);
    fromRight = readBoolean(config, "from_right", defaults.from_right as boolean);
    if (index === INVALID || fromRight === INVALID) return invalidSummary(translate);
  }

  const systemLabel = translate(SERIALIZE_SYSTEM_KEYS[system]);
  let action: string;
  if (position === "prefix") {
    action = translate("rules:summary.serialize.prefix", { system: systemLabel, start, step });
  } else if (position === "suffix") {
    action = translate("rules:summary.serialize.suffix", { system: systemLabel, start, step });
  } else if (position === "index") {
    action = translate("rules:summary.serialize.index", { index, system: systemLabel, start, step });
  } else {
    action = translate("rules:summary.serialize.replace", { system: systemLabel, start, step });
  }

  const modifiers: string[] = [];
  if (repeat > 1) modifiers.push(translate("rules:summary.modifiers.repeat", { count: repeat }));
  if (resetEvery !== null) modifiers.push(translate("rules:summary.modifiers.resetEvery", { count: resetEvery }));
  if (padLength !== null) modifiers.push(translate("rules:summary.modifiers.padLength", { length: padLength }));
  if (fromRight) modifiers.push(translate("rules:summary.modifiers.fromRight"));
  modifiers.push(extensionModifier(translate, ignoreExtension));

  return finalizeSummary(
    withModifiers(translate, action, modifiers),
    false,
    "ready",
    limits.maxTotalChars,
  );
}

function formatUserInputSummary(
  config: Record<string, unknown>,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const defaults = defaultConfig("user_input");
  const text = readString(config, "text", defaults.text as string);
  const position = readEnumKey(
    config,
    "position",
    defaults.position as keyof typeof USER_INPUT_POSITION_KEYS,
    USER_INPUT_POSITION_KEYS,
  );
  const ignoreExtension = readBoolean(config, "ignore_extension", defaults.ignore_extension as boolean);
  if (text === INVALID || position === INVALID || ignoreExtension === INVALID) {
    return invalidSummary(translate);
  }

  const firstLine = extractFirstNonEmptyLine(text, limits.maxValueChars);
  if (firstLine === null) {
    return incompleteSummary(translate, "rules:summary.userInput.empty");
  }

  const action = translate(USER_INPUT_POSITION_KEYS[position], { value: firstLine.value });
  return finalizeSummary(
    withModifiers(translate, action, [extensionModifier(translate, ignoreExtension)]),
    firstLine.truncated,
    "ready",
    limits.maxTotalChars,
  );
}

function formatUnknownRuleSummary(
  type: string,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  if (/^[A-Za-z0-9_-]+$/.test(type)) {
    const description = translate(`rules:types.${type}.description`, { defaultValue: "" });
    if (description) {
      return finalizeSummary(description, false, "ready", limits.maxTotalChars);
    }
  }
  return {
    text: translate("rules:summary.unsupported"),
    truncated: false,
    status: "unsupported",
  };
}

function buildRuleSummary(
  rule: RuleSpec,
  translate: TFunction,
  limits: SummaryLimits,
): RuleSummary {
  const config = isPlainObject(rule.config) ? rule.config : null;
  switch (rule.type) {
    case "padding":
      return config ? formatPaddingSummary(config, translate, limits) : invalidSummary(translate);
    case "replace":
      return config ? formatTextOperationSummary("replace", config, translate, limits) : invalidSummary(translate);
    case "remove":
      return config ? formatTextOperationSummary("remove", config, translate, limits) : invalidSummary(translate);
    case "insert":
      return config ? formatInsertSummary(config, translate, limits) : invalidSummary(translate);
    case "delete":
      return config ? formatDeleteSummary(config, translate, limits) : invalidSummary(translate);
    case "case":
      return config ? formatCaseSummary(config, translate, limits) : invalidSummary(translate);
    case "serialize":
      return config ? formatSerializeSummary(config, translate, limits) : invalidSummary(translate);
    case "user_input":
      return config ? formatUserInputSummary(config, translate, limits) : invalidSummary(translate);
    default:
      return formatUnknownRuleSummary(rule.type, translate, limits);
  }
}

export function formatRuleSummary(rule: RuleSpec, t: TFunction): RuleSummary {
  return buildRuleSummary(rule, t, CARD_LIMITS);
}

export function formatRuleSummaryTooltip(rule: RuleSpec, t: TFunction): string {
  return buildRuleSummary(rule, t, TOOLTIP_LIMITS).text;
}
