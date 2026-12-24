import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset } from "../api/types";
import { mockAssetFacets } from "../test/assetFacets";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    bulkAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    deleteAsset: vi.fn(),
    restoreAsset: vi.fn(),
  },
}));

function renderPage(initialEntry = "/assets?cameraModel=Sony+A7IV") {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>
  );
}

function makeAsset(id: number, overrides: Partial<Asset> = {}): Asset {
  return {
    id,
    nodeUuid: `uuid-${id}`,
    filePath: `/scratch/photo${id}.jpg`,
    fileName: `photo${id}.jpg`,
    fileExt: ".jpg",
    sizeBytes: 2048,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    cameraModel: "Sony A7IV",
    thumbState: "READY",
    orphanedCompanion: false,
    ...overrides,
  };
}

describe("AssetListPage bulk metadata edit", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets({ cameraModels: ["Sony A7IV"] }));
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [makeAsset(1), makeAsset(2)],
      total: 120,
    });
  });

  it("supports select-all-matching across pages and submits filter-based bulk edit", async () => {
    let resolveBulk!: (val: { total: number; succeeded: number; failed: number; errors: []; hasMore: boolean; nextAfterId?: number }) => void;
    vi.mocked(api.bulkAssets).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveBulk = resolve;
        })
    );

    renderPage();
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    expect(screen.getByText("2 selected")).toBeInTheDocument();

    const selectAllMatchingBtn = screen.getByRole("button", { name: "Select all 120 matching" });
    await userEvent.click(selectAllMatchingBtn);
    expect(screen.getByText("All 120 matching selected")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Trash selected" })).toBeEnabled();
    // Individual row checkboxes are disabled while select-all-matching is active.
    expect(screen.getByRole("checkbox", { name: "Select photo1.jpg" })).toBeDisabled();

    // Open Rating dialog and confirm count is 120.
    await userEvent.click(screen.getByRole("button", { name: "Rating" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("button", { name: "Confirm (120)" })).toBeInTheDocument();

    await userEvent.selectOptions(within(dialog).getByLabelText("Rating"), "4");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm (120)" }));

    // Progress state while request is in flight.
    expect(screen.getByRole("status")).toHaveTextContent("Applying changes to 120 assets…");
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeInTheDocument();

    expect(api.bulkAssets).toHaveBeenCalledWith(
      {
        filter: expect.objectContaining({ cameraModel: "Sony A7IV" }),
        operations: { rating: "4" },
      },
      expect.any(AbortSignal)
    );

    resolveBulk({ total: 120, succeeded: 120, failed: 0, errors: [], hasMore: false });

    await waitFor(() => {
      expect(screen.getByText(/Updated/)).toHaveTextContent("Updated 120 of 120 assets.");
    });

    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("loops across cursor-paginated batches and allows cancelling mid-flight", async () => {
    vi.mocked(api.bulkAssets)
      .mockResolvedValueOnce({
        total: 100,
        succeeded: 100,
        failed: 0,
        errors: [],
        hasMore: true,
        nextAfterId: 500,
      })
      .mockResolvedValueOnce({
        total: 20,
        succeeded: 19,
        failed: 1,
        errors: [{ nodeId: 520, error: "asset not found" }],
        hasMore: false,
      });

    renderPage();
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Rating" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm (120)" }));

    await waitFor(() => {
      expect(screen.getByText(/Updated/)).toHaveTextContent("Updated 119 of 120 assets.");
    });
    expect(api.bulkAssets).toHaveBeenNthCalledWith(
      2,
      {
        filter: expect.objectContaining({ cameraModel: "Sony A7IV" }),
        afterId: 500,
        operations: { rating: "5" },
      },
      expect.any(AbortSignal)
    );
    await userEvent.click(screen.getByRole("button", { name: "Done" }));

    // Now test cancelling an in-flight request via the Cancel button.
    vi.mocked(api.bulkAssets).mockImplementationOnce(
      (_body, signal) =>
        new Promise((_resolve, reject) => {
          signal?.addEventListener("abort", () => {
            reject(new DOMException("Aborted", "AbortError"));
          });
        })
    );

    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Rating" }));
    const cancelDialog = await screen.findByRole("dialog");
    await userEvent.click(within(cancelDialog).getByRole("button", { name: "Confirm (1)" }));
    await userEvent.click(await within(cancelDialog).findByRole("button", { name: "Cancel" }));

    expect(await screen.findByText(/Bulk edit cancelled\./)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
  });

  it("supports Tag, Label, Location, and Inherit metadata toolbar actions with results", async () => {
    vi.mocked(api.bulkAssets).mockResolvedValue({
      total: 1,
      succeeded: 1,
      failed: 0,
      errors: [],
      hasMore: false,
    });

    renderPage("/assets");
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    // Select one asset on page.
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));

    // Tag action
    await userEvent.click(screen.getByRole("button", { name: "Tag" }));
    await userEvent.type(screen.getByLabelText("Add tags (comma-separated)"), "harbour, sunset");
    await userEvent.type(screen.getByLabelText("Remove tags (comma-separated)"), "draft");
    await userEvent.click(screen.getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith(
        {
          nodeIds: [1],
          operations: { addTags: ["harbour", "sunset"], removeTags: ["draft"] },
        },
        expect.any(AbortSignal)
      )
    );
    await userEvent.click(await screen.findByRole("button", { name: "Done" }));

    // Re-select photo1.jpg to set, then clear, pick / reject.
    for (const [choice, value] of [["Reject", "reject"], ["Clear user choice", ""]]) {
      await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
      await userEvent.click(screen.getByRole("button", { name: "Pick / reject" }));
      const pickDialog = await screen.findByRole("dialog");
      await userEvent.click(within(pickDialog).getByRole("radio", { name: choice }));
      await userEvent.click(within(pickDialog).getByRole("button", { name: "Confirm (1)" }));
      await waitFor(() =>
        expect(api.bulkAssets).toHaveBeenLastCalledWith({ nodeIds: [1], operations: { pick: value } }, expect.any(AbortSignal))
      );
      await userEvent.click(await screen.findByRole("button", { name: "Done" }));
    }

    // Re-select photo1.jpg for Label action
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Label" }));
    const labelDialog = await screen.findByRole("dialog");
    await userEvent.selectOptions(within(labelDialog).getByLabelText("Label"), "Red");
    await userEvent.click(within(labelDialog).getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith(
        {
          nodeIds: [1],
          operations: { label: "Red" },
        },
        expect.any(AbortSignal)
      )
    );
    await userEvent.click(await screen.findByRole("button", { name: "Done" }));

    // Re-select photo1.jpg for Location action
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Location" }));
    await userEvent.type(screen.getByLabelText("Latitude"), "54.3233");
    await userEvent.type(screen.getByLabelText("Longitude"), "10.1228");
    await userEvent.click(screen.getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith(
        {
          nodeIds: [1],
          operations: { location: { lat: 54.3233, lon: 10.1228 } },
        },
        expect.any(AbortSignal)
      )
    );
    await userEvent.click(await screen.findByRole("button", { name: "Done" }));

    // Re-select photo1.jpg for Inherit metadata action with partial failure result
    vi.mocked(api.bulkAssets).mockResolvedValueOnce({
      total: 1,
      succeeded: 0,
      failed: 1,
      errors: [{ nodeId: 1, error: "asset has no resolved parent edge to inherit from" }],
      hasMore: false,
    });
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Inherit metadata" }));
    await userEvent.click(screen.getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith(
        {
          nodeIds: [1],
          operations: { inheritMetadata: true },
        },
        expect.any(AbortSignal)
      )
    );
    expect(await screen.findByText(/Asset #1: asset has no resolved parent edge to inherit from/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
  });

  it("edit text fields sends only touched fields and an empty string for Clear", async () => {
    vi.mocked(api.bulkAssets).mockResolvedValue({ total: 1, succeeded: 1, failed: 0, errors: [], hasMore: false });
    renderPage("/assets");
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Edit text fields" }));
    const dialog = await screen.findByRole("dialog");

    // Nothing touched: refused, nothing sent.
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm (1)" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("at least one field");
    expect(api.bulkAssets).not.toHaveBeenCalled();

    await userEvent.type(within(dialog).getByLabelText("Creator"), "Ada Lovelace");
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "Clear Copyright" }));
    expect(within(dialog).getByRole("status")).toHaveTextContent("Creator, Copyright (clear) on 1 asset");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith(
        { nodeIds: [1], operations: { creator: "Ada Lovelace", copyright: "" } },
        expect.any(AbortSignal)
      )
    );
  });

  it("disables the header select-all checkbox while selectAllMatching is active", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));

    expect(screen.getByRole("checkbox", { name: "Select all on this page" })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "Select photo1.jpg" })).toBeDisabled();
    expect(screen.getByText(/use Clear to change selection/i)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Clear" }));
    expect(screen.getByRole("checkbox", { name: "Select all on this page" })).toBeEnabled();
  });

  it("shows partial updated counts alongside the error when a later page fails", async () => {
    vi.mocked(api.bulkAssets)
      .mockResolvedValueOnce({
        total: 50,
        succeeded: 50,
        failed: 0,
        errors: [],
        hasMore: true,
        nextAfterId: 50,
      })
      .mockRejectedValueOnce(new Error("page 2 network failure"));

    renderPage();
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Rating" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.selectOptions(within(dialog).getByLabelText("Rating"), "4");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm (120)" }));

    expect(await screen.findByText(/Bulk edit failed: page 2 network failure/)).toBeInTheDocument();
    expect(screen.getByText(/Updated/)).toHaveTextContent("Updated 50 of 50 assets.");
  });

  it("forwards hasMetadataConflicts in bulk filter and clears selectedIds on select-all-matching", async () => {
    vi.mocked(api.bulkAssets).mockResolvedValue({
      total: 120,
      succeeded: 120,
      failed: 0,
      errors: [],
      hasMore: false,
    });

    renderPage("/assets?hasMetadataConflicts=true");
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));

    // Export menu shows selected (1) before select-all-matching.
    await userEvent.click(screen.getByRole("button", { name: /Export/ }));
    expect(screen.getByRole("menuitem", { name: /CSV — selected \(1\)/ })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Export/ }));

    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));

    // Entering select-all-matching clears selectedIds so ExportMetadataMenu no longer offers selected (1).
    await userEvent.click(screen.getByRole("button", { name: /Export/ }));
    expect(screen.queryByRole("menuitem", { name: /selected \(1\)/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Export/ }));

    await userEvent.click(screen.getByRole("button", { name: "Label" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.selectOptions(within(dialog).getByLabelText("Label"), "Red");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm (120)" }));

    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith(
        {
          filter: expect.objectContaining({ hasMetadataConflicts: true }),
          operations: { label: "Red" },
        },
        expect.any(AbortSignal)
      )
    );
  });

  it("trashes all resolved matching assets when select-all-matching is active", async () => {
    const pageAssets = Array.from({ length: 50 }, (_, i) => makeAsset(i + 1));
    const allAssets = Array.from({ length: 120 }, (_, i) => makeAsset(i + 1));
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      const offset = params?.offset ?? 0;
      const limit = params?.limit ?? 50;
      return {
        assets: allAssets.slice(offset, offset + limit),
        total: 120,
      };
    });
    vi.mocked(api.deleteAsset).mockResolvedValue({ ok: true });

    renderPage();
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Trash selected" }));

    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("trash all 120 matching assets");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm Trash" }));

    await waitFor(() => expect(api.deleteAsset).toHaveBeenCalledTimes(120));
    expect(api.deleteAsset).toHaveBeenNthCalledWith(1, 1);
    expect(api.deleteAsset).toHaveBeenNthCalledWith(120, 120);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(pageAssets).toHaveLength(50);
  });

  it("trashes nothing and shows the error when resolveMatchingIds fails", async () => {
    const pageAssets = [makeAsset(1), makeAsset(2)];
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      if (params?.limit === 500) {
        return { assets: [makeAsset(1)], total: 121 };
      }
      return { assets: pageAssets, total: 120 };
    });
    vi.mocked(api.deleteAsset).mockReset();

    renderPage();
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Trash selected" }));

    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm Trash" }));

    expect(
      await within(dialog).findByText(/The matching selection changed while reading asset IDs\. Try again\./),
    ).toBeInTheDocument();
    expect(api.deleteAsset).not.toHaveBeenCalled();
  });

  it("skips MISSING assets when trashing all matching assets", async () => {
    const allAssets = [
      makeAsset(1),
      makeAsset(2, { lifecycleState: "MISSING" }),
      ...Array.from({ length: 58 }, (_, i) => makeAsset(i + 3)),
    ];
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      const offset = params?.offset ?? 0;
      const limit = params?.limit ?? 50;
      return {
        assets: allAssets.slice(offset, offset + limit),
        total: 60,
      };
    });
    vi.mocked(api.deleteAsset).mockResolvedValue({ ok: true });

    renderPage();
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Trash selected" }));

    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm Trash" }));

    await waitFor(() => expect(api.deleteAsset).toHaveBeenCalledTimes(59));
    expect(api.deleteAsset).not.toHaveBeenCalledWith(2);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });
});
