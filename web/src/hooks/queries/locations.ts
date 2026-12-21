import {
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

export function useAssetLocation(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-location", id],
    queryFn: () => api.getAssetLocation(id as number),
    enabled: id !== undefined,
  });
}

export function usePutAssetLocation(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ lat, lon }: { lat: number; lon: number }) => api.putAssetLocation(id, lat, lon),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-location", id] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

// The asset's pending location suggestion; pass null to stay idle.
export function useAssetLocationSuggestion(id: number | null) {
  return useQuery({
    queryKey: ["asset-location-suggestion", id],
    queryFn: () => api.getAssetLocationSuggestion(id as number),
    enabled: id !== null,
  });
}

export function useDeleteAssetLocation(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.deleteAssetLocation(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-location", id] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useLocationFacets() {
  return useQuery({
    queryKey: ["locations"],
    queryFn: api.listLocations,
  });
}
