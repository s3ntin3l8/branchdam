import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset, SavedFilter } from "../api/types";
import { mockAssetFacets } from "../test/assetFacets";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn(),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    getAssetMetadata: vi.fn().mockResolvedValue({ metadata: [] }),
    deleteAsset: vi.fn(),
    getAssetStack: vi.fn(),
    restoreAsset: vi.fn(),
    me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false }),
    putAssetField: vi.fn(),
    addAssetTag: vi.fn(),
    deleteAssetTag: vi.fn(),
    listUsers: vi.fn().mockResolvedValue({ users: [], total: 0 }),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    getFaceStatus: vi.fn().mockResolvedValue({ enabled: false }),
    listAssetGroups: vi.fn().mockResolvedValue({ groups: [], total: 0 }),
    listSavedFilters: vi.fn(),
    createSavedFilter: vi.fn(),
    renameSavedFilter: vi.fn(),
    deleteSavedFilter: vi.fn(),
  },
}));

function baseAsset(overrides: Partial<Asset> = {}): Asset {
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
    cameraModel: "Sony A7IV",
    thumbState: "READY",
    orphanedCompanion: false,
    ...overrides,
  };
}

function CurrentSearch() {
  return <output aria-label="Current URL query">{useLocation().search}</output>;
}

describe("AssetListPage saved filters", () => {
  let store: SavedFilter[] = [];
  let nextId = 1;

  function renderAt(url = "/assets") {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={[url]}>
          <AssetListPage />
          <CurrentSearch />
        </MemoryRouter>
      </QueryClientProvider>,
    );
  }

  const currentParams = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");

  beforeEach(() => {
    vi.clearAllMocks();
    store = [];
    nextId = 1;
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({ cameraMakes: ["DJI", "Sony"], cameraModels: ["NEO2", "Sony A7IV"] }),
    );
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [baseAsset()], total: 1 });
    vi.mocked(api.listLocations).mockResolvedValue({ countries: [], cities: [], places: [] });
    vi.mocked(api.listTags).mockResolvedValue({ tags: [] });
    vi.mocked(api.listPeople).mockResolvedValue({ people: [] });
    vi.mocked(api.config).mockResolvedValue({} as never);
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    vi.mocked(api.listUsers).mockResolvedValue({ users: [], total: 0 });
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ enabled: false, configured: false } as never);
    vi.mocked(api.listSavedFilters).mockImplementation(async () => ({ filters: [...store] }));
    vi.mocked(api.createSavedFilter).mockImplementation(async ({ name, query }) => {
      const row: SavedFilter = { id: nextId++, name, query, createdAt: 1, updatedAt: 1 };
      store.push(row);
      return row;
    });
    vi.mocked(api.renameSavedFilter).mockImplementation(async (id, { name }) => {
      const row = store.find((f) => f.id === id)!;
      row.name = name;
      row.updatedAt += 1;
      return { ...row };
    });
    vi.mocked(api.deleteSavedFilter).mockImplementation(async (id) => {
      store = store.filter((f) => f.id !== id);
      return { ok: true };
    });
  });

  it("saves current filters without view settings, then restores them while keeping view", async () => {
    renderAt("/assets?cameraMake=DJI&colorProfile=log&view=grid&sort=name_asc&sections=month");
    const chips = await screen.findByRole("group", { name: "Active filters" });
    await userEvent.click(within(chips).getByRole("button", { name: "Save" }));

    const dialog = await screen.findByRole("dialog", { name: "Save filter" });
    await userEvent.type(within(dialog).getByLabelText("Name"), "Drone log");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(api.createSavedFilter).toHaveBeenCalledWith({
        name: "Drone log",
        query: "cameraMake=DJI&colorProfile=log",
      });
    });

    // Clear the filters, leaving view settings.
    await userEvent.click(within(chips).getByRole("button", { name: "Clear all" }));
    await waitFor(() => {
      expect(currentParams().get("cameraMake")).toBeNull();
      expect(currentParams().get("colorProfile")).toBeNull();
      expect(currentParams().get("view")).toBe("grid");
    });

    // Switch to table view so we verify applying keeps the current view.
    await userEvent.click(screen.getByRole("radio", { name: "Table" }));
    await waitFor(() => {
      expect(currentParams().get("view")).toBe("table");
    });

    // Open Saved and choose "Drone log".
    await userEvent.click(screen.getByRole("button", { name: "Saved" }));
    const menu = await screen.findByRole("dialog", { name: "Saved filters" });
    await userEvent.click(await within(menu).findByRole("button", { name: "Drone log" }));

    await waitFor(() => {
      expect(currentParams().get("cameraMake")).toBe("DJI");
      expect(currentParams().get("colorProfile")).toBe("log");
      expect(currentParams().get("view")).toBe("table");
      expect(currentParams().get("sort")).toBe("name_asc");
      expect(currentParams().get("sections")).toBe("month");
    });
  });

  it("renames and deletes saved filters from the Saved popover", async () => {
    store = [{ id: 42, name: "Drone log", query: "cameraMake=DJI", createdAt: 1, updatedAt: 1 }];
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    await userEvent.click(screen.getByRole("button", { name: "Saved" }));
    const menu = await screen.findByRole("dialog", { name: "Saved filters" });
    await within(menu).findByRole("button", { name: "Drone log" });

    await userEvent.click(within(menu).getByRole("button", { name: "Rename Drone log" }));
    const input = within(menu).getByRole("textbox", { name: "Rename Drone log" });
    await userEvent.clear(input);
    await userEvent.type(input, "DJI picks");
    await userEvent.click(within(menu).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(api.renameSavedFilter).toHaveBeenCalledWith(42, { name: "DJI picks" });
    });
    expect(await within(menu).findByRole("button", { name: "DJI picks" })).toBeInTheDocument();

    await userEvent.click(within(menu).getByRole("button", { name: "Delete DJI picks" }));
    await waitFor(() => {
      expect(api.deleteSavedFilter).toHaveBeenCalledWith(42);
    });
    expect(await within(menu).findByText("No saved filters yet.")).toBeInTheDocument();
  });

  it("clears mutation errors when the Saved popover closes", async () => {
    store = [{ id: 42, name: "Drone log", query: "cameraMake=DJI", createdAt: 1, updatedAt: 1 }];
    vi.mocked(api.deleteSavedFilter).mockRejectedValueOnce(new Error("Delete failed"));
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    await userEvent.click(screen.getByRole("button", { name: "Saved" }));
    let menu = await screen.findByRole("dialog", { name: "Saved filters" });
    await within(menu).findByRole("button", { name: "Drone log" });

    await userEvent.click(within(menu).getByRole("button", { name: "Delete Drone log" }));
    expect(await within(menu).findByRole("alert")).toHaveTextContent("Delete failed");

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Saved filters" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Saved" }));
    menu = await screen.findByRole("dialog", { name: "Saved filters" });
    await within(menu).findByRole("button", { name: "Drone log" });
    expect(within(menu).queryByRole("alert")).not.toBeInTheDocument();
  });

  it("renders Saved beside Filters (N) on phones and applies a saved filter keeping view", async () => {
    const originalWidth = window.innerWidth;
    Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: 390 });
    window.dispatchEvent(new Event("resize"));
    try {
      store = [{ id: 7, name: "Drone log", query: "cameraMake=DJI&colorProfile=log", createdAt: 1, updatedAt: 1 }];
      renderAt("/assets?view=grid&sort=name_asc");
      expect(await screen.findByRole("button", { name: "Filters (0)" })).toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: "Saved" }));
      const menu = await screen.findByRole("dialog", { name: "Saved filters" });
      await userEvent.click(await within(menu).findByRole("button", { name: "Drone log" }));

      await waitFor(() => {
        expect(currentParams().get("cameraMake")).toBe("DJI");
        expect(currentParams().get("colorProfile")).toBe("log");
        expect(currentParams().get("view")).toBe("grid");
        expect(currentParams().get("sort")).toBe("name_asc");
      });
    } finally {
      Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: originalWidth });
      window.dispatchEvent(new Event("resize"));
    }
  });
});
