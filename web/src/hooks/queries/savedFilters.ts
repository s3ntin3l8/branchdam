import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { CreateSavedFilterInput, RenameSavedFilterInput } from "../../api/types";

export const SAVED_FILTERS_QUERY_KEY = ["saved-filters"] as const;

export function useSavedFilters({ enabled = true }: { enabled?: boolean } = {}) {
  return useQuery({ queryKey: SAVED_FILTERS_QUERY_KEY, queryFn: api.listSavedFilters, enabled });
}

export function useCreateSavedFilter() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateSavedFilterInput) => api.createSavedFilter(body),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: SAVED_FILTERS_QUERY_KEY }),
  });
}

export function useRenameSavedFilter() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: RenameSavedFilterInput }) => api.renameSavedFilter(id, body),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: SAVED_FILTERS_QUERY_KEY }),
  });
}

export function useDeleteSavedFilter() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deleteSavedFilter(id),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: SAVED_FILTERS_QUERY_KEY }),
  });
}
