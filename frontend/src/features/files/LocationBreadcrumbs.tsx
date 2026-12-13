import { useTranslation } from "react-i18next";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import ChevronRightIcon from "@mui/icons-material/ChevronRight";
import MoreHorizIcon from "@mui/icons-material/MoreHoriz";
import { Box, Breadcrumbs, Button, Menu, MenuItem, Tooltip } from "@mui/material";
import { useTheme } from "@mui/material/styles";
import { PanelIconButton } from "../../components/PanelIconButton";
import { focusOutline } from "../../theme";
import type { DirectoryListing, StorageLocation } from "../../types";

interface LocationBreadcrumbsProps {
  listing?: DirectoryListing;
  rootLabel: string;
  disabled: boolean;
  onNavigate: (location: StorageLocation, parent?: StorageLocation) => void;
}

const buttonSx = {
  minWidth: 0, height: 30, px: "5px", py: "4px", fontSize: 13, lineHeight: 1.5,
  whiteSpace: "nowrap",
  color: "text.secondary", flexShrink: 0,
} as const;

export function LocationBreadcrumbs({ listing, rootLabel, disabled, onNavigate }: LocationBreadcrumbsProps) {
  const { t } = useTranslation();
  const { palette } = useTheme();
  const focusSx = { "&.Mui-focusVisible": focusOutline(palette.primary.main) };
  const container = useRef<HTMLDivElement>(null);
  const measurement = useRef<HTMLDivElement>(null);
  const [hiddenCount, setHiddenCount] = useState(0);
  const entries = useMemo(() => {
    // ID 型 Provider 的显示名可含分隔符或重名；只使用服务端祖先身份导航。
    if (listing?.breadcrumbs) {
      return listing.breadcrumbs.map((entry) => ({
        // OneDrive 根节点继续显示文件来源名称，导航位置仍由服务端提供。
        label: listing.provider === "onedrive" && entry.location.kind === "root" ? rootLabel : entry.name,
        location: entry.location,
      }));
    }
    const segments = listing?.path.split("/").filter(Boolean) ?? [];
    return [
      { label: rootLabel, location: { kind: "root" } as StorageLocation },
      ...segments.map((label, index) => ({
        label,
        // 当前/上级优先使用服务端位置；其余祖先由支持 path 的接口解析。
        location: index === segments.length - 1 && listing?.location ? listing.location
          : index === segments.length - 2 && listing?.parent_location ? listing.parent_location
          : { kind: "path", value: segments.slice(0, index + 1).join("/") } as StorageLocation,
      })),
    ];
  }, [listing, rootLabel]);
  const [anchor, setAnchor] = useState<{ element: HTMLElement; entries: typeof entries } | null>(null);
  const activeAnchor = hiddenCount > 0 && anchor?.entries === entries ? anchor.element : null;
  const displayedLabels = entries.map(({ label }, index) => {
    const limit = index === entries.length - 1 ? 21 : 11;
    const characters = Array.from(label);
    return characters.length > limit ? `${characters.slice(0, limit - 1).join("")}…` : label;
  });

  const navigate = (index: number) => {
    const { location } = entries[index];
    if (listing?.breadcrumbs && location.kind === "id") onNavigate(location, entries[index - 1]?.location);
    else onNavigate(location);
  };

  useLayoutEffect(() => {
    const update = () => {
      const available = container.current!.getBoundingClientRect().width;
      const widths = Array.from(measurement.current!.children, (child) => child.getBoundingClientRect().width);
      // 分隔图标18px，两侧各2px；折叠按钮与路径按钮同为28px高。
      let first = 0;
      while (first < entries.length - 1) {
        const required = widths.slice(first).reduce((sum, width) => sum + width, 0)
          + (entries.length - first - 1) * 22 + (first > 0 ? 50 : 0);
        if (required <= available) break;
        first += 1;
      }
      setHiddenCount(first);
      return first;
    };
    update();
    const observer = new ResizeObserver(() => {
      if (update() === 0) setAnchor(null);
    });
    observer.observe(container.current!);
    observer.observe(measurement.current!);
    return () => observer.disconnect();
  }, [entries]);

  return (
    <Box ref={container} sx={{ flex: "1 1 0", minWidth: 0, width: "100%", position: "relative" }}>
      <Box ref={measurement} aria-hidden="true" sx={{ display: "flex", position: "absolute", width: "max-content", visibility: "hidden", pointerEvents: "none" }}>
        {displayedLabels.map((label, index) => <Button key={index} tabIndex={-1} sx={buttonSx}>{label}</Button>)}
      </Box>
      <Breadcrumbs aria-label={t("files:breadcrumbs.label")} separator={<ChevronRightIcon sx={{ fontSize: 18 }} />}
        maxItems={entries.length + 1}
        sx={{ "& ol": { flexWrap: "nowrap" }, "& .MuiBreadcrumbs-separator": { mx: "2px" },
          "& .MuiBreadcrumbs-li": { display: "flex", minWidth: 0, flexShrink: 0 },
          "& .MuiBreadcrumbs-li:last-child": { flexShrink: 1, overflow: "hidden" } }}>
        {hiddenCount > 0 && (
          <Tooltip title={t("files:breadcrumbs.parents")}>
            <span><PanelIconButton aria-label={t("files:breadcrumbs.parents")} disabled={disabled} disableFocusRipple
              sx={{ p: "4px", ...focusSx }}
              aria-haspopup="menu" aria-expanded={Boolean(activeAnchor)} aria-controls={activeAnchor ? "location-parents-menu" : undefined}
              onClick={(event) => setAnchor({ element: event.currentTarget, entries })}><MoreHorizIcon /></PanelIconButton></span>
          </Tooltip>
        )}
        {entries.slice(hiddenCount).map((entry, offset) => {
          const index = hiddenCount + offset;
          const current = index === entries.length - 1;
          return <Tooltip key={index} title={entry.label}>
            <Box component="span" sx={{ display: "flex", minWidth: 0 }}>
              <Button color="inherit" disabled={disabled} aria-label={entry.label} aria-current={current ? "page" : undefined}
                disableFocusRipple
                onClick={() => navigate(index)}
                sx={{ ...buttonSx, ...focusSx, ...(current && { flexShrink: 1, overflow: "hidden", color: "text.primary" }) }}>
                <Box component="span" sx={{ overflow: "hidden", textOverflow: "ellipsis" }}>{displayedLabels[index]}</Box>
              </Button>
            </Box>
          </Tooltip>;
        })}
      </Breadcrumbs>
      <Menu id="location-parents-menu" anchorEl={activeAnchor} open={Boolean(activeAnchor) && !disabled} onClose={() => setAnchor(null)}>
        {entries.slice(0, hiddenCount).map((entry, index) => (
          <MenuItem key={entry.location.kind === "root" ? "root" : `${entry.location.kind}:${entry.location.value}`} onClick={() => { setAnchor(null); navigate(index); }}>
            <Box component="span" title={entry.label} sx={{ maxWidth: "min(360px, 70vw)", overflow: "hidden", textOverflow: "ellipsis" }}>{entry.label}</Box>
          </MenuItem>
        ))}
      </Menu>
    </Box>
  );
}
