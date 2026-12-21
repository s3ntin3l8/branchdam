import {
  keepPreviousData,
  type QueryClient,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { ApiError, api } from "../../api/client";
import type { Asset } from "../../api/types";

// The query key namespaces backing a single asset's detail page (useAsset,
// useAssetGraph, useAssetLineage) -- "asset" (singular) is a DIFFERENT
// namespace from "assets" (plural, the list), so invalidating "assets" does
// NOT also cover these. Shared between invalidateEdgeReviewQueries below
// (the mutation-triggered path) and useEventStream's SSE-nudge path so the
// two invalidation lists can't drift apart the way they did before #153.
export const ASSET_DETAIL_QUERY_KEYS = ["asset", "asset-lineage", "asset-graph", "asset-similar", "asset-tags", "asset-annotations", "asset-fields", "asset-location", "asset-location-suggestion", "asset-people", "asset-processing-failures", "asset-enrichment", "asset-frames"] as const;

export function useAssetTrack(assetId: number | null) {
  return useQuery({
    queryKey: ["asset-track", assetId],
    queryFn: () => api.getAssetTrack(assetId!),
    enabled: assetId !== null,
  });
}

export function useSetCaptureClockOffset(assetId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../../api/types").CaptureClockReference) => api.setCaptureClockOffset(assetId, input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["settings"] });
      void queryClient.invalidateQueries({ queryKey: ["audit-entries"] });
    },
  });
}

// useSetCaptureTime and useResetCaptureTime set or undo one asset's capture
// time by hand. The server may also move the file to the folder of the new
// time, so the lists, the detail panels and the graph all re-fetch.
export function useSetCaptureTime(assetId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (capturedAt: string) => api.setCaptureTime(assetId, capturedAt),
    onSuccess: () => invalidateAssetLifecycleQueries(queryClient, assetId),
  });
}

export function useResetCaptureTime(assetId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.resetCaptureTime(assetId),
    onSuccess: () => invalidateAssetLifecycleQueries(queryClient, assetId),
  });
}

export function useAsset(id: number | undefined) {
  return useQuery({
    queryKey: ["asset", id],
    queryFn: () => api.getAsset(id as number),
    enabled: id !== undefined,
  });
}

export const FRAME_PAGE_SIZE = 60;

// useAssetFrames pages through a timelapse or panorama set's frames.
export function useAssetFrames(id: number) {
  return useInfiniteQuery({
    queryKey: ["asset-frames", id],
    queryFn: ({ pageParam }) => api.listAssetFrames(id, { limit: FRAME_PAGE_SIZE, offset: pageParam }),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((n, p) => n + p.frames.length, 0);
      return last.frames.length > 0 && loaded < last.total ? loaded : undefined;
    },
  });
}

export function useSimilarAssets(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-similar", id],
    queryFn: () => api.getSimilarAssets(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetTags(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-tags", id],
    queryFn: () => api.listAssetTags(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetAnnotations(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-annotations", id],
    queryFn: () => api.listAssetAnnotations(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetFields(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-fields", id],
    queryFn: () => api.getAssetFields(id as number),
    enabled: id !== undefined,
  });
}

// useSetAssetField sets (or, with "", clears) the user's value of a field.
// The rating and label filters and search read the effective value, so the
// asset list is refreshed too.
export function useSetAssetField(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ field, value }: { field: import("../../api/types").AssetFieldName; value: string }) =>
      api.putAssetField(id, field, value),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-fields", id] });
      queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

// patchListedAsset rewrites one asset's row in every cached asset list page.
function patchListedAsset(queryClient: QueryClient, id: number, patch: (a: Asset) => Partial<Asset>) {
  queryClient.setQueriesData<{ assets?: Asset[] }>({ queryKey: ["assets"] }, (old) =>
    old?.assets ? { ...old, assets: old.assets.map((a) => (a.id === id ? { ...a, ...patch(a) } : a)) } : old,
  );
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

// useSetListedAssetField is the asset list's in-row rating and label write:
// the row changes at once and goes back if the server refuses.
export function useSetListedAssetField(asset: Asset, onError: (message: string) => void) {
  const queryClient = useQueryClient();
  const { id, fileName } = asset;
  return useMutation({
    mutationFn: ({ field, value }: { field: "rating" | "label"; value: string }) => api.putAssetField(id, field, value),
    onMutate: async ({ field, value }) => {
      await queryClient.cancelQueries({ queryKey: ["assets"] });
      const previous = asset[field];
      patchListedAsset(queryClient, id, () => ({ [field]: value || undefined }));
      return { previous };
    },
    // Clearing a value can bring a lower source's back; only the answer
    // says which.
    onSuccess: (result, { field }) => patchListedAsset(queryClient, id, () => ({ [field]: result.effective?.value })),
    onError: (error, { field }, context) => {
      if (context) patchListedAsset(queryClient, id, () => ({ [field]: context.previous }));
      onError(`Could not set the ${field} of ${fileName}: ${errorText(error)}`);
    },
    onSettled: () => {
      for (const queryKey of [["assets"], ["asset", id], ["asset-fields", id]]) {
        void queryClient.invalidateQueries({ queryKey });
      }
    },
  });
}

// useListedAssetTags is the same for adding and removing a row's tags.
export function useListedAssetTags(asset: Asset, onError: (message: string) => void) {
  const queryClient = useQueryClient();
  const { id, fileName } = asset;
  const setTags = (change: (tags: string[]) => string[]) =>
    patchListedAsset(queryClient, id, (a) => ({ tags: change(a.tags ?? []) }));
  const without = (tag: string) => (tags: string[]) => tags.filter((t) => t !== tag);
  const including = (tag: string) => (tags: string[]) => (tags.includes(tag) ? tags : [...tags, tag].sort());
  const refresh = () => {
    for (const queryKey of [["assets"], ["asset", id], ["asset-tags", id], ["tags"]]) {
      void queryClient.invalidateQueries({ queryKey });
    }
  };
  const add = useMutation({
    mutationFn: (tag: string) => api.addAssetTag(id, tag),
    onMutate: async (tag) => {
      await queryClient.cancelQueries({ queryKey: ["assets"] });
      const had = asset.tags?.includes(tag) ?? false;
      setTags(including(tag));
      return { had };
    },
    // The server normalises the name.
    onSuccess: (saved, tag) => setTags((tags) => including(saved.tag)(without(tag)(tags))),
    onError: (error, tag, context) => {
      if (context && !context.had) setTags(without(tag));
      onError(`Could not add the tag to ${fileName}: ${errorText(error)}`);
    },
    onSettled: refresh,
  });
  const remove = useMutation({
    mutationFn: (tag: string) => api.deleteAssetTag(id, tag),
    onMutate: async (tag) => {
      await queryClient.cancelQueries({ queryKey: ["assets"] });
      setTags(without(tag));
    },
    onError: (error, tag) => {
      setTags(including(tag));
      onError(`Could not remove the tag from ${fileName}: ${errorText(error)}`);
    },
    onSettled: refresh,
  });
  return { add, remove };
}

export function useSetAssetDescription(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (text: string) => api.putAssetDescription(id, text),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-annotations", id] });
      queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useAddAssetTag(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (tag: string) => api.addAssetTag(id, tag),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-tags", id] });
      queryClient.invalidateQueries({ queryKey: ["tags"] });
    },
  });
}

export function useDeleteAssetTag(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (tag: string) => api.deleteAssetTag(id, tag),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-tags", id] });
      queryClient.invalidateQueries({ queryKey: ["tags"] });
    },
  });
}

export function useTagCounts() {
  return useQuery({
    queryKey: ["tags"],
    queryFn: api.listTags,
  });
}

export function useRevertAssistantTags() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.revertAssistantTags({ source: "assistant" }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["tags"] });
      queryClient.invalidateQueries({ queryKey: ["asset-tags"] });
      queryClient.invalidateQueries({ queryKey: ["asset-annotations"] });
    },
  });
}

export function useAssetGraph(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-graph", id],
    queryFn: () => api.getAssetGraph(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetLineage(id: number | string | undefined, depth = 2) {
  return useQuery({
    queryKey: ["asset-lineage", id, depth],
    queryFn: () => api.getAssetLineage(id as number | string, depth),
    enabled: id !== undefined && id !== "",
  });
}

export function useAssetSyncStatus(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-sync-status", id],
    queryFn: () => api.getAssetSyncStatus(id as number),
    enabled: id !== undefined,
    // Poll so the status stays fresh while the sync worker progresses
    // (useEventStream only nudges on SSE events, not on worker drain ticks).
    refetchInterval: 15_000,
  });
}

export function useRetrySync() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.retrySync(id),
    onSuccess: (_data, id) => {
      void queryClient.invalidateQueries({ queryKey: ["asset-sync-status", id] });
    },
  });
}

export function useAssetMetadata(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-metadata", id],
    queryFn: () => api.getAssetMetadata(id as number),
    enabled: id !== undefined && !Number.isNaN(id),
  });
}

// A lifecycle change (trash/restore/delete) also changes the asset's
// neighbours' lineage and graph, the unlinked badge, the list facets and
// per-location health, none of which live under the "assets"/"asset" keys.
function invalidateAssetLifecycleQueries(queryClient: QueryClient, id: number) {
  void queryClient.invalidateQueries({ queryKey: ["assets"] });
  void queryClient.invalidateQueries({ queryKey: ["asset", id] });
  void queryClient.invalidateQueries({ queryKey: ["asset-metadata", id] });
  void queryClient.invalidateQueries({ queryKey: ["asset-lineage"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-graph"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-frames"] });
  void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-facets"] });
  void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
}

export function useDeleteAsset() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deleteAsset(id),
    onSuccess: (_data, id) => {
      invalidateAssetLifecycleQueries(queryClient, id);
    },
  });
}

export function useTrashAsset() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, keepExports, removeFromDevices }: { id: number; keepExports: boolean; removeFromDevices?: boolean }) =>
      api.trashAsset(id, removeFromDevices === undefined ? { keepExports } : { keepExports, removeFromDevices }),
    onSuccess: (_data, vars) => {
      invalidateAssetLifecycleQueries(queryClient, vars.id);
    },
  });
}

// usePurgeTrash permanently deletes trashed assets (by id, or all the
// caller may delete). The server answers in bounded batches; this follows
// hasMore/nextAfterId until done and returns the merged result: what was
// purged and what was skipped and why (a skip is not an error).
// The most assetIds one purge request takes (internal/httpapi maxPurgeIDs).
const MAX_PURGE_IDS = 1000;

export function usePurgeTrash() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: import("../../api/types").PurgeTrashRequest) => {
      const merged: import("../../api/types").PurgeTrashResponse = { purged: [], skipped: [], hasMore: false, nextAfterId: 0 };
      // Selecting whole sections can pass the request limit.
      const batches = [];
      for (let i = 0; i < (body.assetIds?.length ?? 0); i += MAX_PURGE_IDS) {
        batches.push({ ...body, assetIds: body.assetIds!.slice(i, i + MAX_PURGE_IDS) });
      }
      for (const batch of batches.length ? batches : [body]) {
        let afterId = batch.afterId ?? 0;
        for (;;) {
          const res = await api.purgeTrash({ ...batch, afterId });
          merged.purged.push(...res.purged);
          merged.skipped.push(...res.skipped);
          merged.nextAfterId = res.nextAfterId;
          merged.hasMore = res.hasMore;
          // Stop on no progress too, so a misbehaving server can't loop us
          // (hasMore then stays true: the purge did not finish).
          if (!res.hasMore) break;
          if (res.nextAfterId <= afterId) return merged;
          afterId = res.nextAfterId;
        }
      }
      return merged;
    },
    onSettled: (data) => {
      // Also after a failure part-way: earlier batches did delete.
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
      void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
      for (const id of data?.purged ?? []) invalidateAssetLifecycleQueries(queryClient, id);
    },
  });
}

export function useRestoreAsset() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.restoreAsset(id),
    onSuccess: (_data, id) => {
      invalidateAssetLifecycleQueries(queryClient, id);
    },
  });
}

export function useAuditEntries(params: import("../../api/types").AuditQueryParams = {}, enabled: boolean = true) {
  return useQuery({
    queryKey: ["audit-entries", params],
    queryFn: () => api.listAudit(params),
    enabled,
    // Keep the current page on screen while a filter or page change
    // loads, instead of flashing the loading state.
    placeholderData: keepPreviousData,
  });
}

// usePreviewInheritMetadata is the ?dryRun=1 half of inherit-metadata: it
// runs the server's eligibility checks and tag planning and returns what
// would be written, without touching the file -- so nothing to invalidate.
export function usePreviewInheritMetadata() {
  return useMutation({
    mutationFn: (id: number) => api.inheritMetadata(id, { dryRun: true }),
  });
}

export function useInheritMetadata() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.inheritMetadata(id),
    onSuccess: (_data, id) => {
      // The endpoint rewrites the file in place and refreshes size/hash/
      // indexing_status on the node (see internal/httpapi's
      // refreshNodeAfterInPlaceWrite) -- re-fetch the asset so the Metadata
      // panel reflects the new file state, not the pre-write one.
      void queryClient.invalidateQueries({ queryKey: ["asset", id] });
      void queryClient.invalidateQueries({ queryKey: ["asset-metadata", id] });
    },
  });
}

export function useUnlinkedCount() {
  return useQuery({
    queryKey: ["unlinked-count"],
    queryFn: async () => {
      const res = await api.listAssets({ unlinkedOnly: true, limit: 1 });
      return res.total;
    },
  });
}

export function useAssetOcr(id: number, enabled: boolean) {
  return useQuery({
    queryKey: ["asset-ocr", id],
    queryFn: async () => {
      try {
        return await api.getAssetOcr(id);
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return null;
        throw error;
      }
    },
    enabled,
  });
}

export function useAssetEnrichment(id: number) {
  return useQuery({
    queryKey: ["asset-enrichment", id],
    queryFn: () => api.getAssetEnrichment(id),
  });
}
