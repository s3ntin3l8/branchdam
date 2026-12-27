import {
  keepPreviousData,
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";
import { ASSET_DETAIL_QUERY_KEYS } from "./asset";

export function useAuditQueue(params: import("../../api/types").AuditQueueParams = {}) {
  return useQuery({
    queryKey: ["audit-queue", params],
    queryFn: () => api.listAuditQueue(params),
    // Keep the current page on screen while a filter/page change loads,
    // instead of unmounting the whole queue into a "Loading..." state.
    placeholderData: keepPreviousData,
  });
}

// invalidateEdgeReviewQueries is shared by useConfirmEdge/useRejectEdge/
// useCreateEdge: any write that changes an edge's review_state also
// recomputes the target node's graph_status server-side (see
// internal/httpapi/routes.go's recomputeGraphStatus), so every query whose
// data depends on graph_status must be invalidated alongside the audit
// queue -- not just the queue itself, which is what confirm/reject were
// missing before this fix (they matched neither each other nor
// useCreateEdge, which already invalidated all of these).
function invalidateEdgeReviewQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: ["audit-queue"] });
  void queryClient.invalidateQueries({ queryKey: ["assets"] });
  // AssetDetailPage renders graphStatus directly from these queries, so
  // omitting them left a mounted detail page stale for the query's full
  // staleTime (main.tsx) after confirming/rejecting/creating an edge.
  for (const key of ASSET_DETAIL_QUERY_KEYS) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
  void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
}

// useInvalidateEdgeReviewQueries lets a batch caller (the audit queue's
// bulk confirm/reject) run N edge writes and refresh once at the end,
// instead of paying the full invalidation fan-out after every edge.
export function useInvalidateEdgeReviewQueries() {
  const queryClient = useQueryClient();
  return () => invalidateEdgeReviewQueries(queryClient);
}

export function useConfirmEdge() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.confirmEdge(id),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

export function useRejectEdge() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.rejectEdge(id),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

// useResetEdgeReview undoes a human confirm/reject's review state (the
// edge returns to NEEDS_REVIEW, so it rejoins the queue and its target's
// graph_status is recomputed). Admin-only. It does not rewrite files:
// metadata a confirm copied into the child (auto-inherit) stays.
export function useResetEdgeReview() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.resetEdgeReview(id),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

export function useCreateEdge() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof api.createEdge>[0]) => api.createEdge(input),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

// Location suggestions: GPS-less clips the backend located by matching
// their capture time against clips shot alongside that carry a location.
// A person confirms or rejects each proposal in the audit queue's
// "Locations" tab.
export function useLocationSuggestions(
  params: import("../../api/types").LocationSuggestionListParams = {}
) {
  return useQuery({
    queryKey: ["location-suggestions", params] as const,
    queryFn: () => api.listLocationSuggestions(params),
    // Keep the current page on screen while paging within the same filter.
    placeholderData: (previous, query) => query?.queryKey[1].state === params.state ? previous : undefined,
  });
}

const SUGGESTION_BATCH = 500;
const ALL_SUGGESTIONS_CAP = 5000;

// useAllPendingLocationSuggestions loads the whole review queue, up to a cap,
// so that a shoot is never split by a page.
export function useAllPendingLocationSuggestions() {
  return useQuery({
    queryKey: ["location-suggestions", "all-pending"] as const,
    queryFn: async () => {
      const byId = new Map<number, import("../../api/types").LocationSuggestion>();
      let total = 0;
      for (let offset = 0; offset < ALL_SUGGESTIONS_CAP; offset += SUGGESTION_BATCH) {
        const res = await api.listLocationSuggestions({ limit: SUGGESTION_BATCH, offset });
        res.suggestions.forEach((s) => byId.set(s.id, s));
        total = res.total;
        if (res.suggestions.length < SUGGESTION_BATCH) break;
      }
      return { suggestions: [...byId.values()], total };
    },
  });
}

// useDecideLocationSuggestions decides any number of suggestions, in batches
// the bulk endpoint accepts.
export function useDecideLocationSuggestions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ ids, action }: import("../../api/types").LocationSuggestionBulkRequest) => {
      let failed = 0;
      for (let i = 0; i < ids.length; i += SUGGESTION_BATCH) {
        failed += (await api.bulkLocationSuggestions({ ids: ids.slice(i, i + SUGGESTION_BATCH), action })).failed;
      }
      return { failed };
    },
    // Also after an error: an earlier batch may have been decided.
    onSettled: () => invalidateLocationSuggestionQueries(queryClient),
  });
}

// invalidateLocationSuggestionQueries is shared by the confirm, reject and
// bulk mutations: a confirmed suggestion writes a location onto the
// GPS-less node, so the asset list, the asset's own location and the
// location facets all change alongside the suggestion queue.
function invalidateLocationSuggestionQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: ["location-suggestions"] });
  void queryClient.invalidateQueries({ queryKey: ["assets"] });
  void queryClient.invalidateQueries({ queryKey: ["locations"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-location-suggestion"] });
  // A decided proposal leaves the audit queue's Locations tab.
  void queryClient.invalidateQueries({ queryKey: ["audit-queue"] });
}

export function useConfirmLocationSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, moved }: { id: number; moved?: import("../../api/types").LocationSuggestionConfirmRequest }) =>
      (moved ? api.confirmLocationSuggestion(id, moved) : api.confirmLocationSuggestion(id)),
    onSuccess: () => invalidateLocationSuggestionQueries(queryClient),
  });
}

export function useRejectLocationSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.rejectLocationSuggestion(id),
    onSuccess: () => invalidateLocationSuggestionQueries(queryClient),
  });
}

export function useBulkLocationSuggestions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../../api/types").LocationSuggestionBulkRequest) =>
      api.bulkLocationSuggestions(body),
    onSuccess: () => invalidateLocationSuggestionQueries(queryClient),
  });
}
