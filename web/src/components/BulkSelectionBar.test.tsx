import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi, beforeEach } from "vitest";
import BulkSelectionBar from "./BulkSelectionBar";
import { api } from "../api/client";
import type { BulkAssetsResponse } from "../api/types";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ...actual,
    api: {
      ...actual.api,
      bulkAssets: vi.fn(),
    },
  };
});

vi.mock("../hooks/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../hooks/queries")>();
  return {
    ...actual,
    useMe: vi.fn(() => ({ data: { isAdmin: true } })),
    useUpdateCollectionItems: vi.fn(() => ({
      isPending: false,
      isError: false,
      error: null,
      variables: undefined,
      reset: vi.fn(),
      mutate: vi.fn(),
    })),
  };
});

function renderBar(selectedIds: number[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <BulkSelectionBar
        selectedCount={selectedIds.length}
        totalMatching={selectedIds.length}
        selectAllMatching={false}
        selectedIds={selectedIds}
        currentFilter={{}}
        collectionLoading={false}
        resolveMatchingIds={async () => selectedIds}
        onRemoveFromCollection={vi.fn()}
        batchError={null}
        onSelectAllMatching={vi.fn()}
        onClearSelection={vi.fn()}
        onTrashSelected={vi.fn()}
      />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("BulkSelectionBar unmount abort", () => {
  it("aborts the in-flight AbortController and stops subsequent batches on unmount", async () => {
    let capturedSignal: AbortSignal | undefined;
    let resolveFirstBatch!: (value: BulkAssetsResponse) => void;

    vi.mocked(api.bulkAssets).mockImplementationOnce((_payload, signal) => {
      capturedSignal = signal;
      return new Promise<BulkAssetsResponse>((resolve) => {
        resolveFirstBatch = resolve;
      });
    });

    const { unmount } = renderBar([1, 2]);

    fireEvent.click(screen.getByRole("button", { name: "Rating" }));
    fireEvent.click(screen.getByRole("button", { name: /Confirm/i }));

    await waitFor(() => expect(api.bulkAssets).toHaveBeenCalledTimes(1));
    expect(capturedSignal).toBeDefined();
    expect(capturedSignal!.aborted).toBe(false);

    unmount();

    expect(capturedSignal!.aborted).toBe(true);

    resolveFirstBatch({
      total: 1,
      succeeded: 1,
      failed: 0,
      errors: [],
      hasMore: true,
      nextAfterId: 1,
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(api.bulkAssets).toHaveBeenCalledTimes(1);
  });
});
