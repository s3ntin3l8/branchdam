import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listAssets: vi.fn(),
    bulkAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn().mockResolvedValue({ cameraModels: ["Sony A7IV"] }),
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
    ...overrides,
  };
}

describe("AssetListPage bulk metadata edit", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraModels: ["Sony A7IV"] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [makeAsset(1), makeAsset(2)],
      total: 120,
    });
  });

  it("supports select-all-matching across pages and submits filter-based bulk edit", async () => {
    let resolveBulk!: (val: { total: number; succeeded: number; failed: number; errors: [] }) => void;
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
    expect(screen.getByRole("button", { name: "Trash selected" })).toBeDisabled();

    // Open Rating dialog and confirm count is 120.
    await userEvent.click(screen.getByRole("button", { name: "Rating" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("button", { name: "Confirm (120)" })).toBeInTheDocument();

    await userEvent.selectOptions(within(dialog).getByLabelText("Rating"), "4");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm (120)" }));

    // Progress state while request is in flight.
    expect(screen.getByRole("status")).toHaveTextContent("Applying changes to 120 assets…");

    expect(api.bulkAssets).toHaveBeenCalledWith({
      filter: expect.objectContaining({ cameraModel: "Sony A7IV" }),
      operations: { rating: "4" },
    });

    resolveBulk({ total: 120, succeeded: 120, failed: 0, errors: [] });

    await waitFor(() => {
      expect(screen.getByText(/Updated/)).toHaveTextContent("Updated 120 of 120 assets.");
    });

    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("supports Tag, Label, Location, and Inherit metadata toolbar actions with results", async () => {
    vi.mocked(api.bulkAssets).mockResolvedValue({
      total: 1,
      succeeded: 1,
      failed: 0,
      errors: [],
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
      expect(api.bulkAssets).toHaveBeenCalledWith({
        nodeIds: [1],
        operations: { addTags: ["harbour", "sunset"], removeTags: ["draft"] },
      })
    );
    await userEvent.click(await screen.findByRole("button", { name: "Done" }));

    // Re-select photo1.jpg for Label action
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Label" }));
    const labelDialog = await screen.findByRole("dialog");
    await userEvent.selectOptions(within(labelDialog).getByLabelText("Label"), "Red");
    await userEvent.click(within(labelDialog).getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith({
        nodeIds: [1],
        operations: { label: "Red" },
      })
    );
    await userEvent.click(await screen.findByRole("button", { name: "Done" }));

    // Re-select photo1.jpg for Location action
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Location" }));
    await userEvent.type(screen.getByLabelText("Latitude"), "54.3233");
    await userEvent.type(screen.getByLabelText("Longitude"), "10.1228");
    await userEvent.click(screen.getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith({
        nodeIds: [1],
        operations: { location: { lat: 54.3233, lon: 10.1228 } },
      })
    );
    await userEvent.click(await screen.findByRole("button", { name: "Done" }));

    // Re-select photo1.jpg for Inherit metadata action with partial failure result
    vi.mocked(api.bulkAssets).mockResolvedValueOnce({
      total: 1,
      succeeded: 0,
      failed: 1,
      errors: [{ nodeId: 1, error: "asset has no resolved parent edge to inherit from" }],
    });
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Inherit metadata" }));
    await userEvent.click(screen.getByRole("button", { name: "Confirm (1)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith({
        nodeIds: [1],
        operations: { inheritMetadata: true },
      })
    );
    expect(await screen.findByText(/Asset #1: asset has no resolved parent edge to inherit from/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
  });
});
