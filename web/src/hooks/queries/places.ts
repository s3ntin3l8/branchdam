import {
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

export function usePlaces() {
  return useQuery({
    queryKey: ["places"],
    queryFn: api.listPlaces,
  });
}

export function useCreatePlace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../../api/types").PlaceInput) => api.createPlace(body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["places"] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useUpdatePlace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: import("../../api/types").PlaceInput }) => api.updatePlace(id, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["places"] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useDeletePlace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deletePlace(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["places"] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}
