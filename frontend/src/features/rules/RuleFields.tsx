import { useTranslation } from "react-i18next";
import { useId, type ComponentProps, type ReactNode, type RefObject } from "react";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Checkbox from "@mui/material/Checkbox";
import FormControlLabel from "@mui/material/FormControlLabel";
import MenuItem from "@mui/material/MenuItem";
import Switch from "@mui/material/Switch";
import TextField from "@mui/material/TextField";

import { NumberField } from "../../components/NumberField";
import type { RuleSpec } from "../../types";
import { MAX_SEQUENCE_INPUT, SERIALIZE_SYSTEM_RANGES } from "./ruleDefaults";
import { UserInputFields } from "./UserInputFields";

const ruleFieldsSx = {
  "& .MuiInputBase-root": { height: 38, fontSize: 13 },
} as const;

interface RuleFieldsProps {
  rule: RuleSpec;
  onChange: (values: Record<string, unknown>) => void;
}

function valueAsString(rule: RuleSpec, key: string, fallback: string): string {
  return String(rule.config[key] ?? fallback);
}

interface SelectFieldProps {
  label: string;
  value: string;
  disabled?: boolean;
  helperText?: string;
  onChange: (value: string) => void;
  children: ReactNode;
}

function SelectField({ label, value, disabled, helperText, onChange, children }: SelectFieldProps) {
  const labelId = useId();
  return (
    <Box sx={{ display: "grid", gap: "6px", minWidth: 0 }}>
      <Box
        component="span"
        id={labelId}
        sx={{ color: "var(--app-text-muted)", fontSize: 12, fontWeight: 500 }}
      >
        {label}
      </Box>
      <TextField
        select
        fullWidth
        size="small"
        value={value}
        disabled={disabled}
        helperText={helperText}
        onChange={(event) => onChange(event.target.value)}
        slotProps={{ select: { labelId } }}
      >
        {children}
      </TextField>
    </Box>
  );
}

interface TextInputFieldProps {
  label: string;
  value: string;
  maxLength?: number;
  helperText?: string;
  sx?: ComponentProps<typeof Box>["sx"];
  onChange: (value: string) => void;
}

function TextInputField({ label, value, maxLength, helperText, sx, onChange }: TextInputFieldProps) {
  const id = useId();
  return (
    <Box sx={[{ display: "grid", gap: "6px", minWidth: 0 }, ...(Array.isArray(sx) ? sx : sx ? [sx] : [])]}>
      <label htmlFor={id}>{label}</label>
      <TextField
        id={id}
        fullWidth
        hiddenLabel
        size="small"
        value={value}
        helperText={helperText}
        onChange={(event) => onChange(event.target.value)}
        slotProps={maxLength !== undefined ? { htmlInput: { maxLength } } : undefined}
      />
    </Box>
  );
}

function LabeledNumberField(props: Omit<ComponentProps<typeof NumberField>, "id">) {
  const id = useId();
  return (
    <Box sx={{ display: "grid", gap: "6px", minWidth: 0 }}>
      <label htmlFor={id}>{props.label}</label>
      <NumberField id={id} {...props} />
    </Box>
  );
}

function PaddingFields({ rule, onChange }: RuleFieldsProps) {
  const { t } = useTranslation();
  const mode = valueAsString(rule, "mode", "number");

  return (
    <>
      <Box className="rule-fields" sx={ruleFieldsSx}>
        <SelectField
          label={t("rules:fields.paddingMode")}
          value={mode}
          onChange={(value) => onChange({ mode: value })}
        >
          <MenuItem value="number">{t("rules:fields.numberPadding")}</MenuItem>
          <MenuItem value="text">{t("rules:fields.textPadding")}</MenuItem>
        </SelectField>
        <LabeledNumberField
          label={t("rules:fields.length")}
          min={1}
          max={255}
          value={Number(rule.config.length ?? 3)}
          onChange={(length) => onChange({ length })}
        />
        {mode === "text" && (
          <>
            <TextInputField
              label={t("rules:fields.fillCharacter")}
              value={valueAsString(rule, "fill_character", "")}
              maxLength={1}
              onChange={(fill_character) => onChange({ fill_character })}
            />
            <SelectField
              label={t("rules:fields.side")}
              value={valueAsString(rule, "side", "left")}
              onChange={(value) => onChange({ side: value })}
            >
              <MenuItem value="left">{t("rules:fields.left")}</MenuItem>
              <MenuItem value="right">{t("rules:fields.right")}</MenuItem>
            </SelectField>
          </>
        )}
      </Box>
      <div className="rule-options">
        <label className="option-toggle">
          <Checkbox
            size="small"
            checked={Boolean(rule.config.ignore_extension ?? true)}
            onChange={(event) => onChange({ ignore_extension: event.target.checked })}
            slotProps={{ input: { "aria-label": t("rules:fields.ignoreExtension") } }}
          />
          {t("rules:fields.ignoreExtension")}
        </label>
      </div>
    </>
  );
}

function TextOperationFields({ rule, onChange }: RuleFieldsProps) {
  const { t } = useTranslation();
  const isReplace = rule.type === "replace";

  return (
    <>
      <Box className="rule-fields" sx={ruleFieldsSx}>
        <TextInputField
          label={isReplace ? t("rules:fields.search") : t("rules:fields.removeText")}
          value={valueAsString(rule, "search", "")}
          onChange={(search) => onChange({ search })}
        />
        {isReplace && (
          <TextInputField
            label={t("rules:fields.replacement")}
            value={valueAsString(rule, "replacement", "")}
            onChange={(replacement) => onChange({ replacement })}
          />
        )}
        <SelectField
          label={t("rules:fields.occurrence")}
          value={valueAsString(rule, "occurrence", "all")}
          onChange={(value) => onChange({ occurrence: value })}
        >
          <MenuItem value="all">{t("rules:fields.all")}</MenuItem>
          <MenuItem value="first">{t("rules:fields.first")}</MenuItem>
          <MenuItem value="last">{t("rules:fields.last")}</MenuItem>
        </SelectField>
      </Box>
      <div className="rule-options">
        <label className="option-toggle">
          <Checkbox
            size="small"
            checked={Boolean(rule.config.case_sensitive ?? true)}
            onChange={(event) => onChange({ case_sensitive: event.target.checked })}
            slotProps={{ input: { "aria-label": t("rules:fields.caseSensitive") } }}
          />
          {t("rules:fields.caseSensitive")}
        </label>
        <label className="option-toggle">
          <Checkbox
            size="small"
            checked={Boolean(rule.config.whole_word ?? false)}
            onChange={(event) => onChange({ whole_word: event.target.checked })}
            slotProps={{ input: { "aria-label": t("rules:fields.wholeWord") } }}
          />
          {t("rules:fields.wholeWord")}
        </label>
        <label className="option-toggle">
          <Checkbox
            size="small"
            checked={Boolean(rule.config.ignore_extension ?? true)}
            onChange={(event) => onChange({ ignore_extension: event.target.checked })}
            slotProps={{ input: { "aria-label": t("rules:fields.ignoreExtension") } }}
          />
          {t("rules:fields.ignoreExtension")}
        </label>
      </div>
    </>
  );
}

function InsertFields({ rule, onChange }: RuleFieldsProps) {
  const { t } = useTranslation();
  const position = valueAsString(rule, "position", "prefix");
  const usesIndex = position === "index";
  const usesAnchor = position === "before_text" || position === "after_text";

  return (
    <>
      <Box className="rule-fields" sx={ruleFieldsSx}>
        <TextInputField
          label={t("rules:fields.insertText")}
          value={valueAsString(rule, "text", "")}
          onChange={(text) => onChange({ text })}
        />
        <SelectField
          label={t("rules:fields.position")}
          value={position}
          onChange={(value) => onChange({ position: value })}
        >
          <MenuItem value="prefix">{t("rules:fields.prefix")}</MenuItem>
          <MenuItem value="suffix">{t("rules:fields.suffix")}</MenuItem>
          <MenuItem value="index">{t("rules:fields.indexPosition")}</MenuItem>
          <MenuItem value="before_text">{t("rules:fields.beforeText")}</MenuItem>
          <MenuItem value="after_text">{t("rules:fields.afterText")}</MenuItem>
        </SelectField>
        {usesIndex && (
          <LabeledNumberField
            label={t("rules:fields.index")}
            min={1}
            max={255}
            value={Number(rule.config.index ?? 1)}
            onChange={(index) => onChange({ index })}
          />
        )}
        {usesAnchor && (
          <TextInputField
            label={t("rules:fields.anchor")}
            value={valueAsString(rule, "anchor", "")}
            onChange={(anchor) => onChange({ anchor })}
          />
        )}
      </Box>
      {usesIndex && (
        <div className="rule-options">
          <label className="option-toggle">
            <Checkbox
              size="small"
              checked={Boolean(rule.config.from_right ?? false)}
              onChange={(event) => onChange({ from_right: event.target.checked })}
              slotProps={{ input: { "aria-label": t("rules:fields.fromRight") } }}
            />
            {t("rules:fields.fromRight")}
          </label>
        </div>
      )}
    </>
  );
}

const deleteBoundaries = [
  {
    modeKey: "from_mode",
    label: "rules:delete.from",
    numericMode: "position",
    numericLabel: "rules:fields.index",
    numberKey: "from_position",
    delimiterLabel: "rules:delete.fromDelimiter",
    delimiterKey: "from_delimiter",
    options: { position: "rules:fields.indexPosition", delimiter: "rules:delete.delimiter" },
  },
  {
    modeKey: "until_mode",
    label: "rules:delete.until",
    numericMode: "count",
    numericLabel: "rules:delete.count",
    numberKey: "until_count",
    delimiterLabel: "rules:delete.untilDelimiter",
    delimiterKey: "until_delimiter",
    options: { count: "rules:delete.count", delimiter: "rules:delete.delimiter", end: "rules:delete.end" },
  },
] as const;

function DeleteFields({ rule, onChange }: RuleFieldsProps) {
  const { t } = useTranslation();
  const deleteCurrentName = Boolean(rule.config.delete_current_name ?? false);
  const options = [
    { key: "delete_current_name", label: "rules:delete.currentName", defaultValue: false, disabled: false },
    { key: "ignore_extension", label: "rules:fields.ignoreExtension", defaultValue: true, disabled: false },
    { key: "from_right", label: "rules:delete.fromRight", defaultValue: false, disabled: deleteCurrentName },
    { key: "keep_delimiters", label: "rules:delete.keepDelimiters", defaultValue: false, disabled: deleteCurrentName },
  ] as const;

  return (
    <>
      <Box sx={{ display: "grid", gap: 1.5 }}>
        {deleteBoundaries.map((boundary) => {
          const mode = valueAsString(rule, boundary.modeKey, boundary.numericMode);
          return (
            <Box key={boundary.modeKey} className="rule-fields" sx={ruleFieldsSx}>
              <SelectField
                label={t(boundary.label)}
                value={mode}
                disabled={deleteCurrentName}
                onChange={(value) => onChange({ [boundary.modeKey]: value })}
              >
                {Object.entries(boundary.options).map(([value, label]) => (
                  <MenuItem key={value} value={value}>{t(label)}</MenuItem>
                ))}
              </SelectField>
              {mode === boundary.numericMode && (
                <Box sx={{ alignSelf: "end", minWidth: 0 }}>
                  <NumberField
                    label={t(boundary.numericLabel)}
                    value={Number(rule.config[boundary.numberKey] ?? 1)}
                    min={1}
                    max={255}
                    disabled={deleteCurrentName}
                    onChange={(value) => onChange({ [boundary.numberKey]: value })}
                  />
                </Box>
              )}
              {mode === "delimiter" && (
                <TextField
                  fullWidth
                  size="small"
                  sx={{ alignSelf: "end" }}
                  value={valueAsString(rule, boundary.delimiterKey, "")}
                  disabled={deleteCurrentName}
                  onChange={(event) => onChange({ [boundary.delimiterKey]: event.target.value })}
                  slotProps={{ htmlInput: { "aria-label": t(boundary.delimiterLabel) } }}
                />
              )}
            </Box>
          );
        })}
      </Box>
      <div className="rule-options">
        {options.map(({ key, label, defaultValue, disabled }) => (
          <FormControlLabel
            key={key}
            className="option-toggle"
            sx={{ m: 0, "&.Mui-disabled": { color: "text.disabled" } }}
            label={t(label)}
            disableTypography
            disabled={disabled}
            control={
              <Checkbox
                size="small"
                checked={Boolean(rule.config[key] ?? defaultValue)}
                onChange={(event) => onChange({ [key]: event.target.checked })}
              />
            }
          />
        ))}
      </div>
    </>
  );
}

const caseModes = {
  capitalize_words: "rules:case.modes.capitalizeWords",
  lower: "rules:case.modes.lower",
  upper: "rules:case.modes.upper",
  invert: "rules:case.modes.invert",
  capitalize_first: "rules:case.modes.capitalizeFirst",
  sentence: "rules:case.modes.sentence",
  none: "rules:case.modes.none",
} as const;

function CaseFields({ rule, onChange }: RuleFieldsProps) {
  const { t } = useTranslation();
  const mode = valueAsString(rule, "mode", "capitalize_words");
  const canPreserveCase = mode === "capitalize_words" || mode === "capitalize_first" || mode === "sentence";

  return (
    <>
      <Box className="rule-fields" sx={ruleFieldsSx}>
        <SelectField
          label={t("rules:case.mode")}
          value={mode}
          onChange={(value) => onChange({ mode: value })}
        >
          {Object.entries(caseModes).map(([value, label]) => (
            <MenuItem key={value} value={value}>{t(label)}</MenuItem>
          ))}
        </SelectField>
        <SelectField
          label={t("rules:case.extensionCase")}
          value={valueAsString(rule, "extension_case", "none")}
          onChange={(value) => onChange({ extension_case: value })}
        >
          <MenuItem value="none">{t("rules:case.followSettings")}</MenuItem>
          <MenuItem value="upper">{t("rules:case.forceUpper")}</MenuItem>
          <MenuItem value="lower">{t("rules:case.forceLower")}</MenuItem>
        </SelectField>
        <TextInputField
          label={t("rules:case.fragments")}
          value={valueAsString(rule, "fragments", "")}
          helperText={t("rules:case.fragmentsHint")}
          sx={{ gridColumn: "1 / -1" }}
          onChange={(fragments) => onChange({ fragments })}
        />
      </Box>
      <div className="rule-options">
        <FormControlLabel
          className="option-toggle"
          sx={{ m: 0, "&.Mui-disabled": { color: "text.disabled" } }}
          label={t("rules:case.preserveCase")}
          disableTypography
          disabled={!canPreserveCase}
          control={
            <Checkbox size="small" checked={Boolean(rule.config.preserve_case ?? false)}
              onChange={(event) => onChange({ preserve_case: event.target.checked })} />
          }
        />
        <label className="option-toggle">
          <Checkbox size="small" checked={Boolean(rule.config.ignore_extension ?? true)}
            onChange={(event) => onChange({ ignore_extension: event.target.checked })} />
          {t("rules:fields.ignoreExtension")}
        </label>
      </div>
    </>
  );
}

const numberingSystems = {
  decimal: { labelKey: "rules:serialize.systems.decimal", ...SERIALIZE_SYSTEM_RANGES.decimal },
  alphabetic: { labelKey: "rules:serialize.systems.alphabetic", ...SERIALIZE_SYSTEM_RANGES.alphabetic },
  roman: { labelKey: "rules:serialize.systems.roman", ...SERIALIZE_SYSTEM_RANGES.roman },
  music: { labelKey: "rules:serialize.systems.music", ...SERIALIZE_SYSTEM_RANGES.music },
  chinese: { labelKey: "rules:serialize.systems.chinese", ...SERIALIZE_SYSTEM_RANGES.chinese },
} as const;

const serializePositions = {
  prefix: "rules:fields.prefix",
  suffix: "rules:fields.suffix",
  index: "rules:fields.indexPosition",
  replace: "rules:serialize.replaceName",
} as const;

function SerializeFields({ rule, onChange }: RuleFieldsProps) {
  const { t } = useTranslation();
  const system = (rule.config.numbering_system ?? "decimal") as keyof typeof numberingSystems;
  const { min, max } = numberingSystems[system];
  const showRange = system !== "decimal" && system !== "alphabetic";
  const start = Number(rule.config.start ?? 1);
  const position = valueAsString(rule, "position", "prefix");
  const numberFields = [
    { key: "start", label: t("rules:serialize.start"), min, max, value: start },
    { key: "repeat", label: t("rules:serialize.repeat"), min: 1, max: MAX_SEQUENCE_INPUT, value: Number(rule.config.repeat ?? 1) },
    { key: "step", label: t("rules:serialize.step"), min: -MAX_SEQUENCE_INPUT, max: MAX_SEQUENCE_INPUT, value: Number(rule.config.step ?? 1) },
  ];
  const optionalFields = [
    {
      key: "reset_every", toggle: t("rules:serialize.reset"), label: t("rules:serialize.resetEvery"),
      initial: 10, max: MAX_SEQUENCE_INPUT, available: true,
    },
    {
      key: "pad_length", toggle: t("rules:serialize.pad"), label: t("rules:serialize.padLength"),
      initial: 3, max: 255, available: system === "decimal",
    },
  ];

  function changeSystem(nextSystem: keyof typeof numberingSystems) {
    const next = numberingSystems[nextSystem];
    onChange({
      numbering_system: nextSystem,
      start: Math.min(next.max, Math.max(next.min, start)),
      ...(nextSystem !== "decimal" && { pad_length: null }),
    });
  }

  return (
    <Box sx={{ display: "grid", gap: "12px" }}>
      <Box className="rule-fields" sx={ruleFieldsSx}>
        <SelectField
          label={t("rules:serialize.numberingSystem")}
          value={system}
          helperText={showRange ? t("rules:serialize.range", { min, max }) : undefined}
          onChange={(value) => changeSystem(value as keyof typeof numberingSystems)}
        >
          {Object.entries(numberingSystems).map(([value, { labelKey }]) => (
            <MenuItem key={value} value={value}>{t(labelKey)}</MenuItem>
          ))}
        </SelectField>
      </Box>
      <Box className="rule-fields" sx={ruleFieldsSx}>
        {numberFields.map(({ key, ...field }) => (
          <LabeledNumberField key={key} {...field} onChange={(value) => onChange({ [key]: value })} />
        ))}
      </Box>
      <Box className="rule-fields" sx={{ "& .MuiFormControlLabel-root": { display: "inline-flex", m: 0, gap: 0.5 } }}>
        {optionalFields.filter((field) => field.available).map(({ key, toggle, label, initial, max }) => {
          const value = rule.config[key] as number | null | undefined;
          return (
            <Box key={key}>
              <FormControlLabel
                label={toggle}
                slotProps={{ typography: { variant: "caption", sx: { fontWeight: 500 } } }}
                control={
                  <Switch
                    size="small"
                    checked={value != null}
                    onChange={(event) => onChange({ [key]: event.target.checked ? initial : null })}
                  />
                }
              />
              {value != null && <NumberField label={label} min={1} max={max} value={value}
                onChange={(next) => onChange({ [key]: next })} />}
            </Box>
          );
        })}
      </Box>
      <Box className="rule-fields" sx={ruleFieldsSx}>
        <SelectField
          label={t("rules:fields.position")}
          value={position}
          onChange={(value) => onChange({ position: value })}
        >
          {Object.entries(serializePositions).map(([value, labelKey]) => (
            <MenuItem key={value} value={value}>{t(labelKey)}</MenuItem>
          ))}
        </SelectField>
        {position === "index" && (
          <LabeledNumberField label={t("rules:fields.index")} min={1} max={255}
            value={Number(rule.config.index ?? 1)} onChange={(index) => onChange({ index })} />
        )}
      </Box>
      <Box className="rule-options" sx={{ mt: 0 }}>
        {position === "index" && (
          <label className="option-toggle">
            <Checkbox size="small" checked={Boolean(rule.config.from_right ?? false)}
              onChange={(event) => onChange({ from_right: event.target.checked })} />
            {t("rules:fields.fromRight")}
          </label>
        )}
        <label className="option-toggle">
          <Checkbox size="small" checked={Boolean(rule.config.ignore_extension ?? true)}
            onChange={(event) => onChange({ ignore_extension: event.target.checked })} />
          {t("rules:fields.ignoreExtension")}
        </label>
      </Box>
    </Box>
  );
}

export function RuleFields(props: RuleFieldsProps & { editorPanelRef: RefObject<HTMLElement> }) {
  const { t } = useTranslation();
  if (props.rule.type === "padding") return <PaddingFields {...props} />;
  if (props.rule.type === "replace" || props.rule.type === "remove") {
    return <TextOperationFields {...props} />;
  }
  if (props.rule.type === "insert") return <InsertFields {...props} />;
  if (props.rule.type === "delete") return <DeleteFields {...props} />;
  if (props.rule.type === "case") return <CaseFields {...props} />;
  if (props.rule.type === "serialize") return <SerializeFields {...props} />;
  if (props.rule.type === "user_input") return <UserInputFields {...props} />;
  return <Alert severity="error">{t("rules:unsupported", { type: props.rule.type })}</Alert>;
}
