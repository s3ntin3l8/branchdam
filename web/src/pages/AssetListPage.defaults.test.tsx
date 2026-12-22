import { act, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, AssetListConfig, Config } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn(),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    listAssetGroups: vi.fn().mockResolvedValue({ groups: [], truncated: false }),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    me: vi.fn().mockResolvedValue({ attributionUserId: 0, isAdmin: false }),
  },
}));

const ASSET: Asset = {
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
};
const VIEW_KEY = "branchdam.assetList.view";
const HEIGHT_KEY = "branchdam.assetList.rowHeight";

function serverDefaults(overrides: Partial<AssetListConfig> = {}): Config {
  return {
    version: "test",
    assetList: { defaultView: "table", defaultSections: "day", defaultRowHeightPx: 180, ...overrides },
  };
}

function renderPage(url = "/assets") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[url]}>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return queryClient;
}

const radio = (name: "Table" | "Grid") => screen.getByRole("radio", { name });
const slider = () => screen.getByRole("slider", { name: "Row height" });
const settled = () => waitFor(() => expect(screen.queryByText("Loading assets…")).not.toBeInTheDocument());

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  window.localStorage.clear();
  vi.mocked(api.config).mockReset().mockResolvedValue(serverDefaults());
  vi.mocked(api.listAssets).mockClear();
  vi.mocked(api.listAssetGroups).mockClear();
});

describe("AssetListPage server defaults", () => {
  it("renders the grid for defaultView grid with nothing stored, without loading the table first", async () => {
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultView: "grid", defaultSections: "none" }));
    vi.mocked(api.listAssets).mockResolvedValueOnce({ assets: [ASSET], total: 1 });
    renderPage();
    expect(await screen.findByTestId("asset-tile")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(radio("Grid")).toBeChecked();
    expect(api.listAssets).not.toHaveBeenCalledWith(expect.objectContaining({ limit: 50 }));
  });

  it("keeps the browser's stored table over defaultView grid", async () => {
    window.localStorage.setItem(VIEW_KEY, "table");
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultView: "grid" }));
    vi.mocked(api.listAssets).mockResolvedValueOnce({ assets: [ASSET], total: 1 });
    renderPage();
    expect(await screen.findByRole("table")).toBeInTheDocument();
    await waitFor(() => expect(api.config).toHaveBeenCalled());
    expect(radio("Table")).toBeChecked();
    expect(api.listAssetGroups).not.toHaveBeenCalled();
  });

  it("lets ?view=table beat the stored choice and the default", async () => {
    window.localStorage.setItem(VIEW_KEY, "grid");
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultView: "grid" }));
    renderPage("/assets?view=table");
    await settled();
    expect(radio("Table")).toBeChecked();
    expect(api.listAssetGroups).not.toHaveBeenCalled();
  });

  it("sets the slider to defaultRowHeightPx when nothing is stored, without storing it", async () => {
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultRowHeightPx: 260 }));
    renderPage("/assets?view=grid");
    await waitFor(() => expect(slider()).toHaveValue("260"));
    expect(window.localStorage.getItem(HEIGHT_KEY)).toBeNull();
  });

  it("keeps the browser's stored row height", async () => {
    window.localStorage.setItem(HEIGHT_KEY, "120");
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultRowHeightPx: 260 }));
    renderPage("/assets?view=grid");
    await settled();
    expect(slider()).toHaveValue("120");
  });

  it("groups by defaultSections when the link has no ?sections=", async () => {
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultSections: "month" }));
    renderPage("/assets?view=grid");
    await settled();
    expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ groupBy: "month" }));
    expect(api.listAssetGroups).not.toHaveBeenCalledWith(expect.objectContaining({ groupBy: "day" }));
  });

  it("lets ?sections= beat defaultSections", async () => {
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultSections: "month" }));
    renderPage("/assets?view=grid&sections=year");
    await settled();
    expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ groupBy: "year" }));
    expect(api.listAssetGroups).not.toHaveBeenCalledWith(expect.objectContaining({ groupBy: "month" }));
  });

  it("treats an unknown ?sections= like none", async () => {
    vi.mocked(api.config).mockResolvedValue(serverDefaults({ defaultSections: "month" }));
    renderPage("/assets?view=grid&sections=bogus");
    await settled();
    expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ groupBy: "month" }));
  });

  it("keeps the list shown while a failed configuration request is retried", async () => {
    vi.mocked(api.config).mockRejectedValue(new Error("offline"));
    const queryClient = renderPage();
    await settled();
    vi.mocked(api.config).mockReturnValue(new Promise(() => {}));
    act(() => void queryClient.invalidateQueries({ queryKey: ["config"] }));
    await waitFor(() => expect(api.config).toHaveBeenCalledTimes(2));
    expect(screen.queryByText("Loading assets…")).not.toBeInTheDocument();
  });

  it("falls back to the built-in defaults when the configuration can't be read", async () => {
    vi.mocked(api.config).mockRejectedValue(new Error("offline"));
    renderPage();
    await settled();
    expect(radio("Table")).toBeChecked();
    expect(screen.queryByRole("slider", { name: "Row height" })).not.toBeInTheDocument();
    expect(api.listAssets).toHaveBeenCalled();
  });

  it("falls back to the built-in row-height default in the grid when the configuration can't be read", async () => {
    vi.mocked(api.config).mockRejectedValue(new Error("offline"));
    renderPage("/assets?view=grid&sections=none");
    await settled();
    expect(radio("Grid")).toBeChecked();
    expect(slider()).toHaveValue("180");
  });
});
