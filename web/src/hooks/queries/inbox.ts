import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { FileInboxItemRequest } from "../../api/types";
import { ASSET_DETAIL_QUERY_KEYS } from "./asset";

// Admin only (docs/curation.md 5.1).
export function useInbox({ enabled }: { enabled: boolean }) {
  return useQuery({ queryKey: ["inbox"], queryFn: api.listInbox, enabled, retry: false });
}

export type InboxAction = { type: "dismiss" } | { type: "retry" } | ({ type: "file" } & FileInboxItemRequest);

// One mutation per item, so a server error stays on the item that caused it.
export function useInboxAction(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (action: InboxAction) => {
      if (action.type === "dismiss") return api.dismissInboxItem(id);
      if (action.type === "retry") return api.retryInboxItem(id);
      return api.fileInboxItem(id, { as: action.as, originalId: action.originalId });
    },
    onSettled: () => {
      // Filing adds a node and an edge, and must refresh without the SSE stream too.
      for (const key of ["inbox", "assets", "unlinked-count", "asset-facets", "audit-queue", ...ASSET_DETAIL_QUERY_KEYS]) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
    },
  });
}
