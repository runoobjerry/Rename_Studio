import { useCallback, useMemo, useRef, useState } from "react";

import type { DirectoryListing, FileItem } from "../../types";
import type { FileFilterType } from "./FileFilterMenu";
import type { FileSort } from "./fileSort";

export function getExtension(name: string): string {
  const dotIndex = name.lastIndexOf(".");
  return dotIndex > 0 && dotIndex < name.length - 1 ? name.slice(dotIndex + 1) : "";
}

export function formatModifiedAt(value: string | null, formatter: Intl.DateTimeFormat): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return formatter.format(date);
}

export function filterFileItems(
  items: FileItem[],
  filterType: FileFilterType,
  extensions: readonly string[],
  searchKeyword: string,
): FileItem[] {
  if (filterType === "all" && searchKeyword === "") return items;
  const extensionSet = filterType === "extension" ? new Set(extensions) : null;
  if (extensionSet && extensionSet.size === 0) return [];
  const hasKeyword = searchKeyword !== "";
  return items.filter((item) => {
    if (filterType === "file" && item.is_directory) return false;
    if (filterType === "folder" && !item.is_directory) return false;
    if (extensionSet && (item.is_directory || !extensionSet.has(getExtension(item.name).toLowerCase()))) return false;
    return !hasKeyword || item.name.toLowerCase().includes(searchKeyword);
  });
}

export interface UseFileBrowserModelOptions {
  listing: DirectoryListing;
  items: FileItem[];
  sort: FileSort;
  selectedIds: string[];
  onSelectAll: (visibleIds: string[]) => void;
}

export function useFileBrowserModel({
  listing,
  items,
  sort,
  selectedIds,
  onSelectAll,
}: UseFileBrowserModelOptions) {
  const [filterType, setFilterType] = useState<FileFilterType>("all");
  const [keyword, setKeyword] = useState("");
  const [extensions, setExtensions] = useState<string[]>([]);
  const searchKeyword = keyword.trim().toLowerCase();

  const visibleItems = useMemo(
    () => filterFileItems(items, filterType, extensions, searchKeyword),
    [items, filterType, extensions, searchKeyword],
  );
  const totalCount = items.length;
  const selectedSet = useMemo(() => new Set(selectedIds), [selectedIds]);
  const selectedCount = useMemo(
    () => items.filter((item) => selectedSet.has(item.id)).length,
    [items, selectedSet],
  );
  const visibleSelectedCount = useMemo(
    () => visibleItems.filter((item) => selectedSet.has(item.id)).length,
    [visibleItems, selectedSet],
  );
  const selectableIds = useMemo(
    () => visibleItems.filter((item) => item.can_rename !== false).map((item) => item.id),
    [visibleItems],
  );
  const allSelected = useMemo(
    () => selectableIds.length > 0 && selectableIds.every((id) => selectedSet.has(id)),
    [selectableIds, selectedSet],
  );

  const anchorScope = useMemo(
    () => [listing, filterType, extensions, searchKeyword, sort],
    [listing, filterType, extensions, searchKeyword, sort],
  );
  const selectionAnchorRef = useRef<{ id: string; scope: typeof anchorScope } | null>(null);
  const selectRow = useCallback((fileId: string, shiftKey: boolean) => {
    const anchor = selectionAnchorRef.current;
    const anchorIndex = anchor !== null && anchor.scope === anchorScope && selectedSet.has(anchor.id)
      ? selectableIds.indexOf(anchor.id)
      : -1;
    if (shiftKey && anchorIndex >= 0) {
      // 使用完整可选列表，区间选择不受虚拟滚动的已渲染行限制。
      const targetIndex = selectableIds.indexOf(fileId);
      onSelectAll(selectableIds.slice(Math.min(anchorIndex, targetIndex), Math.max(anchorIndex, targetIndex) + 1));
    } else {
      selectionAnchorRef.current = { id: fileId, scope: anchorScope };
      onSelectAll([fileId]);
    }
  }, [anchorScope, selectedSet, selectableIds, onSelectAll]);

  return {
    filterType,
    setFilterType,
    keyword,
    setKeyword,
    extensions,
    setExtensions,
    searchKeyword,
    visibleItems,
    totalCount,
    selectedSet,
    selectedCount,
    visibleSelectedCount,
    selectableIds,
    allSelected,
    selectRow,
  };
}
