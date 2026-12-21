import {
  keepPreviousData,
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

// --- Tag rules (docs/smart-search.md "Tag rules") -------------------------
// "tag-rules" is the rule list; "tag-rule-count" is each saved rule's
// would-match count (its saved preview). "tag-rule-preview" is the editor's
// live preview of unsaved values, and it is in TAG_RULE_QUERY_KEYS too, so
// both a rule write (invalidateTagRuleQueries) and the SSE nudge (a sweep, a
// thumbnail regeneration or another session's edit) refetch every one of
// them, and the preview's thumbnails pick up a regenerated version.
export const TAG_RULE_QUERY_KEYS = ["tag-rules", "tag-rule-count", "tag-rule-suggestions", "tag-rule-preview"] as const;

export function useTagRules() {
  return useQuery({ queryKey: ["tag-rules"], queryFn: api.listTagRules });
}

// useTagRuleCount scores a saved rule (POST /api/v1/tag-rules/{id}/preview).
// updatedAt is in the key so an edit re-scores at once.
export function useTagRuleCount(id: number, updatedAt: number) {
  return useQuery({
    queryKey: ["tag-rule-count", id, updatedAt],
    queryFn: () => api.previewSavedTagRule(id),
    retry: false,
  });
}

// useTagRulePreview scores unsaved editor values. Callers pass debounced
// values, so a burst of keystrokes or slider steps is one request.
export function useTagRulePreview(prompt: string, threshold: number) {
  const trimmed = prompt.trim();
  return useQuery({
    queryKey: ["tag-rule-preview", trimmed, threshold],
    queryFn: () => api.previewTagRule({ prompt: trimmed, threshold }),
    enabled: trimmed !== "",
    retry: false,
    placeholderData: keepPreviousData,
  });
}

function invalidateTagRuleQueries(queryClient: QueryClient) {
  for (const key of [...TAG_RULE_QUERY_KEYS, "tags", "asset-tags"]) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
}

export function useCreateTagRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../../api/types").TagRuleInput) => api.createTagRule(body),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}

export function useUpdateTagRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: import("../../api/types").TagRuleInput }) => api.updateTagRule(id, body),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}

// useTagRuleSuggestions is GET /api/v1/tag-rules/suggestions (admin only:
// callers pass enabled=false for anyone else). While a job runs it polls,
// besides the SSE re-fetch.
export function useTagRuleSuggestions(enabled: boolean) {
  return useQuery({
    queryKey: ["tag-rule-suggestions"],
    queryFn: api.listTagRuleSuggestions,
    enabled,
    refetchInterval: (query) => (query.state.data?.job?.state === "RUNNING" ? 3000 : false),
  });
}

export function useRunTagRuleSuggestions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.runTagRuleSuggestions(),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["tag-rule-suggestions"] });
      void queryClient.invalidateQueries({ queryKey: ["jobs"] });
    },
  });
}

export function useAcceptTagRuleSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (prompt: string) => api.acceptTagRuleSuggestion(prompt),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}

export function useDeleteTagRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deleteTagRule(id),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}
