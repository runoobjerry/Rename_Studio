import type { QueryClient } from "@tanstack/react-query";
import type { DirectoryListing } from "../../types";

export function hasDirectoryStructureChanged(
  queryClient: QueryClient,
  storageId: string,
  result: DirectoryListing,
): boolean {
  const live = result.breadcrumbs
    ? new Map(result.breadcrumbs.map((crumb, index, chain) => [
      JSON.stringify(crumb.location),
      { name: crumb.name, parent: JSON.stringify(chain[index - 1]?.location) },
    ]))
    : null;
  const children = new Map(result.items.map((item) => [item.id, item]));
  const scope = { queryKey: ["files", storageId, result.revision] };
  return queryClient.getQueriesData<DirectoryListing>(scope).some(([, cached]) => {
    const childChanged =
      cached &&
      JSON.stringify(cached.location) === JSON.stringify(result.location) &&
      cached.items.some((item) => {
        if (!item.is_directory) return false;
        const current = children.get(item.id);
        return !current || !current.is_directory || current.name !== item.name;
      });
    const ancestryChanged =
      live !== null &&
      Boolean(cached?.breadcrumbs?.some((crumb, index, chain) => {
        const current = live.get(JSON.stringify(crumb.location));
        return current && (current.name !== crumb.name || current.parent !== JSON.stringify(chain[index - 1]?.location));
      }));
    return childChanged || ancestryChanged;
  });
}
