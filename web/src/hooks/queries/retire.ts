import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { RetireActionsRequest, RetireCandidate } from "../../api/types";
import { ASSET_DETAIL_QUERY_KEYS } from "./asset";

const PAGE_SIZE = 500;

// Every open candidate: the tabs' counts and the navigation badge need them all.
async function listOpenCandidates(): Promise<RetireCandidate[]> {
  const items: RetireCandidate[] = [];
  let afterId: number | undefined;
  for (;;) {
    const page = await api.listRetire({ limit: PAGE_SIZE, afterId });
    items.push(...page.items);
    if (!page.hasMore || page.nextAfterId === undefined) return items;
    afterId = page.nextAfterId;
  }
}

export function useRetireCandidates({ enabled }: { enabled: boolean }) {
  return useQuery({ queryKey: ["retire"], queryFn: listOpenCandidates, enabled, retry: false });
}

// What moving these candidates to the trash would do; changes nothing. Read
// afresh for every confirmation.
export function useRetireTrashPreview(ids: number[]) {
  return useQuery({
    queryKey: ["retire-preview", ids],
    queryFn: () => api.runRetireActions({ ids, action: "trash", dryRun: true }),
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
  });
}

export function useRetireActions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: RetireActionsRequest) => api.runRetireActions(body),
    onSettled: () => {
      for (const key of ["retire", "assets", "asset-facets", "unlinked-count", ...ASSET_DETAIL_QUERY_KEYS]) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
    },
  });
}
