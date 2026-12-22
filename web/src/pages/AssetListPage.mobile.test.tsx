import { act, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset } from "../api/types";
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
    me: vi.fn().mockResolvedValue({ kind: "user", authenticated: false, isAdmin: false }),
    putAssetField: vi.fn(),
    addAssetTag: vi.fn(),
    deleteAssetTag: vi.fn(),
    listUsers: vi.fn().mockResolvedValue({ users: [], total: 0 }),
  },
}));

function baseAsset(overrides: Partial<Asset>): Asset {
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

function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: width });
  window.dispatchEvent(new Event("resize"));
}

describe("AssetListPage phone filters", () => {
  const originalWidth = window.innerWidth;

  function renderAt(url = "/assets") {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={[url]}>
          <AssetListPage />
          <CurrentSearch />
        </MemoryRouter>
      </QueryClientProvider>
    );
  }
  const query = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");

  beforeEach(() => {
    vi.clearAllMocks();
    setViewportWidth(390);
    vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets({ cameraMakes: ["Sony"], cameraModels: ["Sony A7IV"] }));
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [baseAsset({})], total: 1 });
    vi.mocked(api.listLocations).mockResolvedValue({ countries: [], cities: [], places: [] });
    vi.mocked(api.listTags).mockResolvedValue({ tags: [] });
    vi.mocked(api.listPeople).mockResolvedValue({ people: [] });
    vi.mocked(api.config).mockResolvedValue({} as never);
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    vi.mocked(api.listUsers).mockResolvedValue({ users: [], total: 0 });
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ enabled: false, configured: false } as never);
  });

  afterEach(() => {
    setViewportWidth(originalWidth);
  });

  it("collapses the bar to Filters (N) with the active filter count and no desktop controls", async () => {
    renderAt("/assets?mediaType=photo&minRating=4");
    await screen.findByText("/scratch/photo1.jpg");
    expect(screen.getByRole("button", { name: "Filters (2)" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "+ Filter" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Location")).not.toBeInTheDocument();
  });

  it("opens the sheet with focus inside, changes Type in the URL and Esc returns focus to the button", async () => {
    renderAt("/assets?minRating=4");
    await screen.findByText("/scratch/photo1.jpg");
    const trigger = screen.getByRole("button", { name: "Filters (1)" });
    await userEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "Filters" });
    expect(dialog).toContainElement(document.activeElement as HTMLElement);
    expect(within(dialog).getByRole("button", { name: "Show 1 result" })).toBeInTheDocument();

    await userEvent.click(within(dialog).getByRole("button", { name: "Photos" }));
    expect(query().get("mediaType")).toBe("photo");
    expect(within(dialog).getByRole("button", { name: "Show 1 result" })).toBeInTheDocument();

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("Clear all clears every filter but keeps the view settings", async () => {
    renderAt("/assets?view=grid&sections=none&sort=name_asc&minRating=4&mediaType=photo");
    await screen.findByRole("link", { name: "photo1.jpg" });
    await userEvent.click(screen.getByRole("button", { name: "Filters (2)" }));
    const dialog = screen.getByRole("dialog", { name: "Filters" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Clear all" }));
    await waitFor(() => expect(query().has("minRating")).toBe(false));
    expect(query().has("mediaType")).toBe(false);
    expect(query().get("view")).toBe("grid");
    expect(query().get("sections")).toBe("none");
    expect(query().get("sort")).toBe("name_asc");
    expect(within(dialog).getByRole("button", { name: "Clear all" })).toBeDisabled();
  });

  it("closes the sheet on Escape when focused in an inline picker search input", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({ person: [{ value: "Anna", label: "Anna", count: 2 }] }),
    );
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    const trigger = screen.getByRole("button", { name: "Filters (0)" });
    await userEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "Filters" });
    const personSearch = within(dialog).getByRole("combobox", { name: "Search people…" });
    personSearch.focus();
    expect(personSearch).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("closes the sheet with the Close button", async () => {
    renderAt("/assets?minRating=4");
    await screen.findByText("/scratch/photo1.jpg");
    const trigger = screen.getByRole("button", { name: "Filters (1)" });
    await userEvent.click(trigger);
    await userEvent.click(screen.getByRole("button", { name: "Close filters" }));
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("collapses the view row to a View button whose sheet holds Sort, Sections, Stack and Table/Grid", async () => {
    renderAt("/assets?view=grid&sections=none");
    await screen.findByRole("link", { name: "photo1.jpg" });
    await userEvent.click(screen.getByRole("button", { name: "View" }));
    const dialog = screen.getByRole("dialog", { name: "View" });
    expect(within(dialog).getByLabelText("Sort")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Sections")).toBeInTheDocument();
    expect(within(dialog).getByRole("checkbox", { name: "Stack versions" })).toBeInTheDocument();
    expect(within(dialog).getByRole("radio", { name: "Table" })).toBeInTheDocument();
    expect(within(dialog).getByRole("radio", { name: "Grid" })).toBeInTheDocument();
    await userEvent.selectOptions(within(dialog).getByLabelText("Sort"), "name_asc");
    expect(query().get("sort")).toBe("name_asc");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "View" })).not.toBeInTheDocument();
  });

  it("shows the duration validation message in the sheet", async () => {
    renderAt("/assets?mediaType=video&minDuration=2m&maxDuration=1m");
    const trigger = await screen.findByRole("button", { name: /^Filters \(/ });
    await userEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "Filters" });
    expect(within(dialog).getByRole("status")).toHaveTextContent("Max length must be greater than min length.");
    expect(within(dialog).getByLabelText("Min length")).toHaveAttribute("aria-invalid", "true");
    expect(within(dialog).getByLabelText("Min length")).toHaveAttribute("aria-describedby", "mobile-duration-filter-error");
    expect(within(dialog).getByRole("button", { name: "Show 0 results" })).toBeInTheDocument();
  });

  it("offers Columns in the phone View sheet for table view", async () => {
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "View" }));
    const dialog = screen.getByRole("dialog", { name: "View" });
    expect(within(dialog).getByRole("button", { name: "Columns" })).toBeInTheDocument();
    expect(within(dialog).queryByRole("slider", { name: "Row height" })).not.toBeInTheDocument();
  });

  it("focuses the search field for a search chip instead of opening the sheet", async () => {
    renderAt("/assets?q=sunset");
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "Search: sunset" }));
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Search" })).toHaveFocus();
  });

  it("closes the sheet when the viewport leaves the phone layout and does not reopen it", async () => {
    renderAt("/assets?minRating=4");
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "Filters (1)" }));
    expect(screen.getByRole("dialog", { name: "Filters" })).toBeInTheDocument();
    act(() => setViewportWidth(1024));
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    act(() => setViewportWidth(390));
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Filters (1)" })).toBeInTheDocument();
  });

  it("has no sheet buttons at desktop width", async () => {
    setViewportWidth(1024);
    renderAt("/assets?minRating=4");
    await screen.findByText("/scratch/photo1.jpg");
    expect(screen.queryByRole("button", { name: /^Filters \(/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "View" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "+ Filter" })).toBeInTheDocument();
    expect(screen.getByLabelText("Place")).toBeInTheDocument();
  });
});
