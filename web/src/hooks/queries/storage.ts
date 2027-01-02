import { useEffect } from "react";
import {
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

export function useStartScan() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof api.startScan>[0]) => api.startScan(input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["progress"] });
      // A started scan is a new row on the Ingest Jobs page.
      void queryClient.invalidateQueries({ queryKey: ["jobs"] });
    },
  });
}

// A folder drop uploads hundreds of files back to back; refreshing the list,
// badge and health after EACH one refetches them N times. Coalesce into one
// trailing refresh once the burst goes quiet.
const UPLOAD_REFRESH_DELAY_MS = 750;
let uploadRefreshTimer: ReturnType<typeof setTimeout> | null = null;
let activeUploadHooks = 0;

function clearUploadRefreshTimer() {
  if (uploadRefreshTimer) {
    clearTimeout(uploadRefreshTimer);
    uploadRefreshTimer = null;
  }
}

function scheduleUploadRefresh(queryClient: QueryClient) {
  clearUploadRefreshTimer();
  uploadRefreshTimer = setTimeout(() => {
    uploadRefreshTimer = null;
    void queryClient.invalidateQueries({ queryKey: ["assets"] });
    void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
    void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
  }, UPLOAD_REFRESH_DELAY_MS);
}

export function useUploadFile() {
  const queryClient = useQueryClient();
  useEffect(() => {
    activeUploadHooks += 1;
    return () => {
      activeUploadHooks -= 1;
      if (activeUploadHooks === 0) {
        clearUploadRefreshTimer();
      }
    };
  }, []);
  return useMutation({
    mutationFn: ({
      file,
      options,
      onProgress,
      signal,
    }: {
      file: File;
      options?: import("../../api/types").UploadOptions;
      onProgress?: (event: import("../../api/types").UploadProgressEvent) => void;
      signal?: AbortSignal;
    }) => api.uploadFile(file, options, onProgress, signal),
    onSuccess: () => scheduleUploadRefresh(queryClient),
  });
}

export function useProgress(limit = 10) {
  return useQuery({
    queryKey: ["progress", limit],
    queryFn: () => api.listProgress(limit),
    // useEventStream (SSE) invalidates this query on every server-side
    // nudge, so polling is just a safety net for the case the connection
    // dropped without the browser noticing yet.
    refetchInterval: 15_000,
  });
}

export function useStorageHealth() {
  return useQuery({
    queryKey: ["storage-health"],
    queryFn: api.getStorageHealth,
    refetchInterval: 10_000,
  });
}

export function useStorageLocationStats(id: number, enabled = true) {
  return useQuery({
    queryKey: ["storage-health", "location-stats", id],
    queryFn: () => api.getStorageLocationStats(id),
    enabled,
  });
}

// usePruneCache backs both the Storage Health page's location-level purge
// control and AssetDetailPage's per-asset [Purge Cache] action -- same
// endpoint, the caller decides dry-run vs. execute and whether to narrow
// via nodeIds. Invalidated on success rather than waiting for the next SSE
// nudge (useEventStream also refreshes "storage-health", but only when the
// server broadcasts one), so a caller that needs the fresh count right away
// doesn't depend on that.
export function usePruneCache() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../../api/types").PruneRequest) => api.pruneCache(input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
      void queryClient.invalidateQueries({ queryKey: ["asset"] });
    },
  });
}

// usePutStorageLocation backs LocationGaugeCard's inline edit form. Success
// invalidates storage-health (the page reads it directly) and
// storage-locations (used elsewhere for the manual-scan target picker,
// which enabled:false ought to exclude a location from as soon as it's set).
export function usePutStorageLocation() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: number; input: import("../../api/types").PutStorageLocationRequest }) =>
      api.putStorageLocation(id, input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
      void queryClient.invalidateQueries({ queryKey: ["storage-locations"] });
    },
  });
}

export function useDeleteAgentTelemetry() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (agentId: string) => api.deleteAgentTelemetry(agentId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
    },
  });
}

export function useJobs(params: import("../../api/types").JobsQueryParams = {}) {
  return useQuery({
    queryKey: ["jobs", params],
    queryFn: () => api.listJobs(params),
    refetchInterval: 15_000,
  });
}

export function useUploads() {
  return useQuery({
    queryKey: ["uploads"],
    queryFn: () => api.listUploads(),
    refetchInterval: 15_000,
  });
}

export function useImports() {
  return useQuery({
    queryKey: ["imports"],
    queryFn: () => api.listImports(),
    refetchInterval: 5_000,
  });
}

export function useDismissImport() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof api.deleteImport>[0]) => api.deleteImport(input),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["imports"] }),
  });
}

export function useCancelJob() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.cancelJob(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["jobs"] });
      void queryClient.invalidateQueries({ queryKey: ["progress"] });
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
    },
  });
}
