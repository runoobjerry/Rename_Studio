import { useState, type ReactNode } from "react";
import { Button, Popover, Tooltip } from "@mui/material";
import type { SxProps, Theme } from "@mui/material/styles";
import FilterList from "@mui/icons-material/FilterList";
import FilterListOff from "@mui/icons-material/FilterListOff";
import { useTranslation } from "react-i18next";

interface FilterPopoverProps {
  id: string;
  label: string;
  active: boolean;
  disabled: boolean;
  paperSx: SxProps<Theme>;
  children: ReactNode;
}

const paperStyle = { mt: 0.5, p: 1.5, border: 1, borderColor: "divider", backgroundImage: "none" } as const;

export function FilterPopover({ id, label, active, disabled, paperSx, children }: FilterPopoverProps) {
  const { t } = useTranslation();
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const buttonId = `${id}-button`;
  const panelId = `${id}-panel`;
  const open = Boolean(anchor);

  return (
    <>
      <Tooltip title={t("common:filterState", { label, state: t(active ? "common:enabled" : "common:disabled") })} arrow>
        <span>
          <Button
            id={buttonId}
            disabled={disabled}
            aria-label={label}
            aria-haspopup="dialog"
            aria-expanded={open}
            aria-controls={open ? panelId : undefined}
            onClick={(event) => setAnchor(event.currentTarget)}
            sx={active ? { color: "primary.main" } : undefined}
          >
            {active ? <FilterList /> : <FilterListOff />}
          </Button>
        </span>
      </Tooltip>
      <Popover
        anchorEl={anchor}
        open={open}
        onClose={() => setAnchor(null)}
        anchorOrigin={{ vertical: "bottom", horizontal: "right" }}
        transformOrigin={{ vertical: "top", horizontal: "right" }}
        slotProps={{ paper: {
          id: panelId,
          role: "dialog",
          "aria-labelledby": buttonId,
          sx: [paperStyle, ...(Array.isArray(paperSx) ? paperSx : [paperSx])],
        } }}
      >
        {children}
      </Popover>
    </>
  );
}
