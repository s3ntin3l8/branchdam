import {
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";
import { errorMessage } from "../../lib/errorMessage";

// COLLECTION_QUERY_KEYS are the smart-collection queries a collection
// write makes stale. SSE (useEventStream) refreshes the list and counts
// for metadata conflict collections. Other counts refresh on mount,
// window focus and this session's own writes to avoid a count query for
// every card on each ingest broadcast.
const COLLECTION_QUERY_KEYS = ["collections", "collection-count"] as const;

function invalidateCollectionQueries(queryClient: QueryClient) {
  for (const key of COLLECTION_QUERY_KEYS) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
}

export function useCollections({ enabled = true }: { enabled?: boolean } = {}) {
  return useQuery({ queryKey: ["collections"], queryFn: api.listCollections, enabled });
}

// itemsRevision changes when the collection's hand-picked lists do, so a
// write from another session refetches the total along with the list.
export function useCollectionCount(id: number, itemsRevision: string) {
  return useQuery({
    queryKey: ["collection-count", id, itemsRevision],
    queryFn: () => api.getCollectionCount(id),
    retry: false,
  });
}

export function useCreateCollection() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../../api/types").CollectionInput) => api.createCollection(body),
    onSuccess: () => invalidateCollectionQueries(queryClient),
  });
}

export function useUpdateCollection() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: import("../../api/types").CollectionInput }) => api.updateCollection(id, body),
    onSuccess: () => invalidateCollectionQueries(queryClient),
  });
}

// The collection items endpoint accepts at most 500 ids per request.
export const MAX_COLLECTION_ITEM_IDS = 500;

export function useUpdateCollectionItems() {
  const queryClient = useQueryClient();
  return useMutation({
    // token is the publish preview's, for a publishing collection. It confirms
    // one request only, so callers keep such a change within one batch.
    mutationFn: async ({ id, action, nodeIds, token }: { id: number; action: "add" | "remove"; nodeIds: number[]; token?: string }) => {
      if (token && nodeIds.length > MAX_COLLECTION_ITEM_IDS) {
        throw new Error(`A confirmed change takes at most ${MAX_COLLECTION_ITEM_IDS} assets.`);
      }
      let done = 0;
      try {
        while (done < nodeIds.length) {
          const batch = nodeIds.slice(done, done + MAX_COLLECTION_ITEM_IDS);
          await api.updateCollectionItems(id, { [action]: batch, ...(token ? { token } : {}) });
          done += batch.length;
        }
      } catch (error) {
        if (done === 0) throw error;
        const detail = errorMessage(error);
        throw new Error(`${done} of ${nodeIds.length} assets updated. ${detail}`, { cause: error });
      }
      return done;
    },
    onSettled: () => {
      // Earlier batches may have succeeded even if a later one failed.
      invalidateCollectionQueries(queryClient);
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useDeleteCollection() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deleteCollection(id),
    onSuccess: () => invalidateCollectionQueries(queryClient),
  });
}
