import {
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

export function useConfig() {
  return useQuery({ queryKey: ["config"], queryFn: api.config });
}

export function usePathRewrites() {
  return useQuery({ queryKey: ["path-rewrites"], queryFn: api.listPathRewrites });
}

export function useStorageLocations() {
  return useQuery({ queryKey: ["storage-locations"], queryFn: api.listStorageLocations });
}

export function useSettings(options: { enabled?: boolean } = {}) {
  return useQuery({ queryKey: ["settings"], queryFn: api.getSettings, enabled: options.enabled ?? true });
}

// A settings write can change almost anything a request handler reads
// (internal/httpapi's Server.cfg() resolves live), so a successful PUT
// invalidates every query whose data could depend on it -- mirroring
// invalidateEdgeReviewQueries's "the write's blast radius, not just the
// resource that was written" shape below.
export function invalidateSettingsQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: ["settings"] });
  void queryClient.invalidateQueries({ queryKey: ["config"] });
  void queryClient.invalidateQueries({ queryKey: ["path-rewrites"] });
  void queryClient.invalidateQueries({ queryKey: ["storage-locations"] });
  void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
}

export function usePutSettings() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../../api/types").PutSettingsRequest) => api.putSettings(input),
    onSuccess: (_data, input) => {
      invalidateSettingsQueries(queryClient);
      // The model list is read from the saved endpoint, key and on/off
      // switch, so a save or revert of any of them makes it stale.
      const keys = [...Object.keys(input.set ?? {}), ...(input.unset ?? [])];
      if (keys.some((k) => LLM_ENDPOINT_KEYS.includes(k))) {
        void queryClient.invalidateQueries({ queryKey: LLM_MODELS_QUERY_KEY });
      }
    },
  });
}

export const LLM_MODELS_QUERY_KEY = ["llm-models"] as const;
const LLM_ENDPOINT_KEYS = ["llm.baseUrl", "llm.apiKey", "llm.enabled"];

// useRestartServer backs both the Settings page's "Restart server" card and
// the Storage Health page's conditional "Restart to apply" button -- same
// mutation, same POST /api/v1/restart. The server is briefly unreachable
// immediately after this resolves (see internal/httpapi/restart.go's
// restartGraceDelay and cmd/branchdam's re-exec), so onSuccess deliberately
// just invalidates the same broad set usePutSettings does rather than
// polling: useStorageHealth's existing 10s refetchInterval and the default
// retry/refetch-on-focus behavior are what actually bring the pages back
// once the process is listening again.
export function useRestartServer() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.postRestart(),
    onSuccess: () => invalidateSettingsQueries(queryClient),
  });
}

export function useSettingsLUTs() {
  return useQuery({
    queryKey: ["settings", "luts"],
    queryFn: () => api.listSettingsLUTs(),
  });
}

export function useUploadSettingsLUT() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ profile, file, camera = "" }: { profile: string; file: File; camera?: string }) =>
      api.uploadSettingsLUT(profile, file, camera),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["settings", "luts"] });
      void qc.invalidateQueries({ queryKey: ["thumbnail-status"] });
    },
  });
}

export function useDeleteSettingsLUT() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ profile, camera = "" }: { profile: string; camera?: string }) => api.deleteSettingsLUT(profile, camera),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["settings", "luts"] });
      void qc.invalidateQueries({ queryKey: ["thumbnail-status"] });
    },
  });
}
