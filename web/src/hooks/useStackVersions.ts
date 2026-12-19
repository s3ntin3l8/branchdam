import { useMemo } from "react";
import { useQueries } from "@tanstack/react-query";
import { api } from "../api/client";
import type { Asset, AssetQueryParams } from "../api/types";

// useStackVersions loads the versions of the open roots with the list's
// filters. The keys are the table's (useAssetStack), so both share a cache.
export function useStackVersions(rootIds: readonly number[], params: AssetQueryParams) {
  const results = useQueries({
    queries: rootIds.map((id) => ({
      queryKey: ["assets", "stack", id, params],
      queryFn: () => api.getAssetStack(id, params),
    })),
  });
  const signature = results.map((r, i) => `${rootIds[i]}:${r.dataUpdatedAt}:${r.status}`).join("|");
  return useMemo(() => {
    const versions = new Map<number, Asset[]>();
    const loading = new Set<number>();
    const failed = new Set<number>();
    results.forEach((r, i) => {
      if (r.data) versions.set(rootIds[i], r.data.assets);
      else if (r.isError) failed.add(rootIds[i]);
      else loading.add(rootIds[i]);
    });
    return { versions, loading, failed };
    // results is a new array each render; signature names what it holds.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [signature]);
}
