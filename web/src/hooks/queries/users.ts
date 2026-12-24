import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { ApiError, api } from "../../api/client";

export function useMe() {
  return useQuery({ queryKey: ["me"], queryFn: api.me });
}

// useUsers backs the asset list's "uploaded by" column lookup, the
// pairing UI's "Owned by" selector, and the Users administration page.
// /api/v1/users is admin-only and returns 503 in deployments without
// attribution wired; the SPA tolerates that as "empty cache".
export function useUsers(
  params: import("../../api/types").ListUsersParams = {},
  options: { enabled?: boolean; keepPreviousData?: boolean } = {}
) {
  return useQuery({
    queryKey: ["users", params],
    queryFn: () => api.listUsers(params),
    // A search/paging caller keeps showing the last result while the next
    // one loads instead of flashing the loading state on every keystroke.
    placeholderData: options.keepPreviousData ? keepPreviousData : undefined,
    // Non-admins get 403 from this admin-only endpoint, and every 401/403
    // makes Layout re-check /api/v1/me -- callers that can't know the user
    // is an admin must gate on useMe().isAdmin.
    enabled: options.enabled ?? true,
    retry: (failureCount, error) => {
      // 503 = feature disabled, 401/403 = not allowed: retrying can't help
      // and only repeats the console noise / auth-error banner.
      if (error instanceof ApiError && [401, 403, 503].includes(error.status)) return false;
      return failureCount < 2;
    },
  });
}

export function useCreateUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../../api/types").CreateUserInput) => api.createUser(input),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useAdminResetPassword() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.adminResetPassword(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useDisableUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.disableUser(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
      // The pairing list shows each device owner's disabled state.
      queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

export function useEnableUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.enableUser(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
      // The pairing list shows each device owner's disabled state.
      queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

export function useUpdateUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ userId, input }: { userId: number; input: import("../../api/types").UpdateUserInput }) =>
      api.updateUser(userId, input),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useRevokeUserSessions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.revokeUserSessions(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

// useMfaDisable removes the caller's own TOTP factor (password + current
// code). /me carries mfaEnabled, so it is re-fetched on success.
export function useMfaDisable() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: api.mfaDisable,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

// usePats lists the caller's personal access tokens, revoked ones
// included. Every signed-in user has their own list.
export function usePats() {
  return useQuery({
    queryKey: ["pats"],
    queryFn: () => api.listPats({ limit: 200 }),
    retry: (failureCount, error) => {
      if (error instanceof ApiError && [401, 403, 404].includes(error.status)) return false;
      return failureCount < 2;
    },
  });
}

export function useCreatePat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: api.createPat,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["pats"] });
    },
  });
}

export function useRevokePat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.revokePat(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["pats"] });
    },
  });
}

export function useAudit(params: import("../../api/types").AuditQueryParams = {}) {
  return useQuery({
    queryKey: ["audit", params],
    queryFn: () => api.listAudit(params),
  });
}
