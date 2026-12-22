import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { parseListContext } from "../lib/listContext";
import { api } from "../api/client";
import type { Asset, AttributionUser, ListUsersParams } from "../api/types";
import { mockAssetFacets } from "../test/assetFacets";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn(),
    listUsers: vi.fn(),
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    latestIngest: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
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

function renderAt(path: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>
  );
}

// LocationProbe shows the page's current query string, for URL round trips.
function LocationProbe() {
  const { search } = useLocation();
  return <output data-testid="location-search">{search}</output>;
}

function renderWithLocation(path: string) {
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

function currentParams(): URLSearchParams {
  return new URLSearchParams(screen.getByTestId("location-search").textContent ?? "");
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

function user(id: number, username: string): AttributionUser {
  return { id, username, authProvider: "local", externalUid: "", createdAt: 0, lastSeenAt: 0 };
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true });
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
  vi.mocked(api.listAssets).mockResolvedValue({ assets: [asset({})], total: 1 });
  vi.mocked(api.listUsers).mockResolvedValue({ users: [], total: 0 });
  vi.mocked(api.listLocations).mockResolvedValue({ countries: [], cities: [], places: [] });
  vi.mocked(api.listTags).mockResolvedValue({ tags: [] });
});

describe("AssetListPage search and sort", () => {
  it("links a spoken-word match to the asset at the matching offset", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [asset({ fileName: "clip.mp4", fileExt: ".mp4", transcriptMatch: { startMs: 102500, text: "Wir fliegen jetzt über den Strand." } })],
      total: 1,
    });
    renderAt("/assets?q=Strand");

    const link = await screen.findByRole("link", { name: "At 1:42 · “Wir fliegen jetzt über den Strand.”" });
    expect(link).toHaveAttribute("href", expect.stringMatching(/^\/assets\/1\?startMs=102500&ctx=/));
  });

  it("sends picked capture days as local-midnight instants, with rating and label", async () => {
    renderAt("/assets?capturedFrom=2025-06-01&capturedTo=2025-06-30&minRating=4&label=Red");
    await screen.findByText("/scratch/photo1.jpg");
    expect(api.listAssets).toHaveBeenLastCalledWith(
      expect.objectContaining({
        capturedFrom: new Date(2025, 5, 1).toISOString(),
        // The UI's "to" day is inclusive: the API bound is the next midnight.
        capturedTo: new Date(2025, 6, 1).toISOString(),
        minRating: 4,
        label: "Red",
      })
    );
    expect(screen.getByRole("button", { name: "Clear Filters" })).toBeInTheDocument();
  });

  it("ignores malformed capture days and ratings, without offering Clear Filters", async () => {
    renderAt("/assets?capturedFrom=2025-13-01&capturedTo=june&minRating=7");
    await screen.findByText("/scratch/photo1.jpg");
    const params = vi.mocked(api.listAssets).mock.lastCall![0]!;
    expect(params.capturedFrom).toBeUndefined();
    expect(params.capturedTo).toBeUndefined();
    expect(params.minRating).toBeUndefined();
    expect(screen.queryByRole("button", { name: "Clear Filters" })).not.toBeInTheDocument();
  });

  it("restores the fps and hdr filters from the URL", async () => {
    renderAt("/assets?fps=29.97&hdr=hlg");
    await screen.findByText("/scratch/photo1.jpg");
    expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ fps: "29.97", hdr: "hlg" }));
    await userEvent.click(screen.getByRole("button", { name: "Frame rate: 29.97 fps" }));
    expect(screen.getByLabelText("Frame rate")).toHaveValue("29.97");
    await userEvent.keyboard("{Escape}");
    await userEvent.click(screen.getByRole("button", { name: "Dynamic range: HDR (HLG)" }));
    expect(screen.getByLabelText("Dynamic range")).toHaveValue("hlg");
    expect(screen.getByRole("button", { name: "Clear Filters" })).toBeInTheDocument();
  });

  it("keeps an fps outside the common rates as an extra option", async () => {
    renderAt("/assets?fps=29.983");
    await screen.findByText("/scratch/photo1.jpg");
    expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ fps: "29.983" }));
    await userEvent.click(screen.getByRole("button", { name: "Frame rate: 29.983 fps" }));
    const select = screen.getByLabelText("Frame rate");
    expect(select).toHaveValue("29.983");
    expect(within(select).getByRole("option", { name: "29.983 fps" })).toBeInTheDocument();
  });

  it("ignores an hdr or fps the server would reject, without offering Clear Filters", async () => {
    renderAt("/assets?hdr=dolby&fps=fast");
    await screen.findByText("/scratch/photo1.jpg");
    const params = vi.mocked(api.listAssets).mock.lastCall![0]!;
    expect(params.hdr).toBeUndefined();
    expect(params.fps).toBeUndefined();
    expect(screen.queryByRole("button", { name: "Clear Filters" })).not.toBeInTheDocument();
  });

  it("writes picked fps and hdr filters to the URL and sends them, then clears them", async () => {
    renderWithLocation("/assets?page=2");
    await screen.findByText("/scratch/photo1.jpg");

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Frame rate" }));
    await userEvent.selectOptions(screen.getByLabelText("Frame rate"), "23.976");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Dynamic range" }));
    await userEvent.selectOptions(screen.getByLabelText("Dynamic range"), "pq");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ fps: "23.976", hdr: "pq", offset: 0 }))
    );
    expect(currentParams().get("fps")).toBe("23.976");
    expect(currentParams().get("hdr")).toBe("pq");
    expect(currentParams().get("page")).toBe("1");

    await userEvent.click(screen.getByRole("button", { name: "Frame rate: 23.976 fps" }));
    await userEvent.selectOptions(screen.getByLabelText("Frame rate"), "");
    await userEvent.click(screen.getByRole("button", { name: "Dynamic range: HDR (PQ)" }));
    await userEvent.selectOptions(screen.getByLabelText("Dynamic range"), "");
    await waitFor(() => expect(currentParams().has("fps")).toBe(false));
    expect(currentParams().has("hdr")).toBe(false);
    const params = vi.mocked(api.listAssets).mock.lastCall![0]!;
    expect(params.fps).toBeUndefined();
    expect(params.hdr).toBeUndefined();
  });

  it("writes colorProfile to the URL, shows the active chip, and restores/ignores URL values", async () => {
    renderWithLocation("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Colour profile" }));
    await userEvent.selectOptions(screen.getByLabelText("Colour profile"), "log");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ colorProfile: "log", offset: 0 }))
    );
    expect(currentParams().get("colorProfile")).toBe("log");
    expect(screen.getByText("Colour profile: Log (needs LUT)")).toBeInTheDocument();

    await userEvent.selectOptions(screen.getByLabelText("Colour profile"), "");
    await waitFor(() => expect(currentParams().has("colorProfile")).toBe(false));
  });

  it("ignores an invalid colorProfile in the URL", async () => {
    renderAt("/assets?colorProfile=flog");
    await screen.findByText("/scratch/photo1.jpg");
    const params = vi.mocked(api.listAssets).mock.lastCall![0]!;
    expect(params.colorProfile).toBeUndefined();
    expect(screen.queryByRole("button", { name: "Clear Filters" })).not.toBeInTheDocument();
  });

  it("reads orientation from the URL, shows the active chip, and removes it", async () => {
    renderWithLocation("/assets?orientation=portrait");
    await screen.findByText("/scratch/photo1.jpg");
    expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ orientation: "portrait", offset: 0 }));
    expect(screen.getByText("Orientation: Portrait")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Remove orientation filter" }));
    await waitFor(() => expect(currentParams().has("orientation")).toBe(false));
    expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ orientation: undefined, offset: 0 }));
  });

  it("ignores an invalid orientation in the URL", async () => {
    renderAt("/assets?orientation=diagonal");
    await screen.findByText("/scratch/photo1.jpg");
    const params = vi.mocked(api.listAssets).mock.lastCall![0]!;
    expect(params.orientation).toBeUndefined();
    expect(screen.queryByRole("button", { name: "Clear Filters" })).not.toBeInTheDocument();
  });

  it("sends the search box to the server as q (debounced) and resets to page 1", async () => {
    renderAt("/assets?page=3");
    await screen.findByText("/scratch/photo1.jpg");

    await userEvent.type(screen.getByRole("searchbox", { name: "Search" }), "dsc");

    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ q: "dsc", offset: 0 }))
    );
  });

  it("commits the search immediately on Enter", async () => {
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    await userEvent.type(screen.getByRole("searchbox", { name: "Search" }), "IMG{Enter}");
    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ q: "IMG" })));
  });

  it("sends the chosen sort to the server", async () => {
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    await userEvent.selectOptions(screen.getByLabelText("Sort"), "name_asc");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ sort: "name_asc", offset: 0 }))
    );
  });

  it("filters the list from a tag chip", async () => {
    vi.mocked(api.listTags).mockResolvedValue({ tags: [{ tag: "night", count: 3 }] });
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Tag" }));
    await userEvent.click(await screen.findByRole("button", { name: "night 3" }));
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ tag: "night", offset: 0 }))
    );
  });

  it("restores q and sort from the URL", async () => {
    renderAt("/assets?q=clip&sort=captured_desc");
    await screen.findByText("/scratch/photo1.jpg");
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ q: "clip", sort: "captured_desc" }));
    expect(screen.getByRole("searchbox", { name: "Search" })).toHaveValue("clip");
  });

  it("filters the list by location from the grouped combobox and restores from URL", async () => {
    vi.mocked(api.listLocations).mockResolvedValue({
      places: [{ id: 1, name: "Dolomites Basecamp", count: 2 }],
      cities: [{ city: "Lisbon", admin1: "Lisbon", countryCode: "PT", country: "Portugal", count: 5 }],
      countries: [{ countryCode: "IT", country: "Italy", count: 6 }],
    });
    renderAt("/assets?location=Italy");
    await screen.findByText("/scratch/photo1.jpg");
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ location: "Italy" }));

    const select = screen.getByLabelText("Location");
    expect(select).toHaveValue("Italy");
    expect(select.querySelector('optgroup[label="Places"]')).toBeInTheDocument();
    expect(select.querySelector('optgroup[label="Cities"]')).toBeInTheDocument();
    expect(select.querySelector('optgroup[label="Countries"]')).toBeInTheDocument();

    await userEvent.selectOptions(select, "Lisbon");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ location: "Lisbon", offset: 0 }))
    );
  });

  it("deduplicates city options that share the same city name", async () => {
    vi.mocked(api.listLocations).mockResolvedValue({
      places: [],
      cities: [
        { city: "Lisbon", admin1: "Lisbon", countryCode: "PT", country: "Portugal", count: 5 },
        { city: "Lisbon", admin1: "Ohio", countryCode: "US", country: "United States", count: 2 },
      ],
      countries: [],
    });
    renderAt("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    const select = screen.getByLabelText("Location");
    const cityOptions = select.querySelectorAll('optgroup[label="Cities"] option');
    expect(cityOptions).toHaveLength(1);
    expect(cityOptions[0]).toHaveValue("Lisbon");
    expect(cityOptions[0]).toHaveTextContent("Lisbon (7)");
  });
});

describe("AssetListPage uploader names", () => {
  it("resolves uploader names for the assets on the current page, not just the first page of users", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        asset({ id: 51, filePath: "/scratch/a.jpg", uploadedByUserId: 77 }),
        asset({ id: 52, filePath: "/scratch/b.jpg", uploadedByUserId: 3 }),
      ],
      total: 60,
    });
    // Stand-in for /api/v1/users: without ids it would return only the
    // first page of users, which holds neither uploader.
    vi.mocked(api.listUsers).mockImplementation(async (params: ListUsersParams = {}) => {
      const all = [user(3, "carol"), user(77, "zed")];
      const users = params.ids ? all.filter((u) => params.ids!.includes(u.id)) : [];
      return { users, total: users.length };
    });

    renderAt("/assets?page=2");

    expect(await screen.findByText("zed")).toBeInTheDocument();
    expect(screen.getByText("carol")).toBeInTheDocument();
    expect(api.listUsers).toHaveBeenCalledWith({ ids: [3, 77], limit: 2 });
  });
});

it("filters by a recognised person and resets pagination", async () => {
 vi.mocked(api.listPeople).mockResolvedValue({ people: [{ name:"Alice",count:2 }] });
 renderAt("/assets?page=3");
 await screen.findByRole("option", { name:"Alice (2)" });
 await userEvent.selectOptions(screen.getByLabelText("Person"), "Alice");
 await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ person:"Alice",offset:0 })));
});

describe("AssetListPage list context", () => {
  it("gives each row's link the query the list read and the asset's position in the whole list", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [asset({ id: 7, filePath: "/scratch/a.jpg" }), asset({ id: 8, filePath: "/scratch/b.jpg" })],
      total: 52,
    });
    renderAt("/assets?q=Strand&page=2");

    const link = await screen.findByRole("link", { name: "/scratch/b.jpg" });
    const href = new URL(link.getAttribute("href")!, "http://list.test");
    const context = parseListContext(href.searchParams.get("ctx"))!;
    expect(context.pos).toBe(51);
    expect(context.search).toBe("q=Strand&page=2");
    // The same params the list asked with, so the detail page shares its cache.
    expect(api.listAssets).toHaveBeenCalledWith({ ...context.params, limit: 50, offset: 50 });
  });
});

describe("AssetListPage latest ingest and added range", () => {
  it("sets addedFrom and addedTo from Latest ingest and shows a removable chip", async () => {
    const user = userEvent.setup();
    vi.mocked(api.latestIngest).mockResolvedValue({
      from: "2026-12-13T21:04:00Z",
      to: "2026-12-13T23:58:01Z",
      count: 42,
    });
    renderWithLocation("/assets");

    await user.click(screen.getByRole("button", { name: "Latest ingest" }));

    await waitFor(() => {
      expect(currentParams().get("addedFrom")).toBe("2026-12-13T21:04:00Z");
      expect(currentParams().get("addedTo")).toBe("2026-12-13T23:58:01Z");
    });
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(
        expect.objectContaining({
          addedFrom: "2026-12-13T21:04:00Z",
          addedTo: "2026-12-13T23:58:01Z",
        }),
      ),
    );

    const removeBtn = screen.getByRole("button", { name: "Remove added filter" });
    expect(removeBtn.parentElement?.textContent).toMatch(/^Added /);

    await user.click(removeBtn);
    await waitFor(() => {
      expect(currentParams().has("addedFrom")).toBe(false);
      expect(currentParams().has("addedTo")).toBe(false);
    });
  });

  it("opens the Date popover with custom From and To inputs for Added", async () => {
    const user = userEvent.setup();
    renderWithLocation("/assets");
    await user.click(screen.getByRole("button", { name: "Any date" }));
    const dialog = screen.getByRole("dialog", { name: "Date filter" });

    expect(within(dialog).getByLabelText("From")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("To")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Added" }));
    fireEvent.change(within(dialog).getByLabelText("From"), { target: { value: "2025-01-01" } });
    await waitFor(() => expect(currentParams().get("addedFrom")).toBe("2025-01-01"));
    expect(currentParams().has("capturedFrom")).toBe(false);
  });
});
