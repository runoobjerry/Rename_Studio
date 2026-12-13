import { memo, useCallback, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import EditRoundedIcon from "@mui/icons-material/EditRounded";
import FolderRoundedIcon from "@mui/icons-material/FolderRounded";
import InsertDriveFileOutlinedIcon from "@mui/icons-material/InsertDriveFileOutlined";
import RefreshRoundedIcon from "@mui/icons-material/RefreshRounded";
import {
  Alert,
  Box,
  Button,
  ButtonBase,
  Checkbox,
  IconButton,
  LinearProgress,
  Skeleton,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  TableSortLabel,
  Tooltip,
} from "@mui/material";

import type { DirectoryListing, FileItem, StorageLocation } from "../../types";
import { FileNameTooltip } from "../../components/FileNameTooltip";
import { PanelActionGroup, PanelSummary } from "../../components/PanelHeadingControls";
import { TableColumnResizeHandle, type ResizedTableColumns } from "../../components/TableColumnResizeHandle";
import { useVirtualTable } from "../../hooks/useVirtualTable";
import { VirtualTableSpacer } from "../../components/VirtualTableSpacer";
import selectInverseIcon from "../../assets/icons/ui/select-inverse.svg";
import type { FileSort } from "./fileSort";
import { FileFilterMenu, type FileFilterType } from "./FileFilterMenu";

const checkboxColumnWidth = 36;
const minimumNameWidth = 112;
const defaultExtensionWidth = 96;
const defaultModifiedWidth = 160;

export function FileBrowserHeading({ summary, actions, loading = false }: {
  summary?: ReactNode; actions?: ReactNode; loading?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <div className="panel-heading">
      <div className="panel-title-line">
        <h2 id="files-title">{t("files:title")}</h2>
        {loading ? <Skeleton className="panel-summary" variant="rounded" width={100} height={30} aria-hidden /> : summary}
      </div>
      {loading ? <Skeleton variant="rounded" width={106} height={30} aria-hidden
        sx={{ flexShrink: 0, marginInlineStart: "auto" }} /> : actions}
    </div>
  );
}
// 直接约束控件，避免 MUI 自身内边距或表格列宽改变其 20px 几何。
const fileCheckboxSx = {
  width: 20, minWidth: 20, maxWidth: 20, height: 20, p: 0,
  "& .MuiSvgIcon-root": { width: 20, height: 20, fontSize: 20 },
};
const fileTextCellSx = { overflow: "hidden", textOverflow: "ellipsis" };

interface FileBrowserProps {
  listing: DirectoryListing;
  items: FileItem[];
  sort: FileSort;
  onSortChange: (sort: FileSort) => void;
  onRename?: (fileId: string) => void;
  renameDisabled?: boolean;
  disabled?: boolean;
  storageName: string;
  selectedIds: string[];
  isRefreshing?: boolean;
  refreshError?: string;
  onNavigate: (path: string) => void;
  onNavigateLocation?: (location: StorageLocation, parent?: StorageLocation) => void;
  onRefresh?: () => void;
  onToggle: (fileId: string) => void;
  onSelectAll: (visibleIds: string[]) => void;
  onClearSelection?: () => void;
  onInvertSelection: (visibleIds: string[]) => void;
}

function getExtension(name: string): string {
  const dotIndex = name.lastIndexOf(".");
  return dotIndex > 0 && dotIndex < name.length - 1 ? name.slice(dotIndex + 1) : "";
}

function formatModifiedAt(value: string | null, formatter: Intl.DateTimeFormat): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return formatter.format(date);
}

export const FileBrowser = memo(function FileBrowser({
  listing, items: panelItems, sort, onSortChange,
  onRename, renameDisabled = false, disabled = false,
  storageName,
  selectedIds,
  isRefreshing = false,
  refreshError,
  onNavigate,
  onNavigateLocation,
  onRefresh,
  onToggle,
  onSelectAll,
  onClearSelection,
  onInvertSelection,
}: FileBrowserProps) {
  const { t, i18n } = useTranslation();
  const modifiedAtFormatter = useMemo(() => new Intl.DateTimeFormat(i18n.resolvedLanguage, {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", hour12: false,
  }), [i18n.resolvedLanguage]);
  const [filterType, setFilterType] = useState<FileFilterType>("all");
  const [keyword, setKeyword] = useState("");
  const [extensions, setExtensions] = useState<string[]>([]);
  const searchKeyword = keyword.trim().toLowerCase();
  const visibleItems = useMemo(() => {
    if (filterType === "all" && searchKeyword === "") return panelItems;
    const extensionSet = filterType === "extension" ? new Set(extensions) : null;
    if (extensionSet && extensionSet.size === 0) return [];
    const hasKeyword = searchKeyword !== "";
    return panelItems.filter((item) => {
      if (filterType === "file" && item.is_directory) return false;
      if (filterType === "folder" && !item.is_directory) return false;
      if (extensionSet && (item.is_directory || !extensionSet.has(getExtension(item.name).toLowerCase()))) return false;
      return !hasKeyword || item.name.toLowerCase().includes(searchKeyword);
    });
  }, [panelItems, filterType, extensions, searchKeyword]);
  const totalCount = panelItems.length;
  const selectedSet = useMemo(() => new Set(selectedIds), [selectedIds]);
  const selectedCount = useMemo(() => panelItems.filter((item) => selectedSet.has(item.id)).length, [panelItems, selectedSet]);
  const visibleSelectedCount = useMemo(() => visibleItems.filter((item) => selectedSet.has(item.id)).length, [visibleItems, selectedSet]);
  const selectableIds = useMemo(() => visibleItems.filter((item) => item.can_rename !== false).map((item) => item.id), [visibleItems]);
  const allSelected = useMemo(() => selectableIds.length > 0 && selectableIds.every((id) => selectedSet.has(id)),
    [selectableIds, selectedSet]);
  const anchorScope = useMemo(() => [listing, filterType, extensions, searchKeyword, sort],
    [listing, filterType, extensions, searchKeyword, sort]);
  const selectionAnchorRef = useRef<{ id: string; scope: typeof anchorScope } | null>(null);
  const selectRow = useCallback((fileId: string, shiftKey: boolean) => {
    const anchor = selectionAnchorRef.current;
    const anchorIndex = anchor !== null && anchor.scope === anchorScope && selectedSet.has(anchor.id)
      ? selectableIds.indexOf(anchor.id) : -1;
    if (shiftKey && anchorIndex >= 0) {
      // 使用完整可选列表，区间选择不受虚拟滚动的已渲染行限制。
      const targetIndex = selectableIds.indexOf(fileId);
      onSelectAll(selectableIds.slice(Math.min(anchorIndex, targetIndex), Math.max(anchorIndex, targetIndex) + 1));
    } else {
      selectionAnchorRef.current = { id: fileId, scope: anchorScope };
      onSelectAll([fileId]);
    }
  }, [anchorScope, selectedSet, selectableIds, onSelectAll]);
  const scrollKey = useMemo(() => [listing.items, filterType, extensions, searchKeyword, sort],
    [listing.items, filterType, extensions, searchKeyword, sort]);
  const [resizedColumns, setResizedColumns] = useState<ResizedTableColumns>();
  const hasResizedColumns = resizedColumns !== undefined;
  const columnValues = useMemo(() => {
    if (hasResizedColumns) return null;
    // 按完整筛选结果测量，未挂载的行也参与列宽计算。
    const extensionLabels = new Set<string>();
    const modifiedDates: string[] = [];
    const folderLabel = t("files:types.folder");
    for (const item of visibleItems) {
      extensionLabels.add(item.is_directory ? folderLabel : getExtension(item.name) || "—");
      modifiedDates.push(formatModifiedAt(item.modified_at, modifiedAtFormatter));
    }
    return [null, null, [...extensionLabels], modifiedDates];
  }, [hasResizedColumns, visibleItems, modifiedAtFormatter, t]);
  const virtual = useVirtualTable(visibleItems.length, scrollKey, columnValues);
  const columnWidths = [
    checkboxColumnWidth,
    resizedColumns?.widths[1] ?? minimumNameWidth,
    resizedColumns?.widths[2] ?? Math.max(defaultExtensionWidth, virtual.columnWidths?.[2] ?? 0),
    resizedColumns?.widths[3] ?? Math.max(defaultModifiedWidth, virtual.columnWidths?.[3] ?? 0),
  ];
  const fillColumn = resizedColumns?.fillColumn ?? 1;
  const explicitWidths = columnWidths.map((width, index) => index === fillColumn ? undefined : width);
  const tableWidth = columnWidths.reduce((total, width) => total + width, 0);
  const nameColumnLabel = t("files:columns.name");
  const extensionColumnLabel = t("files:columns.extension");
  const modifiedColumnLabel = t("files:columns.modified");
  return (
    <section className="browser" aria-labelledby="files-title" aria-busy={isRefreshing}>
      <FileBrowserHeading summary={(
        <PanelSummary>
          {selectedCount > 0
            ? t("files:summary", { total: totalCount, selected: selectedCount })
            : t("files:summaryTotal", { total: totalCount })}
          {(filterType !== "all" || searchKeyword.length > 0) && t("files:showing", { count: visibleItems.length })}
        </PanelSummary>
      )} actions={(
        <PanelActionGroup labelledBy="files-title">
          <Tooltip title={isRefreshing ? t("common:refreshing") : t("common:refresh")} arrow>
            <span>
              <Button
                aria-label={isRefreshing ? t("common:refreshing") : t("common:refresh")}
                onClick={onRefresh}
                disabled={disabled || !onRefresh || isRefreshing}
              >
                <RefreshRoundedIcon fontSize="small" />
              </Button>
            </span>
          </Tooltip>
          <Tooltip title={t("files:invert")} arrow>
            <span>
              <Button
                aria-label={t("files:invert")}
                onClick={() => onInvertSelection(selectableIds)}
                disabled={disabled || selectableIds.length === 0}
              >
                <Box
                  component="span"
                  aria-hidden="true"
                  sx={{
                    width: 20,
                    height: 20,
                    bgcolor: "currentColor",
                    mask: `url("${selectInverseIcon}") center / contain no-repeat`,
                    WebkitMask: `url("${selectInverseIcon}") center / contain no-repeat`,
                  }}
                />
              </Button>
            </span>
          </Tooltip>
          <FileFilterMenu type={filterType} keyword={keyword} extensions={extensions} disabled={disabled}
            onTypeChange={setFilterType} onKeywordChange={setKeyword} onExtensionsChange={setExtensions} />
        </PanelActionGroup>
      )} />
      {refreshError && (
        <Alert severity="error">{t("files:refreshFailed", { message: refreshError })}</Alert>
      )}

      <TableContainer className="panel file-table-wrap" ref={virtual.containerRef} onScroll={virtual.onScroll}
        onKeyDown={virtual.onKeyDown} tabIndex={0}>
        <Table
          stickyHeader
          aria-rowcount={visibleItems.length + 1}
          size="small"
          aria-label={t("files:listLabel", { storageName })}
          style={{ width: `max(100%, ${tableWidth}px)` }}
          sx={{
            tableLayout: "fixed",
            "& .MuiTableCell-paddingCheckbox": { width: checkboxColumnWidth, px: 0, textAlign: "center" },
          }}
        >
          <colgroup>{explicitWidths.map((width, index) => <col key={index} style={{ width }} />)}</colgroup>
          <TableHead sx={{ position: "sticky", top: 0, zIndex: 2,
            "& .MuiTableCell-stickyHeader": { position: "relative", zIndex: "auto" },
            "& .MuiTableCell-paddingCheckbox": { position: "static" },
          }}>
            <TableRow>
              <TableCell padding="checkbox">
                <Checkbox
                  size="small"
                  sx={fileCheckboxSx}
                  checked={allSelected}
                  indeterminate={visibleSelectedCount > 0 && !allSelected}
                  disabled={disabled || selectableIds.length === 0}
                  onChange={() => (allSelected ? onClearSelection?.() : onSelectAll(selectableIds))}
                  slotProps={{ input: { "aria-label": t("files:selectAll") } }}
                />
                {isRefreshing && <LinearProgress aria-label={t("files:refreshingDirectory")}
                  sx={{ position: "absolute", bottom: 0, insetInline: 0, height: 3, zIndex: 1 }} />}
              </TableCell>
              <TableCell aria-label={nameColumnLabel} sortDirection={sort.field === "name" ? sort.direction : false}>
                <TableSortLabel active={sort.field === "name"} direction={sort.field === "name" ? sort.direction : "asc"}
                  slotProps={{ icon: { sx: { fontSize: 16 } } }}
                  disabled={disabled} onClick={() => onSortChange({ field: "name",
                    direction: sort.field === "name" && sort.direction === "asc" ? "desc" : "asc" })}>
                  {nameColumnLabel}
                </TableSortLabel>
                <TableColumnResizeHandle label={nameColumnLabel} minimumWidth={minimumNameWidth}
                  width={explicitWidths[1]} onResize={setResizedColumns} />
              </TableCell>
              <TableCell aria-label={extensionColumnLabel}>
                {extensionColumnLabel}
                <TableColumnResizeHandle label={extensionColumnLabel} minimumWidth={defaultExtensionWidth}
                  width={explicitWidths[2]} onResize={setResizedColumns} />
              </TableCell>
              <TableCell aria-label={modifiedColumnLabel} sortDirection={sort.field === "modified_at" ? sort.direction : false}>
                <TableSortLabel active={sort.field === "modified_at"} direction={sort.field === "modified_at" ? sort.direction : "asc"}
                  slotProps={{ icon: { sx: { fontSize: 16 } } }}
                  disabled={disabled} onClick={() => onSortChange({ field: "modified_at",
                    direction: sort.field === "modified_at" && sort.direction === "asc" ? "desc" : "asc" })}>
                  {modifiedColumnLabel}
                </TableSortLabel>
                <TableColumnResizeHandle label={modifiedColumnLabel} minimumWidth={128}
                  width={explicitWidths[3]} onResize={setResizedColumns} />
              </TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            <VirtualTableSpacer height={virtual.top} columns={4} />
            {visibleItems.slice(virtual.start, virtual.end).map((item, offset) => (
              <FileBrowserRow key={item.id}
                item={item} rowIndex={virtual.start + offset} selected={selectedSet.has(item.id)} modifiedAtFormatter={modifiedAtFormatter}
                disabled={disabled || item.can_rename === false}
                showRename={selectedIds.length === 1 && selectedSet.has(item.id)}
                renameDisabled={renameDisabled} onRename={onRename}
                navigationDisabled={disabled} onToggle={onToggle} onSelectRow={selectRow}
                onNavigate={onNavigate} onNavigateLocation={onNavigateLocation} parentLocation={listing.location} />
            ))}
            <VirtualTableSpacer height={virtual.bottom} columns={4} />
            {visibleItems.length === 0 && (
              <TableRow>
                <TableCell colSpan={4} align="center">
                  {totalCount === 0 ? t("files:emptyDirectory") : t("common:noMatches")}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </TableContainer>
    </section>
  );
});

interface FileBrowserRowProps {
  modifiedAtFormatter: Intl.DateTimeFormat;
  item: FileItem;
  rowIndex: number;
  selected: boolean;
  disabled: boolean;
  navigationDisabled: boolean;
  showRename: boolean;
  renameDisabled: boolean;
  onRename: FileBrowserProps["onRename"];
  onToggle: FileBrowserProps["onToggle"];
  onSelectRow: (fileId: string, shiftKey: boolean) => void;
  onNavigate: FileBrowserProps["onNavigate"];
  onNavigateLocation: FileBrowserProps["onNavigateLocation"];
  parentLocation?: StorageLocation;
}

const FileBrowserRow = memo(function FileBrowserRow({ item, rowIndex, selected, disabled, navigationDisabled, modifiedAtFormatter,
  showRename, renameDisabled, onRename, onToggle, onSelectRow, onNavigate, onNavigateLocation, parentLocation }: FileBrowserRowProps) {
  const { t } = useTranslation();
  const modifiedAt = formatModifiedAt(item.modified_at, modifiedAtFormatter);
  const nameRef = useRef<HTMLSpanElement>(null);
  return <TableRow hover selected={selected} data-row-index={rowIndex} aria-rowindex={rowIndex + 2} tabIndex={-1}
    onClick={(event) => { if (!disabled) onSelectRow(item.id, event.shiftKey); }}
    onMouseDown={(event) => { if (!disabled && event.shiftKey) event.preventDefault(); }}
    sx={{ cursor: disabled ? undefined : "pointer" }}>
    <TableCell padding="checkbox">
      <Checkbox size="small" sx={fileCheckboxSx} checked={selected} disabled={disabled} onChange={() => onToggle(item.id)}
        onClick={(event) => event.stopPropagation()}
        slotProps={{ input: { "aria-label": t(item.is_directory ? "files:selectFolder" : "files:selectFile", { name: item.name }) } }} />
    </TableCell>
    <TableCell>
      <div className="file-name-actions">
        <FileNameTooltip name={item.name} nameRef={nameRef}>
          <span className="file-name-cell">
            {item.is_directory ? <ButtonBase className="directory-name" disableRipple disabled={navigationDisabled}
              onClick={(event) => {
                event.stopPropagation();
                if (item.location && onNavigateLocation) onNavigateLocation(item.location, parentLocation);
                else onNavigate(item.path);
              }}>
              <FolderRoundedIcon className="file-icon" fontSize="small" />
              <span ref={nameRef} className="file-name">{item.name}</span>
            </ButtonBase> : <>
              <InsertDriveFileOutlinedIcon className="file-icon" fontSize="small" />
              <span ref={nameRef} className="file-name">{item.name}</span>
            </>}
          </span>
        </FileNameTooltip>
        {showRename && onRename ? <Tooltip title={t("files:quickRename.title")} arrow>
          <span className="file-rename-action" onClick={(event) => event.stopPropagation()}
            onMouseDown={(event) => event.stopPropagation()}>
            <IconButton
              size="small"
              disableTouchRipple
              aria-label={t("files:quickRename.editLabel", { name: item.name })}
              disabled={disabled || renameDisabled}
              onClick={() => onRename(item.id)}
              sx={{
                width: 20,
                height: 20,
                p: 0,
                color: "text.secondary",
                "&:hover, &.Mui-focusVisible": { color: "primary.main", bgcolor: "transparent" },
                "&:active": { bgcolor: "transparent" },
              }}
            >
              <EditRoundedIcon sx={{ fontSize: 16 }} />
            </IconButton>
          </span>
        </Tooltip> : onRename && <span className="file-rename-action" aria-hidden="true" />}
      </div>
    </TableCell>
    <TableCell sx={fileTextCellSx}>{item.is_directory ? t("files:types.folder") : getExtension(item.name) || "—"}</TableCell>
    <TableCell sx={fileTextCellSx}>{modifiedAt}</TableCell>
  </TableRow>;
});
