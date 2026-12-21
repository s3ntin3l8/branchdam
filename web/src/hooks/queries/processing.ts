import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

// useProcessingFailures backs the Processing page. The route is admin-only:
// pass enabled: false for anyone else. Not every worker broadcasts on SSE as
// it works through a retry, so the caller may also poll.
export function useProcessingFailures(
  params: import("../../api/types").ProcessingFailuresParams,
  options: { enabled: boolean; refetchInterval?: number },
) {
  return useQuery({
    queryKey: ["processing-failures", params],
    queryFn: () => api.listProcessingFailures(params),
    enabled: options.enabled,
    refetchInterval: options.refetchInterval,
    // Keep the current page on screen while a filter or page change loads.
    placeholderData: keepPreviousData,
  });
}

// useAssetProcessingFailures lists one asset's failed steps. Its own key
// namespace (in ASSET_DETAIL_QUERY_KEYS) so the page-wide key above does not
// share a cache entry with it. Admin-only, like the route.
export function useAssetProcessingFailures(assetId: number, enabled: boolean) {
  return useQuery({
    queryKey: ["asset-processing-failures", assetId],
    // One row per worker at most, so a single page holds them all.
    queryFn: () => api.listProcessingFailures({ assetId }),
    enabled,
    // A worker failing again does not broadcast, so poll while rows are shown.
    refetchInterval: (query) => (query.state.data?.items.length ? 10_000 : false),
  });
}

export function useRetryProcessing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../../api/types").ProcessingRetryInput) => api.retryProcessing(body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["processing-failures"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-processing-failures"] });
    },
  });
}

// useRepathStatus reads the active or last archive re-path run. Admin-only.
// Polls while a run is in progress; SSE also invalidates ["repath-status"].
export function useRepathStatus() {
  return useQuery({
    queryKey: ["repath-status"],
    queryFn: api.getRepathStatus,
    refetchInterval: (query) => (query.state.data?.running ? 1_000 : false),
  });
}
