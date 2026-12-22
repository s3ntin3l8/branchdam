import { useEffect } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api, ApiError } from "../api/client";
import type { Asset, SmartSearchStatus } from "../api/types";
import { mockAssetFacets } from "../test/assetFacets";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn(),
    listUsers: vi.fn(),
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn(),
    getAssetMetadata: vi.fn(),
    getAssetStack: vi.fn(),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn(),
    listLocations: vi.fn(),
    listTags: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    deleteAsset: vi.fn(),
    restoreAsset: vi.fn(),
  },
  ApiError: class ApiError extends Error {
    status: number;
    constructor(status: number, message: string) {
      super(message);
      this.status = status;
    }
  },
}));

const ON: SmartSearchStatus = {
  enabled: true,
  configured: true,
  reachable: true,
  model: "ViT-B-32__openai",
  reindexing: false,
  indexed: 10,
  backlog: 0,
  failed: 0,
  skipped: 0,
};

const current = { search: "" };
function LocationProbe() {
  const { search } = useLocation();
  useEffect(() => {
    current.search = search;
  }, [search]);
  return null;
}

function renderAt(path: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>
        <AssetListPage />
        <LocationProbe />
      </MemoryRouter>
    </QueryClientProvider>
  );
}

function asset(overrides: Partial<Asset>): Asset {
  return {
    id: 1,
    nodeUuid: "uuid-1",
    filePath: "/scratch/photo1.jpg",
    fileName: "photo1.jpg",
    fileExt: ".jpg",
    sizeBytes: 2048,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
    ...overrides,
  };
}

const params = () => new URLSearchParams(current.search);

beforeEach(() => {
  vi.clearAllMocks();
  current.search = "";
  vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
  vi.mocked(api.getSmartSearchStatus).mockResolvedValue(ON);
  vi.mocked(api.getAssetMetadata).mockResolvedValue({ metadata: [] });
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
  vi.mocked(api.listAssets).mockResolvedValue({ assets: [asset({})], total: 1 });
  vi.mocked(api.listUsers).mockResolvedValue({ users: [], total: 0 });
  vi.mocked(api.listLocations).mockResolvedValue({ countries: [], cities: [], places: [] });
  vi.mocked(api.listTags).mockResolvedValue({ tags: [] });
});

afterEach(() => {
  vi.useRealTimers();
  localStorage.clear();
});

describe("AssetListPage quality", () => {
  it("restores quality sort and the minimum from the URL, then updates them and resets paging", async () => {
    renderAt("/assets?sort=quality&minQuality=73&page=2");
    await screen.findByText("/scratch/photo1.jpg");
    const sort = screen.getByLabelText("Sort");
    expect(sort).toHaveValue("quality");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ sort: "quality", minQuality: 73, offset: 50 }))
    );

    await userEvent.click(screen.getByRole("button", { name: "Quality ≥ 73" }));
    const minimum = screen.getByLabelText("Minimum quality");
    expect(minimum).toHaveValue("73");
    await userEvent.selectOptions(minimum, "80");
    expect(params().get("minQuality")).toBe("80");
    expect(params().get("page")).toBe("1");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ sort: "quality", minQuality: 80, offset: 0 }))
    );

    await userEvent.keyboard("{Escape}");
    await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
    expect(params().get("minQuality")).toBeNull();
    expect(params().get("sort")).toBe("quality");
    expect(screen.queryByRole("button", { name: "Remove minimum quality filter" })).not.toBeInTheDocument();
    await userEvent.selectOptions(sort, "name_asc");
    expect(params().get("sort")).toBe("name_asc");
    await userEvent.selectOptions(sort, "quality");
    expect(params().get("sort")).toBe("quality");
  });

  it("keeps the active quality sort and removable filter when smart search is off", async () => {
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ ...ON, enabled: false, reachable: false });
    renderAt("/assets?sort=quality&minQuality=80&page=2");
    await screen.findByText("/scratch/photo1.jpg");
    expect(screen.getByLabelText("Sort")).toHaveValue("quality");
    expect(screen.queryByLabelText("Minimum quality")).not.toBeInTheDocument();
    expect(screen.getByText("Quality ≥ 80")).toBeInTheDocument();
    expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ sort: "quality", minQuality: 80, offset: 50 }));
    expect(api.getAssetMetadata).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Remove minimum quality filter" }));
    expect(params().get("minQuality")).toBeNull();
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ sort: "quality", minQuality: undefined, offset: 0 }))
    );
    await userEvent.selectOptions(screen.getByLabelText("Sort"), "newest");
    expect(screen.queryByRole("option", { name: "Best quality first" })).not.toBeInTheDocument();
  });

  it.each([
    { enabled: false, configured: true },
    { enabled: true, configured: false },
  ])("hides quality controls without an active URL when status is %o", async (status) => {
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ ...ON, ...status, reachable: false });
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");
    await act(async () => {});
    expect(screen.queryByRole("option", { name: "Best quality first" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Minimum quality")).not.toBeInTheDocument();
  });

  it("reads the badge from the listed score without per-asset metadata requests", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [asset({ qualityScore: 0 }), asset({ id: 2, filePath: "/scratch/photo2.jpg" })],
      total: 2,
    });
    renderAt("/assets");
    expect(await screen.findByText("Quality 0/100")).toBeInTheDocument();
    await act(async () => {});
    const unscored = screen.getByRole("row", { name: /photo2\.jpg/ });
    expect(within(unscored).queryByText(/^Quality /)).not.toBeInTheDocument();
    expect(api.getAssetMetadata).not.toHaveBeenCalled();
  });

  it("shows no badge while smart search is disabled", async () => {
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ ...ON, enabled: false, reachable: false });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [asset({ qualityScore: 93.8 })], total: 1 });
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");
    await act(async () => {});
    expect(screen.queryByText(/^Quality /)).not.toBeInTheDocument();
  });

  it("shows the score once, in the column, when the Quality column is on", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [asset({ qualityScore: 93.8 })], total: 1 });
    renderAt("/assets");
    expect(await screen.findByText("Quality 93.8/100")).toBeInTheDocument();
    await userEvent.click(await screen.findByRole("button", { name: "Columns" }));
    await userEvent.click(await screen.findByRole("checkbox", { name: "Quality" }));
    await waitFor(() => expect(screen.queryByText("Quality 93.8/100")).not.toBeInTheDocument());
    expect(screen.getAllByText("93.8")).toHaveLength(1);
  });

  it("shows an expanded version's score once, in the column, with no inline badge", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [asset({ stackCount: 1 })], total: 1 });
    vi.mocked(api.getAssetStack).mockResolvedValue({
      assets: [asset({ id: 2, fileName: "photo1_edit.jpg", filePath: "/scratch/photo1_edit.jpg", qualityScore: 93.8 })],
    });
    renderAt("/assets");
    await userEvent.click(await screen.findByRole("button", { name: "Columns" }));
    await userEvent.click(await screen.findByRole("checkbox", { name: "Quality" }));
    await userEvent.click(await screen.findByRole("button", { name: /versions? of photo1\.jpg/ }));
    expect(await screen.findByText("/scratch/photo1_edit.jpg")).toBeInTheDocument();
    expect(screen.getAllByText("93.8")).toHaveLength(1);
    expect(screen.queryByText(/^Quality \d/)).not.toBeInTheDocument();
    expect(api.getAssetMetadata).not.toHaveBeenCalled();
  });
});

describe("AssetListPage describe-it search", () => {
  it("hides the search mode toggle while smart search is off", async () => {
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ ...ON, enabled: false, reachable: false });
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");
    await waitFor(() => expect(api.getSmartSearchStatus).toHaveBeenCalled());
    await act(async () => {});
    expect(screen.queryByRole("group", { name: "Search mode" })).not.toBeInTheDocument();
  });

  it("hides the toggle when smart search has no ML service URL", async () => {
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ ...ON, configured: false, reachable: false });
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");
    await waitFor(() => expect(api.getSmartSearchStatus).toHaveBeenCalled());
    await act(async () => {});
    expect(screen.queryByRole("group", { name: "Search mode" })).not.toBeInTheDocument();
  });

  it("sends a described search as smart (debounced) and keeps it in the URL", async () => {
    renderAt("/assets?page=2");
    const group = await screen.findByRole("group", { name: "Search mode" });
    expect(within(group).getByRole("button", { name: "Words" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(within(group).getByRole("button", { name: "Describe it" }));
    expect(within(group).getByRole("button", { name: "Describe it" })).toHaveAttribute("aria-pressed", "true");

    vi.useFakeTimers({ shouldAdvanceTime: true });
    fireEvent.change(screen.getByLabelText("Search"), { target: { value: "red car" } });
    // Not committed before the debounce.
    expect(params().get("smart")).toBeNull();
    await act(async () => {
      vi.advanceTimersByTime(400);
    });
    vi.useRealTimers();

    await waitFor(() => expect(params().get("smart")).toBe("red car"));
    expect(params().get("q")).toBeNull();
    expect(params().get("page")).toBe("1");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(
        expect.objectContaining({ smart: "red car", q: undefined, sort: "relevance", offset: 0 })
      )
    );
    // The sort select follows the server's default with smart.
    expect(screen.getByLabelText("Sort")).toHaveValue("relevance");
  });

  it("restores the describe-it mode from ?smart= and carries the text over when switching", async () => {
    renderAt("/assets?smart=sunset");
    const input = await screen.findByLabelText("Search");
    expect(input).toHaveValue("sunset");
    const group = await screen.findByRole("group", { name: "Search mode" });
    expect(within(group).getByRole("button", { name: "Describe it" })).toHaveAttribute("aria-pressed", "true");
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ smart: "sunset" }));

    await userEvent.click(within(group).getByRole("button", { name: "Words" }));
    await waitFor(() => expect(params().get("q")).toBe("sunset"));
    expect(params().get("smart")).toBeNull();
    expect(screen.getByLabelText("Search")).toHaveValue("sunset");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ q: "sunset", smart: undefined }))
    );
  });

  it("sends an explicit newest sort with smart", async () => {
    renderAt("/assets?smart=sunset");
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.selectOptions(screen.getByLabelText("Sort"), "newest");
    await waitFor(() => expect(params().get("sort")).toBe("newest"));
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ smart: "sunset", sort: "newest" }))
    );
  });

  it("shows an inline notice, not a broken page, on a 503", async () => {
    vi.mocked(api.listAssets).mockRejectedValue(
      new ApiError(503, "smart search: the Immich ML service at faces.mlUrl is unreachable")
    );
    renderAt("/assets?smart=sunset");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Smart search engine unreachable");
    expect(alert).toHaveTextContent("faces.mlUrl is unreachable");
    expect(screen.queryByText(/Failed to load assets/)).not.toBeInTheDocument();
    // The search box and the toggle stay usable.
    expect(screen.getByLabelText("Search")).toHaveValue("sunset");
    expect(screen.getByRole("group", { name: "Search mode" })).toBeInTheDocument();
  });

  it("keeps the toggle on a ?smart= link even while smart search is off", async () => {
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ ...ON, enabled: false, reachable: false });
    vi.mocked(api.listAssets).mockRejectedValue(new ApiError(503, "smart search is off"));
    renderAt("/assets?smart=sunset");
    expect(await screen.findByRole("alert")).toHaveTextContent("Smart search engine unreachable");
    expect(screen.getByRole("group", { name: "Search mode" })).toBeInTheDocument();
  });

  it("labels a matching video with the time of its best frame", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        asset({ id: 7, filePath: "/clips/beach.mp4", fileName: "beach.mp4", fileExt: ".mp4", smartMatch: { score: 0.31, frameMs: 42_500 } }),
        asset({ id: 8, filePath: "/stills/beach.jpg", fileName: "beach.jpg", fileExt: ".jpg", smartMatch: { score: 0.28, frameMs: 0 } }),
        asset({ id: 9, filePath: "/clips/long.mov", fileName: "long.mov", fileExt: "mov", smartMatch: { score: 0.25, frameMs: 3_725_000 } }),
      ],
      total: 3,
    });
    renderAt("/assets?smart=beach");
    expect(await screen.findByTestId("smart-match-7")).toHaveTextContent("match at 0:42");
    expect(screen.getByTestId("smart-match-9")).toHaveTextContent("match at 1:02:05");
    // A still matches as a whole: no frame label.
    expect(screen.queryByTestId("smart-match-8")).not.toBeInTheDocument();
  });

  it("names the description in the empty state", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [], total: 0 });
    renderAt("/assets?smart=volcano");
    expect(await screen.findByText(/No footage matches/)).toHaveTextContent("No footage matches “volcano”");
  });
});
