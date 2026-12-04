import { useId } from "react";
import { FormControl, FormControlLabel, FormLabel, Radio, RadioGroup } from "@mui/material";
import { FilterPopover } from "./FilterPopover";

interface RadioFilterMenuProps<T extends string> {
  label: string;
  disabled?: boolean;
  options: ReadonlyArray<{ value: T; label: string }>;
  selected: T;
  onChange: (selected: T) => void;
}

export function RadioFilterMenu<T extends string>({
  label, options, selected, onChange, disabled = false,
}: RadioFilterMenuProps<T>) {
  const id = useId();
  return (
    <FilterPopover id={id} label={label} active={selected !== "all"} disabled={disabled}
      paperSx={{ display: "flex", flexDirection: "column", pb: "6px" }}>
      <FormControl disabled={disabled}>
        <FormLabel id={`${id}-label`} sx={{ fontSize: 12, fontWeight: 700 }}>{label}</FormLabel>
        <RadioGroup aria-labelledby={`${id}-label`} name={`${id}-status`} value={selected}
          sx={{ mr: "-16px" }}
          onChange={(event) => onChange(event.target.value as T)}>
          {options.map((option) => <FormControlLabel key={option.value} value={option.value}
            control={<Radio size="small" sx={{ py: "6px" }} />} label={option.label}
            sx={{ "& .MuiFormControlLabel-label": { fontSize: 13 } }} />)}
        </RadioGroup>
      </FormControl>
    </FilterPopover>
  );
}
