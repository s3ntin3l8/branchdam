import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import { createAssetListRefresh } from "../hooks/queries";
import type { Asset, AssetQueryParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    getAssetStack: vi.fn(),
    listAssetGroups: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    me: vi.fn().mockResolvedValue({ attributionUserId: 0, isAdmin: false }),
  },
}));

// The observers the page created; scrollToEnd reports every one as visible.
let observers: { callback: IntersectionObserverCallback; live: boolean }[] = [];
const RealObserver = globalThis.IntersectionObserver;

class ControlledObserver {
  private entry: { callback: IntersectionObserverCallback; live: boolean };
  constructor(callback: IntersectionObserverCallback) {
    this.entry = { callback, live: true };
    observers.push(this.entry);
  }
  observe() {}
  unobserve() {}
  disconnect() {
    this.entry.live = false;
  }
}

function scrollToEnd() {
  act(() => {
    for (const o of observers.filter((o) => o.live)) {
      o.callback([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver);
    }
  });
}

function asset(id: number, overrides: Partial<Asset> = {}): Asset {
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
    thumbState: "READY",
    orphanedCompanion: false,
    displayWidth: 3000,
    displayHeight: 2000,
    ...overrides,
  };
}

function listing(assets: Asset[], total = assets.length) {
  vi.mocked(api.listAssets).mockImplementation(async (params: AssetQueryParams & { limit?: number; offset?: number } = {}) => ({
    assets: assets.slice(params.offset ?? 0, (params.offset ?? 0) + (params.limit ?? 50)),
    total,
  }));
}

function CurrentSearch() {
  return <output aria-label="Current URL query">{useLocation().search}</output>;
}
function DetailStub() {
  const navigate = useNavigate();
  return (
    <>
      <p>detail page</p>
      <button type="button" onClick={() => void navigate(-1)}>Back</button>
    </>
  );
}
const query = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");

function renderPage(
  url = "/assets?view=grid&sections=none",
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[url]}>
        <Routes>
          <Route path="/assets" element={<><AssetListPage /><CurrentSearch /></>} />
          <Route path="/assets/:id" element={<DetailStub />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const tiles = () => screen.queryAllByTestId("asset-tile");
const tileLink = (name: string) => screen.findByRole("link", { name });

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  observers = [];
  globalThis.IntersectionObserver = ControlledObserver as unknown as typeof IntersectionObserver;
  window.localStorage.clear();
  vi.mocked(api.listAssets).mockClear();
});
afterEach(() => {
  globalThis.IntersectionObserver = RealObserver;
  window.localStorage.clear();
});

describe("AssetListPage grid view", () => {
  it("renders the grid for ?view=grid, loading 100 at a time", async () => {
    listing([asset(1)]);
    renderPage();
    expect(await tileLink("photo1.jpg")).toHaveAttribute("href", expect.stringMatching(/^\/assets\/1\?ctx=/));
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Grid" })).toBeChecked();
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ limit: 100, offset: 0 }));
    expect(api.listAssets).not.toHaveBeenCalledWith(expect.objectContaining({ limit: 50 }));
  });

  it("versions tile thumbnails by their regeneration stamp", async () => {
    listing([asset(1, { fastHash: "abc", thumbVersion: "v2", thumbUpdatedAt: 100 })]);
    renderPage();
    await tileLink("photo1.jpg");
    expect(api.thumbnailUrl).toHaveBeenCalledWith(1, "100");
  });

  it("writes ?view= on toggle, keeping the other params and the selection", async () => {
    // The table is on page 2; the grid ignores the page.
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [asset(1)], total: 60 });
    const user = userEvent.setup();
    renderPage("/assets?q=photo&sort=name&collection=3&page=2");
    await waitFor(() => expect(screen.getByRole("radio", { name: "Table" })).toBeChecked());
    await user.click(screen.getByRole("radio", { name: "Grid" }));
    expect(Object.fromEntries(query())).toEqual({ q: "photo", sort: "name", collection: "3", page: "2", view: "grid" });
    await user.click(await screen.findByRole("checkbox", { name: "Select photo1.jpg" }));
    await user.click(screen.getByRole("radio", { name: "Table" }));
    expect(query().get("view")).toBe("table");
    expect(await screen.findByRole("checkbox", { name: "Select photo1.jpg" })).toBeChecked();
  });

  it("uses the browser's last choice without ?view=", async () => {
    listing([asset(1)]);
    const user = userEvent.setup();
    const first = renderPage("/assets?sections=none");
    await user.click(screen.getByRole("radio", { name: "Grid" }));
    first.unmount();
    renderPage("/assets?sections=none");
    await tileLink("photo1.jpg");
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("requests the next 100 when the end scrolls into view", async () => {
    listing(Array.from({ length: 150 }, (_, i) => asset(i + 1)));
    renderPage();
    await tileLink("photo1.jpg");
    expect(api.listAssets).toHaveBeenCalledTimes(1);
    scrollToEnd();
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ limit: 100, offset: 100 })));
    scrollToEnd();
    expect(api.listAssets).toHaveBeenCalledTimes(2);
  });

  it("mounts only the rows near the viewport", async () => {
    listing(Array.from({ length: 2000 }, (_, i) => asset(i + 1)));
    renderPage();
    await tileLink("photo1.jpg");
    for (let loaded = 100; loaded < 2000; loaded += 100) {
      scrollToEnd();
      await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ offset: loaded })));
      await waitFor(() => expect(screen.queryByText("Loading more…")).not.toBeInTheDocument());
    }
    expect(api.listAssets).toHaveBeenCalledTimes(20);
    expect(tiles().length).toBeGreaterThan(0);
    expect(tiles().length).toBeLessThan(300);
  }, 30_000);

  it("keeps a tile's DOM node while rows above it leave the window", async () => {
    listing(Array.from({ length: 60 }, (_, i) => asset(i + 1)));
    renderPage();
    const before = await tileLink("photo13.jpg");
    before.focus();
    const grid = screen.getByRole("grid");
    vi.spyOn(grid, "getBoundingClientRect").mockReturnValue({ top: -800 } as DOMRect);
    fireEvent.scroll(document);
    await waitFor(() => expect(screen.queryByRole("link", { name: "photo1.jpg" })).not.toBeInTheDocument());
    expect(screen.getByRole("link", { name: "photo13.jpg" })).toBe(before);
    expect(before).toHaveFocus();
  });

  it("mounts the first rows while the grid is far below the fold", async () => {
    listing([asset(1)]);
    const rect = vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue({ top: 5000 } as DOMRect);
    renderPage();
    expect(await tileLink("photo1.jpg")).toBeInTheDocument();
    rect.mockRestore();
  });

  it("shows a selection in the bulk bar, then toggles tiles on click instead of opening them", async () => {
    listing([asset(1), asset(2)], 2);
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("checkbox", { name: "Select photo1.jpg" }));
    const bar = screen.getByLabelText("Bulk selection actions");
    expect(within(bar).getByText(/1 selected/i)).toBeInTheDocument();
    await user.click(await tileLink("photo2.jpg"));
    expect(screen.queryByText("detail page")).not.toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select photo2.jpg" })).toBeChecked();
    await user.click(await tileLink("photo2.jpg"));
    expect(screen.getByRole("checkbox", { name: "Select photo2.jpg" })).not.toBeChecked();
    await user.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    await user.dblClick(await tileLink("photo2.jpg"));
    expect(screen.getByText("detail page")).toBeInTheDocument();
  });

  it("badges durations and problems, and counts companions", async () => {
    listing([
      asset(1, { fileName: "clip.mp4", fileExt: ".mp4", durationSec: 3725 }),
      asset(2, { lifecycleState: "MISSING", graphStatus: "NEEDS_REVIEW", hasMetadataConflicts: true, companionCount: 2 }),
    ]);
    renderPage();
    await tileLink("clip.mp4");
    const [video, photo] = tiles();
    expect(within(video).getByText("1:02:05")).toBeInTheDocument();
    expect(within(video).queryByText("MISSING")).not.toBeInTheDocument();
    for (const text of ["MISSING", "NEEDS_REVIEW", "Metadata conflict", "2 companions"]) {
      expect(within(photo).getByText((_, el) => el?.textContent === text && el.tagName === "SPAN")).toBeInTheDocument();
    }
    expect(screen.getByRole("checkbox", { name: "Select photo2.jpg" })).toBeDisabled();
  });

  it("leaves every folded frame out of a frame set's companion count", async () => {
    // Three frames folded, one of them held by another parent, plus a sidecar.
    listing([asset(1, { companionCount: 4, frameSet: { kind: "timelapse", frameCount: 3, foldedCount: 3 } })]);
    renderPage();
    await tileLink("photo1.jpg");
    expect(within(tiles()[0]).getByText("1")).toBeInTheDocument();
  });

  it("shows a D-Log M badge on log tiles and omits it on normal tiles", async () => {
    listing([
      asset(1, { fileName: "log.mp4", filePath: "/scratch/log.mp4", colorProfile: "dlog_m" }),
      asset(2, { fileName: "std.mp4", filePath: "/scratch/std.mp4", colorProfile: "normal" }),
    ]);
    renderPage();
    await tileLink("log.mp4");
    const [logTile, normalTile] = tiles();
    expect(within(logTile).getByText("D-Log M")).toBeInTheDocument();
    expect(within(normalTile).queryByText("D-Log M")).not.toBeInTheDocument();
  });

  it("shows a RAW+JPEG badge when cameraPair is true", async () => {
    listing([
      asset(1, { fileName: "DSC01101.ARW", filePath: "/scratch/DSC01101.ARW", fileExt: "arw", cameraPair: true, companionCount: 1 }),
      asset(2, { fileName: "DSC01102.ARW", filePath: "/scratch/DSC01102.ARW", fileExt: "arw", cameraPair: false }),
    ]);
    renderPage();
    await tileLink("DSC01101.ARW");
    const [pairTile, soloTile] = tiles();
    expect(within(pairTile).getByText("RAW+JPEG")).toBeInTheDocument();
    expect(within(soloTile).queryByText("RAW+JPEG")).not.toBeInTheDocument();
  });

  it("puts the markers below the checkbox on a tile too narrow for both", async () => {
    listing([
      asset(1, { graphStatus: "NEEDS_REVIEW", displayWidth: 2000, displayHeight: 3000 }),
      asset(2, { graphStatus: "NEEDS_REVIEW" }),
    ]);
    renderPage();
    await tileLink("photo1.jpg");
    const [portrait, landscape] = tiles();
    expect(within(portrait).getByText("NEEDS_REVIEW").parentElement).toHaveClass("top-7");
    expect(within(landscape).getByText("NEEDS_REVIEW").parentElement).toHaveClass("top-1");
  });

  it("shows the match strip for a search", async () => {
    listing([asset(1, { transcriptMatch: { startMs: 1800, text: "the gondola" } })]);
    renderPage("/assets?view=grid&q=gondola");
    await tileLink("photo1.jpg");
    expect(within(tiles()[0]).getByText("At 0:01 · “the gondola”")).toBeInTheDocument();
  });

  it("steps the row height within 100-400 and keeps it over a reload", async () => {
    listing([asset(1)]);
    const user = userEvent.setup();
    const first = renderPage();
    await tileLink("photo1.jpg");
    const slider = screen.getByRole("slider", { name: "Row height" });
    expect(slider).toHaveAttribute("aria-valuetext", "180 px rows");
    expect(tiles()[0]).toHaveStyle({ height: "180px", width: "270px" });
    await user.click(screen.getByRole("button", { name: "Larger rows" }));
    expect(slider).toHaveAttribute("aria-valuetext", "200 px rows");
    expect(tiles()[0]).toHaveStyle({ height: "200px", width: "300px" });
    await user.click(screen.getByRole("button", { name: "Smaller rows" }));
    await user.click(screen.getByRole("button", { name: "Smaller rows" }));
    expect(slider).toHaveValue("160");
    first.unmount();
    renderPage();
    await tileLink("photo1.jpg");
    expect(screen.getByRole("slider", { name: "Row height" })).toHaveValue("160");
    fireEvent.change(screen.getByRole("slider", { name: "Row height" }), { target: { value: "400" } });
    expect(screen.getByRole("button", { name: "Larger rows" })).toBeDisabled();
    fireEvent.change(screen.getByRole("slider", { name: "Row height" }), { target: { value: "100" } });
    expect(screen.getByRole("button", { name: "Smaller rows" })).toBeDisabled();
  });

  it("hides the row height control in the table view and restores its value on switching back to grid", async () => {
    listing([asset(1)]);
    const user = userEvent.setup();
    renderPage("/assets?view=table&sections=none");
    expect(await screen.findByRole("table")).toBeInTheDocument();
    expect(screen.queryByRole("slider", { name: "Row height" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Smaller rows" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Larger rows" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("radio", { name: "Grid" }));
    await tileLink("photo1.jpg");
    expect(screen.getByRole("slider", { name: "Row height" })).toHaveValue("180");
    await user.click(screen.getByRole("button", { name: "Larger rows" }));
    expect(screen.getByRole("slider", { name: "Row height" })).toHaveValue("200");

    await user.click(screen.getByRole("radio", { name: "Table" }));
    expect(await screen.findByRole("table")).toBeInTheDocument();
    expect(screen.queryByRole("slider", { name: "Row height" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Smaller rows" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Larger rows" })).not.toBeInTheDocument();
    expect(window.localStorage.getItem("branchdam.assetList.rowHeight")).toBe("200");

    await user.click(screen.getByRole("radio", { name: "Grid" }));
    await tileLink("photo1.jpg");
    expect(screen.getByRole("slider", { name: "Row height" })).toHaveValue("200");
    expect(screen.getByRole("button", { name: "Smaller rows" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Larger rows" })).toBeInTheDocument();
  });
});

describe("AssetListPage grid version stacks", () => {
  const root = () => asset(1, { fileName: "PXL_1.dng", stackCount: 2 });
  const versions = () => [asset(11, { fileName: "PXL_1.jpg" }), asset(12, { fileName: "PXL_1.RAW-02.dng" })];

  beforeEach(() => {
    vi.mocked(api.getAssetStack).mockReset();
    vi.mocked(api.getAssetStack).mockResolvedValue({ assets: versions() });
  });

  it("asks for stacked rows, and for unstacked ones once the toggle is off", async () => {
    listing([root()]);
    renderPage();
    await tileLink("PXL_1.dng");
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ limit: 100 }));
    expect(vi.mocked(api.listAssets).mock.calls.every(([p]) => p?.stack !== false)).toBe(true);

    vi.mocked(api.listAssets).mockClear();
    await userEvent.click(screen.getByRole("checkbox", { name: "Stack versions" }));
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ stack: false, limit: 100 })));
    expect(query().get("stack")).toBe("false");
  });

  it("shows +2 versions on a stacked tile and nothing on a plain one", async () => {
    listing([root(), asset(2)]);
    renderPage();
    await tileLink("PXL_1.dng");
    const badge = screen.getByRole("button", { name: "+2 versions of PXL_1.dng" });
    expect(badge).toHaveTextContent("+2");
    expect(badge).not.toHaveTextContent("versions");
    expect(badge).toHaveAttribute("aria-expanded", "false");
    expect(screen.getAllByRole("button", { name: /versions? of / })).toHaveLength(1);
  });

  it("puts the version button in the badge row with the companion and duration badges", async () => {
    listing([asset(1, { fileName: "PXL_1.dng", stackCount: 2, companionCount: 2, durationSec: 65 }), asset(2)]);
    renderPage();
    await tileLink("PXL_1.dng");
    const badge = screen.getByRole("button", { name: "+2 versions of PXL_1.dng" });
    const companion = screen.getByText("2 companions");
    const row = badge.closest("div.flex-wrap");
    expect(row).not.toBeNull();
    expect(row).toContainElement(companion);
    expect(row).toHaveTextContent("1:05");
    expect(row!.firstElementChild).toContainElement(badge);
    expect(companion.parentElement).not.toHaveTextContent("⧉");
  });

  it("expands the versions after the root and folds them again", async () => {
    listing([root(), asset(2)]);
    renderPage();
    await tileLink("PXL_1.dng");
    await userEvent.click(screen.getByRole("button", { name: "+2 versions of PXL_1.dng" }));
    await waitFor(() => expect(tiles()).toHaveLength(4));
    expect(api.getAssetStack).toHaveBeenCalledWith(1, expect.not.objectContaining({ stack: false }));
    expect(tiles().map((t) => t.getAttribute("data-tile"))).toEqual(["1", "11", "12", "2"]);
    expect(screen.getByRole("button", { name: "+2 versions of PXL_1.dng" })).toHaveAttribute("aria-expanded", "true");
    expect(tiles()[1]).toHaveAttribute("data-stack-member", "version");
    // A version says whose it is, not only by its tint.
    expect(screen.getByRole("gridcell", { name: /^PXL_1\.jpg, .*version of PXL_1\.dng/ })).toBeInTheDocument();
    // A version selects like any tile, on its own.
    await userEvent.click(screen.getByRole("checkbox", { name: "Select PXL_1.jpg" }));
    expect(screen.getByRole("checkbox", { name: "Select PXL_1.jpg" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select PXL_1.dng" })).not.toBeChecked();
    await userEvent.click(screen.getByRole("checkbox", { name: "Select PXL_1.jpg" }));

    await userEvent.click(screen.getByRole("button", { name: "+2 versions of PXL_1.dng" }));
    await waitFor(() => expect(tiles()).toHaveLength(2));
    expect(screen.getByRole("button", { name: "+2 versions of PXL_1.dng" })).toHaveAttribute("aria-expanded", "false");
  });

  it("opens and folds a stack with V on the focused tile", async () => {
    listing([root(), asset(2)]);
    renderPage();
    await tileLink("PXL_1.dng");
    const cell = screen.getByRole("gridcell", { name: /^PXL_1\.dng,/ });
    cell.focus();
    await userEvent.keyboard("v");
    await waitFor(() => expect(tiles()).toHaveLength(4));
    await userEvent.keyboard("v");
    await waitFor(() => expect(tiles()).toHaveLength(2));
  });

  it("keeps the trash unstacked and badge-free", async () => {
    listing([root()]);
    renderPage("/assets?view=grid&sections=none&lifecycleState=TRASHED");
    await tileLink("PXL_1.dng");
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ stack: false }));
    expect(screen.queryByRole("button", { name: /versions? of / })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Stack versions" })).not.toBeInTheDocument();
  });

  it("asks the day sections for stacked rows", async () => {
    vi.mocked(api.listAssetGroups).mockResolvedValue({
      groups: [{ key: "2026-08-16", label: "2026-08-16", count: 1, offset: 0 }],
    });
    listing([root()]);
    renderPage("/assets?view=grid&sections=day");
    await waitFor(() => expect(api.listAssetGroups).toHaveBeenCalled());
    await waitFor(() => expect(api.listAssets).toHaveBeenCalled());
    expect(vi.mocked(api.listAssetGroups).mock.calls.every(([p]) => p.stack !== false)).toBe(true);
    expect(vi.mocked(api.listAssets).mock.calls.every(([p]) => p?.stack !== false)).toBe(true);
    expect(screen.getByRole("checkbox", { name: "Stack versions" })).toBeChecked();
  });

  it("opens a stack inside its day section and asks only for that section's rows", async () => {
    const day = (key: string, offset: number) => ({ key, label: key, count: 1, offset });
    vi.mocked(api.listAssetGroups).mockResolvedValue({ groups: [day("2026-08-16", 0), day("2026-08-15", 1)] });
    listing([root(), asset(2)]);
    renderPage("/assets?view=grid&sections=day");
    await tileLink("PXL_1.dng");
    vi.mocked(api.listAssets).mockClear();
    await userEvent.click(screen.getByRole("button", { name: "+2 versions of PXL_1.dng" }));
    await waitFor(() => expect(tiles()).toHaveLength(4));
    expect(tiles().map((t) => t.getAttribute("data-tile"))).toEqual(["1", "11", "12", "2"]);
    expect(screen.getAllByRole("heading", { level: 2 })[0]).toHaveTextContent(/· 3$/);
    // The folded positions map back to the server's list: nothing past it.
    expect(vi.mocked(api.listAssets).mock.calls.every(([p]) => (p?.offset ?? 0) < 2)).toBe(true);
  });

  it("shows a version two open roots return once", async () => {
    const other = asset(3, { fileName: "PXL_3.dng", stackCount: 1 });
    vi.mocked(api.getAssetStack).mockImplementation(async (id: number) => ({
      assets: id === 1 ? versions() : [asset(11, { fileName: "PXL_1.jpg" })],
    }));
    listing([root(), other]);
    renderPage();
    await tileLink("PXL_1.dng");
    await userEvent.click(screen.getByRole("button", { name: "+2 versions of PXL_1.dng" }));
    await userEvent.click(screen.getByRole("button", { name: "+1 version of PXL_3.dng" }));
    await waitFor(() => expect(api.getAssetStack).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(tiles()).toHaveLength(4));
    expect(tiles().map((t) => t.getAttribute("data-tile"))).toEqual(["1", "11", "12", "3"]);
    // The shared version is labelled with the root it sits under, and the
    // second root reads collapsed.
    expect(screen.getByRole("gridcell", { name: /PXL_1\.jpg.*version of PXL_1\.dng/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "+1 version of PXL_3.dng" })).toHaveAttribute("aria-expanded", "false");
  });
});

describe("AssetListPage grid live updates", () => {
  const library = (count: number) => Array.from({ length: count }, (_, i) => asset(i + 1));
  const offsets = () => vi.mocked(api.listAssets).mock.calls.map(([params]) => params?.offset);
  const grid = () => screen.getByRole("grid");

  async function loadPages(pages: number) {
    for (let loaded = 100; loaded < pages * 100; loaded += 100) {
      scrollToEnd();
      await waitFor(() => expect(offsets()).toContain(loaded));
      await waitFor(() => expect(screen.queryByText("Loading more…")).not.toBeInTheDocument());
    }
  }

  // Moves the grid so that `past` pixels of it are above the viewport.
  function scrollGrid(past: number) {
    vi.spyOn(grid(), "getBoundingClientRect").mockReturnValue({ top: -past } as DOMRect);
    fireEvent.scroll(document);
  }

  async function liveUpdate(queryClient: QueryClient) {
    vi.mocked(api.listAssets).mockClear();
    act(() => createAssetListRefresh(queryClient)());
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
  }

  const client = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });

  it("requests only the first and the visible pages, however many are loaded", async () => {
    const assets = library(2000);
    listing(assets);
    const queryClient = client();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(20);

    await liveUpdate(queryClient);
    expect(offsets()).toEqual([0]);

    // Deep in the list: the first page, and the page under the viewport.
    scrollGrid(60_000);
    await waitFor(() => expect(screen.queryByRole("link", { name: "photo1.jpg" })).not.toBeInTheDocument());
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    const shown = screen.getAllByRole("link", { name: /^photo\d+\.jpg$/ })[0].getAttribute("aria-label")!;
    const id = Number(/\d+/.exec(shown)![0]);
    assets[id - 1] = asset(id, { fileName: "renamed.jpg" });
    await liveUpdate(queryClient);
    expect(await tileLink("renamed.jpg")).toBeInTheDocument();
    expect(offsets().length).toBeLessThanOrEqual(3);
    expect(offsets()[0]).toBe(0);
  }, 30_000);

  it("requests a page a refresh skipped once its rows are mounted", async () => {
    const assets = library(1000);
    listing(assets);
    const queryClient = client();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(10);
    assets[499] = asset(500, { fileName: "renamed.jpg" });
    await liveUpdate(queryClient);
    expect(offsets()).toEqual([0]);

    vi.mocked(api.listAssets).mockClear();
    // 3 tiles of 270 px to a row in jsdom's width; find the row of asset 500.
    const perRow = within(screen.getAllByRole("row")[0]).getAllByRole("gridcell").length;
    scrollGrid(Math.floor(499 / perRow) * 184);
    expect(await tileLink("renamed.jpg")).toBeInTheDocument();
    expect(offsets()).toContain(400);
    expect(offsets().length).toBeLessThanOrEqual(2);
  }, 30_000);

  it("drops the pages past a shrunken list without requesting each", async () => {
    const assets = library(2000);
    listing(assets);
    const queryClient = client();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(20);
    scrollGrid(88_000);
    await waitFor(() => expect(screen.queryByRole("link", { name: "photo1.jpg" })).not.toBeInTheDocument());
    await tileLink("photo1490.jpg");
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    const element = grid();
    assets.splice(500);
    listing(assets);
    await liveUpdate(queryClient);
    // A browser clamps the scroll position to the now shorter grid.
    vi.spyOn(element, "getBoundingClientRect").mockReturnValue({ top: 500 - parseInt(element.style.height) } as DOMRect);
    fireEvent.scroll(document);
    const data = () => queryClient.getQueryCache().findAll({ queryKey: ["assets", "infinite"] })[0].state.data;
    await waitFor(() => expect((data() as { pages: unknown[] }).pages).toHaveLength(5));
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    expect(offsets().length).toBeLessThanOrEqual(5);
  }, 30_000);

  it("keeps one refresh bounded when many assets were added", async () => {
    const assets = library(3000);
    listing(assets);
    const queryClient = client();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(30);
    scrollGrid(88_000);
    await tileLink("photo1490.jpg");
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    assets.unshift(...Array.from({ length: 1300 }, (_, i) => asset(10_000 + i)));
    await liveUpdate(queryClient);
    // Stale pages are requested one after another; give them time to show.
    await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
    expect(offsets().length).toBeLessThanOrEqual(7);

    // The allowance is used up: only a scroll that can move the grid renews it.
    const spent = offsets().length;
    const panel = document.body.appendChild(document.createElement("div"));
    fireEvent.scroll(panel);
    await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
    panel.remove();
    expect(offsets()).toHaveLength(spent);
    fireEvent.scroll(document);
    await waitFor(() => expect(offsets().length).toBeGreaterThan(spent));
  }, 30_000);

  it("ignores a page answer from before a refresh that changed nothing on screen", async () => {
    const assets = library(1000);
    listing(assets);
    const queryClient = client();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(10);
    await liveUpdate(queryClient);

    // The request for asset 500's page answers late, with what it read.
    const answer = vi.mocked(api.listAssets).getMockImplementation()!;
    let release = () => {};
    vi.mocked(api.listAssets).mockImplementationOnce(async (params) => {
      const page = await answer(params);
      await new Promise<void>((resolve) => (release = resolve));
      return page;
    });
    const element = grid();
    const top = vi.spyOn(element, "getBoundingClientRect");
    const scroll = (past: number) => {
      top.mockReturnValue({ top: -past } as DOMRect);
      fireEvent.scroll(document);
    };
    const perRow = within(screen.getAllByRole("row")[0]).getAllByRole("gridcell").length;
    const asset500 = Math.floor(499 / perRow) * 184;
    scroll(asset500);
    await waitFor(() => expect(offsets()).toContain(400));
    scroll(0);
    await tileLink("photo1.jpg");

    assets[499] = asset(500, { fileName: "renamed.jpg" });
    await liveUpdate(queryClient);
    await act(async () => release());
    scroll(asset500);
    expect(await tileLink("renamed.jpg")).toBeInTheDocument();
  }, 30_000);

  it("requests a stale page again after its request failed", async () => {
    const assets = library(1000);
    listing(assets);
    const queryClient = client();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(10);
    assets[499] = asset(500, { fileName: "renamed.jpg" });
    await liveUpdate(queryClient);

    vi.mocked(api.listAssets).mockClear();
    vi.mocked(api.listAssets).mockRejectedValueOnce(new Error("unavailable"));
    const perRow = within(screen.getAllByRole("row")[0]).getAllByRole("gridcell").length;
    const asset500 = Math.floor(499 / perRow) * 184;
    scrollGrid(asset500);
    await waitFor(() => expect(offsets()).toContain(400));
    await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
    expect(offsets().filter((o) => o === 400)).toHaveLength(1);
    expect(screen.queryByRole("link", { name: "renamed.jpg" })).not.toBeInTheDocument();

    scrollGrid(0);
    await tileLink("photo1.jpg");
    scrollGrid(asset500);
    expect(await tileLink("renamed.jpg")).toBeInTheDocument();
  }, 30_000);

  it("shows no asset twice after a refresh shifts the offsets", async () => {
    const assets = library(300);
    listing(assets);
    const queryClient = client();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(3);
    assets.unshift(asset(1000));
    await liveUpdate(queryClient);
    await tileLink("photo1000.jpg");
    scrollGrid(5_000);
    await waitFor(() => expect(screen.queryByRole("link", { name: "photo1000.jpg" })).not.toBeInTheDocument());
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    const names = screen.getAllByRole("link", { name: /^photo\d+\.jpg$/ }).map((l) => l.getAttribute("aria-label"));
    expect(new Set(names).size).toBe(names.length);
  });

  it("keeps the loaded pages over browser back without requesting them all again", async () => {
    listing(library(500));
    const queryClient = client();
    const user = userEvent.setup();
    renderPage(undefined, queryClient);
    await tileLink("photo1.jpg");
    await loadPages(5);
    // jsdom has no layout: place the grid by its scroller's scroll position.
    const scroller = document.documentElement;
    const rect = vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
      return { top: this === scroller ? 0 : -scroller.scrollTop } as DOMRect;
    });
    scroller.scrollTop = 600;
    fireEvent.scroll(document);
    // A tile on screen: one above it would move the rows the position is in.
    await user.dblClick(await tileLink("photo14.jpg"));
    vi.mocked(api.listAssets).mockClear();
    scroller.scrollTop = 0;
    await user.click(screen.getByRole("button", { name: "Back" }));
    await tileLink("photo1.jpg");
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    expect(scroller.scrollTop).toBe(600);
    expect(offsets()).toEqual([0]);
    expect(queryClient.getQueryCache().findAll({ queryKey: ["assets", "infinite"] })[0].state.data).toMatchObject({
      pageParams: [0, 100, 200, 300, 400],
    });
    rect.mockRestore();
  });
});
