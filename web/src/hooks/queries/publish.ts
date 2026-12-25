import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { MoveToArchiveRequest, PublishOverridesRequest, PublishPreviewAssetsParams } from "../../api/types";

export function useAssetPublish(id: number, enabled: boolean) {
  return useQuery({ queryKey: ["asset-publish", id], queryFn: () => api.getAssetPublish(id), enabled, retry: false });
}

// Admin only; says whether publishing is on at all.
export function usePublishStatus({ enabled }: { enabled: boolean }) {
  return useQuery({ queryKey: ["publish-status"], queryFn: api.getPublishStatus, enabled, retry: false });
}

export function usePublishPreviewAssets(params: PublishPreviewAssetsParams, { enabled }: { enabled: boolean }) {
  return useQuery({
    queryKey: ["publish-preview-assets", params],
    queryFn: () => api.listPublishPreviewAssets(params),
    enabled,
    retry: false,
  });
}

export function useSetPublishOverrides() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: PublishOverridesRequest) => api.setPublishOverrides(body),
    onSettled: () => {
      for (const key of ["assets", "asset", "asset-publish"]) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
    },
  });
}

export function useMoveToArchive(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: MoveToArchiveRequest) => api.moveToArchive(id, body),
    onSettled: () => {
      for (const key of ["assets", "asset", "asset-publish", "lineage"]) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
    },
  });
}
