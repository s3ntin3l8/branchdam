import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset } from "../api/types";
import { FILTER_CHIP_ORDER } from "./assetList/filterItems";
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

describe("AssetListPage + Filter menu and chips", () => {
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
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({ cameraMakes: ["DJI", "Sony"], cameraModels: ["NEO2", "Sony A7IV"] }),
    );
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

  describe("menu placement", () => {
    const width = window.innerWidth;
    afterEach(() => {
      window.innerWidth = width;
      vi.restoreAllMocks();
    });

    async function openAt(left: number) {
      renderAt();
      await screen.findByText("/scratch/photo1.jpg");
      const trigger = screen.getByRole("button", { name: "+ Filter" });
      vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(new DOMRect(left, 0, 70, 30));
      await userEvent.click(trigger);
      return { popover: document.getElementById("add-filter-popover")! };
    }

    it("is left-aligned with the trigger near the left edge", async () => {
      const { popover } = await openAt(16);
      expect(popover).toHaveClass("left-0");
      expect(popover).not.toHaveClass("right-0");
    });

    it("is right-aligned with the trigger near the right edge", async () => {
      const { popover } = await openAt(window.innerWidth - 80);
      expect(popover).toHaveClass("right-0");
      expect(popover).not.toHaveClass("left-0");
    });

    it("re-measures when the window is resized while open", async () => {
      const { popover } = await openAt(600);
      expect(popover).toHaveClass("left-0");
      window.innerWidth = 800;
      fireEvent(window, new Event("resize"));
      expect(popover).toHaveClass("right-0");
    });
  });

  it("typing fra in the menu search leaves only Frame rate", async () => {
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.type(screen.getByRole("searchbox", { name: "Search filters" }), "fra");
    const items = screen.getAllByRole("menuitem").map((item) => item.textContent);
    expect(items).toEqual(["Frame rate"]);
    expect(screen.getByRole("group", { name: "Video" })).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Curation" })).not.toBeInTheDocument();
  });

  it("choosing Rating adds a Rating chip whose editor sets minRating, and its ✕ removes it", async () => {
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Rating" }));
    expect(screen.getByRole("button", { name: "Rating" })).toBeInTheDocument();
    const dialog = screen.getByRole("dialog", { name: "Rating filter" });
    expect(within(dialog).getByLabelText("Rating")).toHaveValue("");
    await userEvent.selectOptions(within(dialog).getByLabelText("Rating"), "4");
    expect(query().get("minRating")).toBe("4");
    expect(screen.getByRole("button", { name: "Rating ≥ 4" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Remove rating filter" }));
    expect(query().has("minRating")).toBe(false);
    expect(screen.queryByRole("button", { name: "Remove rating filter" })).not.toBeInTheDocument();
  });

  it("offers the Video group only for video-eligible types and removes video filters switching to Photos", async () => {
    renderAt("/assets?mediaType=video&fps=24&hdr=none");
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    expect(screen.getByRole("group", { name: "Video" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Frame rate" })).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");

    await userEvent.click(screen.getByRole("button", { name: "Photos" }));
    expect(query().get("mediaType")).toBe("photo");
    expect(query().has("fps")).toBe(false);
    expect(query().has("hdr")).toBe(false);
    expect(screen.getByText("Video filters removed")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    expect(screen.queryByRole("group", { name: "Video" })).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Frame rate" })).not.toBeInTheDocument();
  });

  it("offers Timelapses and All the Video group too", async () => {
    for (const value of ["timelapse", ""]) {
      const view = renderAt(value ? `/assets?mediaType=${value}` : "/assets");
      await screen.findByText("/scratch/photo1.jpg");
      await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
      expect(screen.getByRole("group", { name: "Video" })).toBeInTheDocument();
      view.unmount();
    }
  });

  it("hides Altitude when no live asset has one, and opens its editor when one does", async () => {
    const without = renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await waitFor(() => expect(api.getAssetFacets).toHaveBeenCalled());
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    expect(screen.queryByRole("menuitem", { name: "Altitude range" })).not.toBeInTheDocument();
    without.unmount();

    vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets({ hasAltitude: true }));
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Altitude range" }));
    const altitudeDialog = () => screen.getByRole("dialog", { name: "Altitude range filter" });
    fireEvent.change(within(altitudeDialog()).getByLabelText("Min altitude (m)"), { target: { value: "100" } });
    expect(query().get("minAltitude")).toBe("100");
    fireEvent.change(within(altitudeDialog()).getByLabelText("Max altitude (m)"), { target: { value: "500" } });
    expect(query().get("maxAltitude")).toBe("500");
    expect(screen.getByRole("button", { name: "Altitude: 100–500 m" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Remove altitude filter" }));
    expect(query().has("minAltitude")).toBe(false);
    expect(query().has("maxAltitude")).toBe(false);
  });

  it("applies a boolean item at once with no editor", async () => {
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Has metadata conflicts" }));
    await waitFor(() => expect(query().get("hasMetadataConflicts")).toBe("true"));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.queryByRole("menu", { name: "Add filter" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove metadata conflicts filter" })).toBeInTheDocument();
  });

  it("toggles Export outdated on and off from the + Filter menu", async () => {
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Export outdated" }));
    await waitFor(() => expect(query().get("editOutdated")).toBe("true"));

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Export outdated" }));
    await waitFor(() => expect(query().has("editOutdated")).toBe(false));
  });

  describe("phone filter sheet", () => {
    const width = window.innerWidth;
    afterEach(() => {
      window.innerWidth = width;
    });

    it("toggles Export outdated on and off", async () => {
      window.innerWidth = 390;
      renderAt();
      await screen.findByText("/scratch/photo1.jpg");
      await userEvent.click(screen.getByRole("button", { name: "Filters (0)" }));
      const sheet = screen.getByRole("dialog", { name: "Filters" });
      const toggle = within(sheet).getByRole("checkbox", { name: "Export outdated" });
      await userEvent.click(toggle);
      await waitFor(() => expect(query().get("editOutdated")).toBe("true"));
      expect(toggle).toBeChecked();
      await userEvent.click(toggle);
      await waitFor(() => expect(query().has("editOutdated")).toBe(false));
      expect(toggle).not.toBeChecked();
    });
  });

  it("navigates the menu with arrow keys and Esc returns focus to + Filter", async () => {
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    const trigger = screen.getByRole("button", { name: "+ Filter" });
    await userEvent.click(trigger);
    const search = screen.getByRole("searchbox", { name: "Search filters" });
    expect(search).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Pick/reject flag" })).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Rating" })).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Colour label" })).toHaveFocus();
    await userEvent.keyboard("{ArrowUp}");
    expect(screen.getByRole("menuitem", { name: "Rating" })).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("menu", { name: "Add filter" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("keeps focus and the full typed value when a draft editor becomes active", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets({ hasAltitude: true }));
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Altitude range" }));
    const min = within(screen.getByRole("dialog", { name: "Altitude range filter" })).getByLabelText("Min altitude (m)");
    await userEvent.type(min, "100");
    expect(query().get("minAltitude")).toBe("100");
    expect(screen.getByLabelText("Min altitude (m)")).toHaveValue(100);
    expect(screen.getByLabelText("Min altitude (m)")).toHaveFocus();
    expect(screen.getByRole("button", { name: "Altitude ≥ 100 m" })).toBeInTheDocument();
  });

  it("returns focus to + Filter when Esc closes a draft editor", async () => {
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    const trigger = screen.getByRole("button", { name: "+ Filter" });
    await userEvent.click(trigger);
    await userEvent.click(screen.getByRole("menuitem", { name: "Rating" }));
    expect(screen.getByRole("dialog", { name: "Rating filter" })).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Rating filter" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove rating filter" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("opens an active chip's editor and returns focus to it on Esc", async () => {
    renderAt("/assets?minRating=3");
    await screen.findByText("/scratch/photo1.jpg");
    const chip = screen.getByRole("button", { name: "Rating ≥ 3" });
    await userEvent.click(chip);
    const dialog = screen.getByRole("dialog", { name: "Rating filter" });
    expect(within(dialog).getByLabelText("Rating")).toHaveValue("3");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Rating filter" })).not.toBeInTheDocument();
    expect(chip).toHaveFocus();
  });

  it("renders active chips in FILTER_CHIP_ORDER and covers every ordered key", async () => {
    const chipKeys = () =>
      screen
        .getAllByRole("group", { name: "Active filters" })
        .flatMap((group) => Array.from(group.querySelectorAll<HTMLElement>('[id^="chip-"]')))
        .map((el) => el.id.slice("chip-".length));

    const allButMine =
      "/assets?q=foo&smart=bar&mediaType=video&minDuration=30s&maxDuration=2m" +
      "&capturedFrom=2026-01-01&capturedTo=2026-01-02&addedFrom=2026-01-03&addedTo=2026-01-04" +
      "&location=London&person=Anna&tag=Drone&cameraMake=DJI&cameraModel=NEO2" +
      "&graphStatus=LINKED&lifecycleState=ACTIVE&storageLocationId=1&pick=pick&published=yes&origin=mobile&device=pixel-9&minRating=3&label=Red" +
      "&fps=24&hdr=none&colorProfile=log&orientation=portrait&minQuality=40" +
      "&minAltitude=100&maxAltitude=500&hasMetadataConflicts=true&editedNotExported=true&final=true&editOutdated=true" +
      "&unlinkedOnly=true&includeCompanions=true&undescribed=true&uploadedByUserId=7";
    const first = renderAt(allButMine);
    await screen.findByText("/scratch/photo1.jpg");
    const orderedKeys = chipKeys();
    expect(orderedKeys).toEqual(FILTER_CHIP_ORDER.filter((key) => key !== "myUploads"));
    expect(new Set(orderedKeys).size).toBe(orderedKeys.length);
    first.unmount();

    vi.mocked(api.me).mockResolvedValue({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      attributionUserId: 1,
    } as never);
    renderAt("/assets?myUploads=true");
    await screen.findByText("/scratch/photo1.jpg");
    const mine = chipKeys();
    expect(mine).toEqual(["myUploads"]);
    expect(new Set([...orderedKeys, ...mine])).toEqual(new Set(FILTER_CHIP_ORDER));
  });

  it("focuses the search input when opening a facet chip editor from + Filter", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({
        cameraMake: [
          { value: "DJI", label: "DJI", count: 5 },
          { value: "Sony", label: "Sony", count: 3 },
        ],
      }),
    );
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Camera make" }));
    const dialog = screen.getByRole("dialog", { name: "Camera make filter" });
    const search = within(dialog).getByRole("combobox");
    expect(search).toHaveFocus();
    await userEvent.keyboard("dji");
    expect(search).toHaveValue("dji");
    expect(within(dialog).getAllByRole("option")).toHaveLength(1);
    expect(within(dialog).getByRole("option", { name: /DJI/ })).toBeInTheDocument();
  });

  it("offers TRASHED and ARCHIVED in the Lifecycle state picker even when the facet omits them", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({
        lifecycleState: [{ value: "ACTIVE", label: "ACTIVE", count: 3 }],
      }),
    );
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Lifecycle state" }));
    const dialog = screen.getByRole("dialog", { name: "Lifecycle state filter" });
    for (const state of ["ACTIVE", "MISSING", "ARCHIVED", "TRASHED", "HIDDEN"]) {
      expect(within(dialog).getByRole("option", { name: new RegExp(state) })).toBeInTheDocument();
    }
    expect(within(dialog).getByRole("option", { name: /ACTIVE/ })).toHaveTextContent("· 3");
    expect(within(dialog).getByRole("option", { name: /TRASHED/ })).not.toHaveTextContent("· 0");
    expect(within(dialog).getByRole("option", { name: /ARCHIVED/ })).not.toHaveTextContent("· 0");
    await userEvent.click(within(dialog).getByRole("option", { name: /TRASHED/ }));
    expect(query().getAll("lifecycleState")).toEqual(["TRASHED"]);
    await userEvent.click(within(dialog).getByRole("option", { name: /ARCHIVED/ }));
    expect(query().getAll("lifecycleState")).toEqual(["TRASHED", "ARCHIVED"]);
  });

  it("choosing Curation -> Pick/reject flag opens FacetPicker, selects Picked and Rejected, shows a chip, and ✕ removes it", async () => {
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    const curation = screen.getByRole("group", { name: "Curation" });
    await userEvent.click(within(curation).getByRole("menuitem", { name: "Pick/reject flag" }));
    const dialog = screen.getByRole("dialog", { name: "Pick/reject flag filter" });
    await userEvent.click(within(dialog).getByRole("option", { name: "Picked" }));
    expect(query().getAll("pick")).toEqual(["pick"]);
    expect(screen.getByRole("button", { name: "Pick/reject: Picked" })).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("option", { name: "Rejected" }));
    expect(query().getAll("pick")).toEqual(["pick", "reject"]);
    expect(screen.getByRole("button", { name: "Pick/reject: Picked, Rejected" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Remove pick/reject filter" }));
    expect(query().has("pick")).toBe(false);
    expect(screen.queryByRole("button", { name: "Remove pick/reject filter" })).not.toBeInTheDocument();
  });

  it("shows pick and reject facet counts in the menu item and editor when available", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({
        flag: [
          { value: "pick", label: "Pick", count: 7 },
          { value: "reject", label: "Reject", count: 2 },
        ],
      }),
    );
    renderAt();
    await screen.findByText("/scratch/photo1.jpg");
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    const item = await screen.findByRole("menuitem", { name: /Pick\/reject flag/ });
    expect(item).toHaveTextContent("7 picked · 2 rejected");
    await userEvent.click(item);
    const dialog = screen.getByRole("dialog", { name: "Pick/reject flag filter" });
    expect(within(dialog).getByRole("option", { name: /Picked.*7/ })).toBeInTheDocument();
    expect(within(dialog).getByRole("option", { name: /Rejected.*2/ })).toBeInTheDocument();
  });
});
