import {
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

// Companion pairing hooks. All four mutations invalidate the list query
// on success so the SPA's pairings table stays in sync without manual
// refetch. Detail-view reads aren't auto-invalidated -- those are only
// pulled on a direct /companion/pairings/{id} navigation.

export function usePairings(options: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: ["companion-pairings"],
    queryFn: api.listPairings,
    enabled: options.enabled ?? true,
  });
}

export function usePairing(id: number | undefined) {
  return useQuery({
    queryKey: ["companion-pairing", id],
    queryFn: () => api.getPairing(id as number),
    enabled: id !== undefined,
  });
}

export function useCreatePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../../api/types").CreateCompanionPairingRequest) =>
      api.createPairing(input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

export function useRotatePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      input,
    }: {
      id: number;
      input: import("../../api/types").RotateCompanionPairingRequest;
    }) => api.rotatePairing(id, input),
    onSuccess: (_data, vars) => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing", vars.id] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
    },
  });
}

export function useRevokePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.revokePairing(id),
    onSuccess: (_data, id) => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing", id] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
    },
  });
}

export function useDeletePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deletePairing(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

// useRenamePairing invalidates the list so the table label updates in
// place. Credentials are fetched imperatively (not via React Query) so
// each open/close of the show-credentials modal does a fresh audited
// reveal -- see CompanionPairingsPage's handleShowCredentials.
export function useRenamePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      input,
    }: {
      id: number;
      input: import("../../api/types").RenameCompanionPairingRequest;
    }) => api.renamePairing(id, input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

// useUpdatePairing saves a pairing's device-delete default and refreshes the
// list and the audit tail.
export function useUpdatePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      input,
    }: {
      id: number;
      input: import("../../api/types").UpdateCompanionPairingRequest;
    }) => api.updatePairing(id, input),
    onSuccess: (_data, vars) => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing", vars.id] });
    },
  });
}

export function usePairingAudit(id: number | undefined, params: { limit?: number; offset?: number } = {}) {
  return useQuery({
    queryKey: ["companion-pairing-audit", id, params],
    queryFn: () => api.pairingAudit(id as number, params),
    enabled: id !== undefined,
  });
}
