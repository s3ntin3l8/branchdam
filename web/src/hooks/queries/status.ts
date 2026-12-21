import {
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { ApiError, api } from "../../api/client";

// The smart search status (docs/smart-search.md): whether it is on, whether
// the engine answers, and how far the index is. The asset list hides its
// "Describe it" mode unless it is enabled and configured.
// The smart search worker does not broadcast on SSE as it indexes, so a
// caller showing index progress (the settings status card) passes a
// refetchInterval; the asset list only needs it once per mount.
export function useSmartSearchStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["smart-search-status"],
    queryFn: api.getSmartSearchStatus,
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useTranscribeStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["transcribe-status"],
    queryFn: () => api.getTranscribeStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

// GET /api/v1/llm/status is admin-only; pass enabled: false for a viewer
// who is not an admin.
export function useLLMStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["llm-status"],
    queryFn: () => api.getLLMStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useTestLLMConnection() {
  return useMutation({ mutationFn: () => api.testLLMConnection() });
}

export function useDeleteTranscriptSummary(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.deleteTranscriptSummary(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-transcript"] });
      void queryClient.invalidateQueries({ queryKey: ["llm-status"] });
    },
  });
}

export function useRegenerateTranscriptSummary(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.regenerateTranscriptSummary(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-transcript"] });
      void queryClient.invalidateQueries({ queryKey: ["llm-status"] });
    },
  });
}

export function useAssetTranscript(id: number, enabled: boolean) {
  return useQuery({
    queryKey: ["asset-transcript", id],
    queryFn: async () => {
      try {
        return await api.getAssetTranscript(id);
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return null;
        throw error;
      }
    },
    enabled,
  });
}

export function useOcrStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["ocr-status"],
    queryFn: () => api.getOcrStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useThumbnailStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["thumbnail-status"],
    queryFn: () => api.getThumbnailStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useProcessingHashStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["processing-hash-status"],
    queryFn: () => api.getProcessingHashStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}
