import { useState } from "react";
import { useTranslation } from "react-i18next";
import AddRoundedIcon from "@mui/icons-material/AddRounded";
import RemoveRoundedIcon from "@mui/icons-material/RemoveRounded";
import Box from "@mui/material/Box";
import IconButton from "@mui/material/IconButton";
import { useTheme } from "@mui/material/styles";
import { focusOutline } from "../theme";

const fieldBorder = "1px solid var(--app-input-border)";

interface NumberFieldProps {
  id?: string;
  label: string;
  value: number;
  min: number;
  max: number;
  disabled?: boolean;
  onChange: (value: number) => void;
}

export function NumberField({ id, label, value, min, max, disabled = false, onChange }: NumberFieldProps) {
  const { t } = useTranslation();
  const { palette, shape } = useTheme();
  const [draft, setDraft] = useState<{ text: string; value: number } | null>(null);
  const text = draft?.value === value ? draft.text : String(value);
  const updateValue = (nextValue: number) => {
    const next = Math.min(max, Math.max(min, Math.trunc(nextValue)));
    setDraft(null);
    if (next !== value) onChange(next);
  };
  const commitInput = () => {
    const parsed = Number(text);
    // 输入中允许清空或暂时越界；调用方始终只接收范围内的整数。
    updateValue(text.trim() && Number.isFinite(parsed) ? parsed : value);
  };

  return (
    <Box
      role="group"
      aria-label={label}
      sx={{
        display: "grid",
        gridTemplateColumns: "36px minmax(0, 1fr) 36px",
        alignItems: "stretch",
        minHeight: 38,
        overflow: "hidden",
        borderRadius: 1,
        bgcolor: "action.hover",
        "& input:focus-visible": focusOutline(palette.primary.main),
        "& .MuiIconButton-root": {
          border: fieldBorder,
          borderRadius: 0,
          color: "text.primary",
        },
        "& .MuiIconButton-root:first-of-type": {
          borderInlineEndColor: palette.divider,
          borderStartStartRadius: shape.borderRadius,
          borderEndStartRadius: shape.borderRadius,
        },
        "& .MuiIconButton-root:last-of-type": {
          borderInlineStartColor: palette.divider,
          borderStartEndRadius: shape.borderRadius,
          borderEndEndRadius: shape.borderRadius,
        },
        "& .MuiIconButton-root.Mui-focusVisible": {
          borderColor: "primary.main",
          boxShadow: `inset 0 0 0 1px ${palette.primary.main}`,
        },
        "& input": {
          boxSizing: "border-box",
          width: "100%",
          minWidth: 0,
          px: 0.5,
          py: 0.75,
          border: 0,
          borderBlock: fieldBorder,
          color: "text.primary",
          bgcolor: "var(--app-surface-muted)",
          font: "inherit",
          fontSize: 13,
          fontWeight: 600,
          textAlign: "center",
          outline: "none",
          appearance: "textfield",
        },
        "& input::-webkit-inner-spin-button, & input::-webkit-outer-spin-button": {
          m: 0,
          appearance: "none",
        },
        "& input:disabled": {
          color: "text.disabled",
          WebkitTextFillColor: "currentColor",
          opacity: 1,
        },
      }}
    >
      <IconButton
        type="button"
        size="small"
        disableFocusRipple
        disabled={disabled || value <= min}
        onClick={() => updateValue(value - 1)}
        aria-label={t("common:numberField.decrease", { label })}
      >
        <RemoveRoundedIcon fontSize="small" />
      </IconButton>
      <input
        id={id}
        type="number"
        min={min}
        max={max}
        step={1}
        inputMode="numeric"
        disabled={disabled}
        value={text}
        onChange={(event) => {
          const nextText = event.target.value;
          const parsed = Number(nextText);
          const valid = nextText.trim() !== "" && Number.isInteger(parsed) && parsed >= min && parsed <= max;
          setDraft({ text: nextText, value: valid ? parsed : value });
          if (valid && parsed !== value) onChange(parsed);
        }}
        onBlur={commitInput}
        onKeyDown={(event) => {
          if (event.key === "Enter") {
            event.preventDefault();
            event.currentTarget.blur();
          }
        }}
        aria-label={label}
      />
      <IconButton
        type="button"
        size="small"
        disableFocusRipple
        disabled={disabled || value >= max}
        onClick={() => updateValue(value + 1)}
        aria-label={t("common:numberField.increase", { label })}
      >
        <AddRoundedIcon fontSize="small" />
      </IconButton>
    </Box>
  );
}
