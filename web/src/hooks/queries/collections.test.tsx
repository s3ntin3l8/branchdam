import { renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { api } from "../../api/client";
import { MAX_COLLECTION_ITEM_IDS, useUpdateCollectionItems } from "./collections";

describe("useUpdateCollectionItems", () => {
  it("refuses a confirmed change that would take more than one request", async () => {
    const send = vi.spyOn(api, "updateCollectionItems");
    const client = new QueryClient();
    const { result } = renderHook(() => useUpdateCollectionItems(), {
      wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
    });
    const nodeIds = Array.from({ length: MAX_COLLECTION_ITEM_IDS + 1 }, (_, i) => i + 1);
    await expect(result.current.mutateAsync({ id: 1, action: "add", nodeIds, token: "t" })).rejects.toThrow("at most 500");
    expect(send).not.toHaveBeenCalled();
  });
});
