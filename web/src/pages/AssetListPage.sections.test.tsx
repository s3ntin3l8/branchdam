import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import { createAssetListRefresh } from "../hooks/queries";
import type { Asset, AssetGroup, AssetListParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listAssetGroups: vi.fn(),
    bulkAssets: vi.fn(),
    purgeTrash: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getFaceStatus: vi.fn().mockResolvedValue({ enabled: false }),
    listFaceClusters: vi.fn().mockResolvedValue({ clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: true, configured: true }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    me: vi.fn().mockResolvedValue({ attributionUserId: 0, isAdmin: false }),
  },
}));

function asset(id: number): Asset {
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
  };
}

// library serves groups of the given sizes over photo1, photo2, …
function library(groups: (Partial<AssetGroup> & { key: string; count: number })[], truncated = false) {
  let offset = 0;
  const full: AssetGroup[] = groups.map((g) => {
    const group = { label: g.key, offset, ...g };
    offset += g.count;
    return group;
  });
  const assets = Array.from({ length: offset }, (_, i) => asset(i + 1));
  vi.mocked(api.listAssetGroups).mockResolvedValue({ groups: full, truncated });
  vi.mocked(api.listAssets).mockImplementation(async (params: AssetListParams = {}) => ({
    assets: assets.slice(params.offset ?? 0, (params.offset ?? 0) + (params.limit ?? 50)),
    total: assets.length,
  }));
  return full;
}

const CurrentSearch = () => <output aria-label="Current URL query">{useLocation().search}</output>;
const query = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");

// Each render is its own history entry, as the grid remembers its position by
// entry.
let entries = 0;

function renderPage(
  url = "/assets?view=grid",
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[{ pathname: "/assets", search: url.slice("/assets".length), key: `entry-${++entries}` }]}>
        <Routes>
          <Route path="/assets" element={<><AssetListPage /><CurrentSearch /></>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

// jsdom has no layout: the grid sits at the top of the document and moves
// with its scroll position.
const scroller = () => document.documentElement;
function layOut() {
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    return { top: this === scroller() ? 0 : -scroller().scrollTop, height: 0 } as DOMRect;
  });
}

function scrollTo(top: number) {
  scroller().scrollTop = top;
  fireEvent.scroll(document);
}

const offsets = () => vi.mocked(api.listAssets).mock.calls.map(([params]) => params?.offset);
const tileLink = (name: string) => screen.findByRole("link", { name });
const section = (name: string) => screen.getByRole("rowgroup", { name });
const cellName = (id: number) => new RegExp(`^photo${id}\\.jpg,`);
const cell = (id: number) => screen.getByRole("gridcell", { name: cellName(id) });
async function focusCell(id: number) {
  const tile = await screen.findByRole("gridcell", { name: cellName(id) });
  act(() => tile.focus());
  return tile;
}
const tz = -new Date().getTimezoneOffset();
const day = (key: string) =>
  new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short", year: "numeric", timeZone: "UTC" }).format(
    new Date(`${key}T00:00:00Z`),
  );
const month = (key: string) =>
  new Intl.DateTimeFormat(undefined, { month: "long", year: "numeric", timeZone: "UTC" }).format(new Date(`${key}-01T00:00:00Z`));

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  window.localStorage.clear();
  scroller().scrollTop = 0;
  vi.mocked(api.listAssets).mockReset();
  vi.mocked(api.listAssetGroups).mockReset();
  vi.mocked(api.bulkAssets).mockReset();
});
afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
});

const months = () =>
  library([
    { key: "2026-08", count: 150 },
    { key: "2026-07", count: 150 },
    { key: "2025-03", count: 150 },
    { key: "none", count: 2 },
  ]);

describe("AssetListPage grid sections", () => {
  it("splits the grid into days by default, with label, place and count", async () => {
    library([
      { key: "2026-08-16", count: 2, place: "Lisbon, Portugal" },
      { key: "2026-08-15", count: 1 },
    ]);
    renderPage();
    await tileLink("photo1.jpg");
    expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ groupBy: "day", tzOffsetMin: tz }));
    expect(api.listAssets).toHaveBeenCalledWith(
      expect.objectContaining({ groupBy: "day", tzOffsetMin: tz, sort: "captured_desc", limit: 100, offset: 0 }),
    );
    // One request fills both days.
    expect(api.listAssets).toHaveBeenCalledTimes(1);
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      `${day("2026-08-16")} · Lisbon, Portugal · 2`,
      `${day("2026-08-15")} · 1`,
    ]);
    const secondDay = section(day("2026-08-15"));
    expect(within(secondDay).getByRole("link", { name: "photo3.jpg" })).toBeInTheDocument();
    expect(screen.getByRole("grid", { name: "Assets" })).toHaveAttribute("aria-rowcount", "2");
    expect(within(secondDay).getByRole("row")).toHaveAttribute("aria-rowindex", "2");
    expect(screen.getByText("3 rows, versions stacked")).toBeInTheDocument();
    const sort = screen.getByRole("combobox", { name: "Sort" });
    expect(within(sort).getAllByRole("option").map((o) => o.textContent)).toEqual(["Captured (newest)", "Captured (oldest)"]);
  });

  it("moves and extends ranges across section boundaries in either direction", async () => {
    library([{ key: "2026-08-16", count: 3 }, { key: "2026-08-15", count: 3 }]);
    const user = userEvent.setup();
    renderPage();
    await focusCell(3);
    await user.keyboard("{ArrowRight}");
    expect(cell(4)).toHaveFocus();
    await user.keyboard("{ArrowLeft}");
    expect(cell(3)).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(cell(6)).toHaveFocus();
    await user.keyboard("{ArrowUp}");
    expect(cell(3)).toHaveFocus();
    await user.keyboard("{Shift>}{ArrowRight}{/Shift}");
    expect(cell(4)).toHaveFocus();
    expect(screen.getAllByRole("gridcell", { selected: true })).toEqual([cell(3), cell(4)]);
    await user.keyboard("{Escape}{Home}{PageDown}");
    expect(cell(4)).toHaveFocus();
    expect(screen.queryByLabelText("Bulk selection actions")).not.toBeInTheDocument();
    await user.keyboard("{PageUp}{Control>}a{/Control}");
    expect(cell(1)).toHaveFocus();
    expect(screen.getByText("All 6 matching selected")).toBeInTheDocument();
  });

  it("shift-clicks a range across day sections and shrinks it from the same anchor", async () => {
    library([{ key: "2026-08-16", count: 3 }, { key: "2026-08-15", count: 3 }]);
    const user = userEvent.setup();
    renderPage();
    await focusCell(2);
    await user.keyboard(" ");
    fireEvent.click(await tileLink("photo5.jpg"), { shiftKey: true });
    expect(screen.getAllByRole("gridcell", { selected: true })).toEqual([cell(2), cell(3), cell(4), cell(5)]);
    fireEvent.click(await tileLink("photo3.jpg"), { shiftKey: true });
    expect(screen.getAllByRole("gridcell", { selected: true })).toEqual([cell(2), cell(3)]);
  });

  it("selects only loaded tiles in a range spanning an unloaded section", async () => {
    library([{ key: "2026-08", count: 150 }, { key: "2026-07", count: 200 }, { key: "2026-06", count: 1 }]);
    const serve = vi.mocked(api.listAssets).getMockImplementation()!;
    vi.mocked(api.listAssets).mockImplementation((params = {}) =>
      params.offset === 0 || params.offset === 350 ? serve(params) : new Promise(() => {}),
    );
    layOut();
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=month");
    await focusCell(1);
    await user.keyboard(" ");
    fireEvent.keyDown(screen.getByRole("slider", { name: "Timeline" }), { key: "End" });
    fireEvent.click(await tileLink("photo351.jpg"), { shiftKey: true });
    const bar = screen.getByLabelText("Bulk selection actions");
    // All of the first loaded chunk counts, including rows outside the viewport.
    expect(within(bar).getByText("101 selected")).toBeInTheDocument();
    expect(within(bar).getByText("Only loaded assets are selected.")).toBeInTheDocument();
  });

  it("keeps focus until an unloaded section arrives and moves to its actual first row", async () => {
    library([{ key: "2026-08", count: 100 }, { key: "2026-07", count: 4 }]);
    const serve = vi.mocked(api.listAssets).getMockImplementation()!;
    let release = () => {};
    const held = new Promise<void>((resolve) => (release = resolve));
    vi.mocked(api.listAssets).mockImplementation(async (params = {}) => {
      const page = await serve(params);
      if (params.offset === 100) await held;
      return {
        ...page,
        // Estimates fit four tiles per row. The second section actually fits two.
        assets: page.assets.map((asset) => ({
          ...asset,
          displayWidth: asset.id <= 100 ? 1100 : 3000,
          displayHeight: 1000,
        })),
      };
    });
    layOut();
    renderPage("/assets?view=grid&sections=month");
    await focusCell(4);
    expect(screen.getByRole("grid", { name: "Assets" })).toHaveAttribute("aria-rowcount", "-1");
    for (let row = 1; row < 25; row++) {
      fireEvent.keyDown(document.activeElement!, { key: "ArrowDown" });
      expect(document.activeElement).toHaveAttribute("data-asset-id", String((row + 1) * 4));
    }
    expect(cell(100)).toHaveFocus();
    expect(offsets()).toEqual([0]);
    fireEvent.keyDown(cell(100), { key: "ArrowDown", shiftKey: true });
    await waitFor(() => expect(offsets()).toContain(100));
    expect(cell(100)).toHaveFocus();
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    expect(screen.getByText("Only loaded assets are selected.")).toBeInTheDocument();
    await act(async () => release());
    await waitFor(() => expect(cell(102)).toHaveFocus());
    expect(cell(102).closest("[role=row]")).toHaveAttribute("aria-rowindex", "26");
    expect(screen.getByRole("grid", { name: "Assets" })).toHaveAttribute("aria-rowcount", "27");
    expect(screen.getByText("1 selected")).toBeInTheDocument();
  });

  it("can retry a keyboard fetch that failed offscreen without taking focus back", async () => {
    library([{ key: "2026-08", count: 100 }, { key: "2026-07", count: 1 }]);
    const serve = vi.mocked(api.listAssets).getMockImplementation()!;
    let attempts = 0;
    vi.mocked(api.listAssets).mockImplementation(async (params = {}) => {
      if (params.offset === 100 && attempts++ === 0) throw new Error("Page failed");
      return serve(params);
    });
    layOut();
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=month");
    await focusCell(1);
    await user.keyboard("{End}{ArrowRight}");
    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(cell(100)).toHaveFocus();
    await user.click(retry);
    await waitFor(() => expect(retry).not.toBeInTheDocument());
    expect(attempts).toBe(2);
    expect(cell(100)).not.toHaveFocus();
    // The successful retry put the tile in the cache. Use it on the next move.
    await focusCell(100);
    await user.keyboard("{ArrowRight}");
    expect(cell(101)).toHaveFocus();
  });

  it("tabs through the section controls and enters and leaves the tile grid once", async () => {
    library([{ key: "2026-08-16", count: 3 }, { key: "2026-08-15", count: 3 }]);
    const user = userEvent.setup();
    renderPage();
    await tileLink("photo1.jpg");
    const first = screen.getByRole("button", { name: `Select ${day("2026-08-16")}` });
    const second = screen.getByRole("button", { name: `Select ${day("2026-08-15")}` });
    act(() => first.focus());
    await user.tab();
    expect(second).toHaveFocus();
    await user.keyboard(" ");
    expect(await screen.findByRole("button", { name: `Deselect ${day("2026-08-15")}` })).toBe(second);
    // The section button can briefly be disabled while loading its selection.
    act(() => second.focus());
    await user.tab();
    expect(cell(1)).toHaveFocus();
    await user.keyboard("{ArrowRight}");
    await user.tab();
    expect(screen.getByRole("slider", { name: "Timeline" })).toHaveFocus();
    await user.tab({ shift: true });
    expect(cell(2)).toHaveFocus();
  });

  it("keeps a focused tile through windowing and restores focus when its row changes", async () => {
    months();
    layOut();
    renderPage("/assets?view=grid&sections=month");
    const tile = await focusCell(3);
    scrollTo(3000);
    expect(screen.queryByRole("gridcell", { name: cellName(5) })).not.toBeInTheDocument();
    expect(tile).toHaveFocus();
    fireEvent.change(screen.getByRole("slider", { name: /row height/i }), { target: { value: "400" } });
    expect(tile).not.toBeInTheDocument();
    expect(cell(3)).toHaveFocus();
  });

  it("names the groups without a value", async () => {
    library([{ key: "none", count: 1 }]);
    renderPage();
    await tileLink("photo1.jpg");
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent("No date · 1");
  });

  it("switches to place sections and disables the sort", async () => {
    library([{ key: "2026-08-16", count: 2 }]);
    const user = userEvent.setup();
    renderPage();
    await tileLink("photo1.jpg");
    library([
      { key: "PT/Lisbon", label: "Lisbon, Portugal", count: 1 },
      { key: "none", count: 1 },
    ]);
    await user.selectOptions(screen.getByRole("combobox", { name: "Sections" }), "place");
    expect(query().get("sections")).toBe("place");
    await waitFor(() => expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ groupBy: "place" })));
    await waitFor(() => expect(screen.getByRole("heading", { name: "Lisbon, Portugal · 1" })).toBeInTheDocument());
    expect(screen.getByRole("heading", { name: "No location · 1" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Sort" })).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Sort" })).toHaveAccessibleDescription("Each section is ordered newest capture first");
    expect(screen.queryByRole("slider", { name: "Timeline" })).not.toBeInTheDocument();
  });

  it.each([
    ["a smart search", "/assets?view=grid&smart=boat"],
    ["a search ordered by relevance", "/assets?view=grid&q=boat"],
    ["the relevance sort", "/assets?view=grid&smart=boat&sort=relevance&sections=month"],
  ])("is flat during %s", async (_, url) => {
    library([{ key: "2026-08-16", count: 1 }]);
    renderPage(url);
    await tileLink("photo1.jpg");
    const control = screen.getByRole("combobox", { name: "Sections" });
    expect(control).toBeDisabled();
    expect(control).toHaveAccessibleDescription("Sections are off while results are ordered by relevance");
    expect(api.listAssetGroups).not.toHaveBeenCalled();
    for (const [params] of vi.mocked(api.listAssets).mock.calls) expect(params).not.toHaveProperty("groupBy");
  });

  it("sections a search once a capture order is picked", async () => {
    library([{ key: "2026-08-16", count: 1 }]);
    renderPage("/assets?view=grid&q=boat&sort=captured_asc");
    await tileLink("photo1.jpg");
    expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ q: "boat", sort: "captured_asc" }));
  });

  it("selects and deselects a whole section, loaded or not", async () => {
    library([
      { key: "2026-08", count: 650 },
      { key: "2026-07", count: 2 },
    ]);
    vi.mocked(api.bulkAssets).mockResolvedValue({ total: 650, succeeded: 650, failed: 0, errors: [], hasMore: false });
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=month");
    await tileLink("photo1.jpg");
    await user.click(screen.getByRole("button", { name: `Select ${month("2026-08")}` }));
    const bar = await screen.findByLabelText("Bulk selection actions");
    expect(within(bar).getByText(/650 selected/i)).toBeInTheDocument();
    expect(offsets()).toContain(500);
    await user.click(screen.getByRole("button", { name: `Deselect ${month("2026-08")}` }));
    await waitFor(() => expect(screen.queryByLabelText("Bulk selection actions")).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: `Select ${month("2026-08")}` })).toBeInTheDocument();
  });

  it("reads a section again when it moves while being read", async () => {
    const groups = library([{ key: "2026-08-16", count: 2 }]);
    const user = userEvent.setup();
    renderPage();
    await tileLink("photo1.jpg");
    const moved = [{ ...groups[0], offset: 1, count: 1 }];
    vi.mocked(api.listAssetGroups).mockResolvedValueOnce({ groups }).mockResolvedValue({ groups: moved });
    vi.mocked(api.listAssets).mockClear();
    await user.click(screen.getByRole("button", { name: `Select ${day("2026-08-16")}` }));
    expect(within(await screen.findByLabelText("Bulk selection actions")).getByText(/1 selected/i)).toBeInTheDocument();
    // The selection also counts the unstacked matches (limit 1, no offset).
    expect(offsets()).toEqual([0, 1, undefined]);
  });

  it("jumps to a section from the timeline, requesting its offset", async () => {
    months();
    layOut();
    renderPage("/assets?view=grid&sections=month");
    await tileLink("photo1.jpg");
    expect(offsets()).toEqual([0]);
    const slider = screen.getByRole("slider", { name: "Timeline" });
    expect(slider).toHaveAttribute("aria-valuetext", month("2026-08"));
    slider.focus();
    fireEvent.keyDown(slider, { key: "ArrowDown" });
    expect(slider).toHaveAttribute("aria-valuetext", month("2026-07"));
    await waitFor(() => expect(offsets()).toContain(150));
    fireEvent.keyDown(slider, { key: "ArrowDown" });
    expect(slider).toHaveAttribute("aria-valuetext", month("2025-03"));
    await waitFor(() => expect(offsets()).toContain(300));
    await tileLink("photo301.jpg");
    // Its header is at the top of the view.
    expect(scroller().scrollTop).toBe(parseFloat(section(month("2025-03")).style.top));
    fireEvent.keyDown(slider, { key: "ArrowUp" });
    expect(slider).toHaveAttribute("aria-valuetext", month("2026-07"));
    fireEvent.keyDown(slider, { key: "End" });
    expect(slider).toHaveAttribute("aria-valuetext", "No date");
    fireEvent.keyDown(slider, { key: "Home" });
    expect(slider).toHaveAttribute("aria-valuetext", month("2026-08"));
    expect(scroller().scrollTop).toBe(0);
  });

  it("keeps the view in place when a section above it loads", async () => {
    library([
      { key: "2026-08", count: 150 },
      { key: "2026-07", count: 150 },
      { key: "2026-06", count: 150 },
    ]);
    // Portrait assets make loaded sections another height than estimated.
    // July's tail answers late, after the jump to June has settled.
    const serve = vi.mocked(api.listAssets).getMockImplementation()!;
    let release = () => {};
    const held = new Promise<void>((resolve) => (release = resolve));
    vi.mocked(api.listAssets).mockImplementation(async (params = {}) => {
      const page = await serve(params);
      if (params.offset !== 250) return page;
      await held;
      return { ...page, assets: page.assets.map((a) => ({ ...a, displayWidth: 1000, displayHeight: 3000 })) };
    });
    layOut();
    renderPage("/assets?view=grid&sections=month");
    await tileLink("photo1.jpg");
    fireEvent.keyDown(screen.getByRole("slider", { name: "Timeline" }), { key: "End" });
    await tileLink("photo301.jpg");
    const top = () => parseFloat(section(month("2026-06")).style.top);
    const before = top();
    expect(scroller().scrollTop).toBe(before);
    await act(async () => release());
    await waitFor(() => expect(top()).not.toBeCloseTo(before, 0));
    expect(scroller().scrollTop).toBeCloseTo(top(), 0);
  });

  it("mounts only the sections near the viewport and requests no others", async () => {
    months();
    layOut();
    renderPage("/assets?view=grid&sections=month");
    await tileLink("photo1.jpg");
    expect(screen.getAllByTestId("asset-tile").length).toBeLessThan(100);
    expect(screen.queryByRole("rowgroup", { name: month("2025-03") })).not.toBeInTheDocument();
    expect(offsets()).toEqual([0]);
  });

  it("refetches only the chunks on screen after a live update", async () => {
    months();
    layOut();
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderPage("/assets?view=grid&sections=month", queryClient);
    await tileLink("photo1.jpg");
    const slider = screen.getByRole("slider", { name: "Timeline" });
    fireEvent.keyDown(slider, { key: "ArrowDown" });
    fireEvent.keyDown(slider, { key: "ArrowDown" });
    await tileLink("photo301.jpg");
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    vi.mocked(api.listAssets).mockClear();
    vi.mocked(api.listAssetGroups).mockClear();
    act(() => createAssetListRefresh(queryClient)());
    await waitFor(() => expect(api.listAssetGroups).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    expect(offsets()).not.toContain(0);
    // Back at the top, the stale chunk is requested again.
    scrollTo(0);
    await waitFor(() => expect(offsets()).toContain(0));
  });

  it("says when there are more sections than it shows", async () => {
    library([{ key: "2026-08-16", count: 1 }], true);
    renderPage();
    await tileLink("photo1.jpg");
    expect(screen.getByText(/Showing the first 1 sections\. Narrow the filters/)).toBeInTheDocument();
  });

  it("keeps the sections choice through Clear Filters and leaves the table alone", async () => {
    library([{ key: "PT/Lisbon", label: "Lisbon, Portugal", count: 1 }]);
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=camera&tag=x");
    await tileLink("photo1.jpg");
    await user.click(screen.getByRole("button", { name: "Clear Filters" }));
    expect(query().get("sections")).toBe("camera");
    vi.mocked(api.listAssetGroups).mockClear();
    await user.click(screen.getByRole("radio", { name: "Table" }));
    expect(screen.queryByRole("combobox", { name: "Sections" })).not.toBeInTheDocument();
    expect(api.listAssetGroups).not.toHaveBeenCalled();
  });
});

describe("AssetListPage section selection past the request limits", () => {
  it("sends a bulk edit in requests of at most 5000 ids", async () => {
    library([{ key: "2026", count: 5200 }]);
    vi.mocked(api.bulkAssets).mockResolvedValue({ total: 0, succeeded: 0, failed: 0, errors: [], hasMore: false });
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=year");
    await tileLink("photo1.jpg");
    await user.click(screen.getByRole("button", { name: "Select 2026" }));
    const bar = await screen.findByLabelText("Bulk selection actions");
    await user.click(within(bar).getByRole("button", { name: /rating/i }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: /apply|confirm|set/i }));
    await waitFor(() => expect(api.bulkAssets).toHaveBeenCalledTimes(2));
    expect(vi.mocked(api.bulkAssets).mock.calls.map(([body]) => body.nodeIds?.length)).toEqual([5000, 200]);
  }, 30_000);

  it("purges a trashed section in requests of at most 1000 ids", async () => {
    library([{ key: "2026", count: 1200 }]);
    const serve = vi.mocked(api.listAssets).getMockImplementation()!;
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      const page = await serve(params);
      return { ...page, assets: page.assets.map((a) => ({ ...a, lifecycleState: "TRASHED" as const })) };
    });
    vi.mocked(api.me).mockResolvedValue({ attributionUserId: 0, isAdmin: true } as Awaited<ReturnType<typeof api.me>>);
    vi.mocked(api.purgeTrash).mockResolvedValue({ purged: [], skipped: [], hasMore: false, nextAfterId: 0 });
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=year&lifecycleState=TRASHED");
    await tileLink("photo1.jpg");
    await user.click(screen.getByRole("button", { name: "Select 2026" }));
    await user.click(await screen.findByRole("button", { name: "Delete permanently" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: /delete/i }));
    await waitFor(() => expect(api.purgeTrash).toHaveBeenCalledTimes(2));
    expect(vi.mocked(api.purgeTrash).mock.calls.map(([body]) => body.assetIds?.length)).toEqual([1000, 200]);
  }, 30_000);
});

describe("AssetListPage person sections", () => {
  // Anna and Ben share photo1; photo3 shows nobody named.
  function people() {
    vi.mocked(api.getFaceStatus).mockResolvedValue({ enabled: true } as Awaited<ReturnType<typeof api.getFaceStatus>>);
    // The server sends no offset for a person group.
    vi.mocked(api.listAssetGroups).mockResolvedValue({
      groups: [
        { key: "7", label: "Anna", count: 2 },
        { key: "9", label: "Ben", count: 1 },
        { key: "none", label: "none", count: 1 },
      ] as AssetGroup[],
      total: 3,
    });
    const by: Record<string, number[]> = { "7": [1, 2], "9": [1], none: [3] };
    vi.mocked(api.listAssets).mockImplementation(async (params: AssetListParams = {}) => {
      const ids = by[params.personId ?? ""] ?? [];
      const page = ids.slice(params.offset ?? 0, (params.offset ?? 0) + (params.limit ?? 50));
      return { assets: page.map(asset), total: ids.length };
    });
  }

  it("shows one section per person, loaded by personId, with a shared asset in both", async () => {
    people();
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=person");
    await screen.findAllByRole("link", { name: "photo1.jpg" });
    expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ groupBy: "person" }));
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      "Anna · 2",
      "Ben · 1",
      "No named person · 1",
    ]);
    expect(vi.mocked(api.listAssets).mock.calls.map(([p]) => [p?.personId, p?.offset, p?.groupBy])).toEqual(
      expect.arrayContaining([["7", 0, undefined], ["9", 0, undefined], ["none", 0, undefined]]),
    );
    expect(within(section("Anna")).getByRole("link", { name: "photo1.jpg" })).toBeInTheDocument();
    expect(within(section("Ben")).getByRole("link", { name: "photo1.jpg" })).toBeInTheDocument();
    expect(screen.getByText("3 rows, versions stacked")).toBeInTheDocument();
    expect(screen.queryByRole("slider", { name: /timeline/i })).not.toBeInTheDocument();

    // Selecting one copy selects both: the selection is by id.
    const copies = screen.getAllByRole("gridcell", { name: cellName(1) });
    expect(copies).toHaveLength(2);
    act(() => copies[0].focus());
    await user.keyboard(" ");
    expect(screen.getAllByRole("gridcell", { selected: true })).toEqual(screen.getAllByRole("gridcell", { name: cellName(1) }));
    expect(screen.getAllByRole("gridcell", { selected: true })).toHaveLength(2);

    // One roving tab stop, and no repeated DOM ids, though photo1 shows twice.
    expect(screen.getAllByRole("gridcell").filter((c) => c.tabIndex === 0)).toHaveLength(1);
    const ids = Array.from(document.querySelectorAll("[id]"), (el) => el.id);
    expect(new Set(ids).size).toBe(ids.length);
  });

  it("keeps arrow navigation in the section of the second copy", async () => {
    people();
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=person");
    await screen.findAllByRole("link", { name: "photo1.jpg" });
    const second = screen.getAllByRole("gridcell", { name: cellName(1) })[1];
    act(() => second.focus());
    expect(second.tabIndex).toBe(0);
    await user.keyboard("{ArrowRight}");
    // The move goes on from Ben's copy (the third tile) to photo3, not from Anna's copy to photo2.
    expect(await screen.findByRole("gridcell", { name: cellName(3) })).toHaveFocus();
    expect(screen.getAllByRole("gridcell").filter((c) => c.tabIndex === 0)).toEqual([cell(3)]);
  });

  it("starts a shift-click range at the clicked copy of a shared asset", async () => {
    people();
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=person");
    await screen.findAllByRole("link", { name: "photo1.jpg" });
    await user.click(within(cell(3)).getByRole("checkbox"));
    // Anna's copy comes first: the range covers photo2, which sits between it and photo3.
    const first = screen.getAllByRole("gridcell", { name: cellName(1) })[0];
    await user.keyboard("{Shift>}");
    await user.click(within(first).getByRole("checkbox"));
    await user.keyboard("{/Shift}");
    expect(screen.getAllByRole("gridcell", { selected: true }).map((c) => c.getAttribute("aria-label") ?? c.textContent)).toHaveLength(4);
    expect(cell(2)).toHaveAttribute("aria-selected", "true");
  });

  it("selects a person's section", async () => {
    people();
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=person");
    await screen.findAllByRole("link", { name: "photo1.jpg" });
    await user.click(within(section("Ben")).getByRole("checkbox", { name: /select/i }));
    await waitFor(() => expect(screen.getAllByRole("gridcell", { selected: true })).toHaveLength(2));
    expect(screen.getAllByRole("gridcell", { selected: true })[0]).toHaveAccessibleName(cellName(1));
  });

  it("offers Person with face recognition off when a person is named, not for unnamed clusters", async () => {
    people();
    vi.mocked(api.getFaceStatus).mockResolvedValue({ enabled: false } as Awaited<ReturnType<typeof api.getFaceStatus>>);
    // The server returns nothing for named=yes when only unnamed clusters exist.
    vi.mocked(api.listFaceClusters).mockImplementation(async (params) =>
      (params?.named === "yes" ? { clusters: [] } : { clusters: [{ id: 1 }] }) as Awaited<ReturnType<typeof api.listFaceClusters>>,
    );
    library([{ key: "2026-08-16", count: 1 }]);
    const { unmount } = renderPage();
    await tileLink("photo1.jpg");
    expect(within(screen.getByRole("combobox", { name: "Sections" })).queryByRole("option", { name: "Person" })).toBeNull();
    unmount();

    vi.mocked(api.listFaceClusters).mockResolvedValue({ clusters: [{ id: 7 }] } as Awaited<ReturnType<typeof api.listFaceClusters>>);
    renderPage();
    await tileLink("photo1.jpg");
    expect(await within(screen.getByRole("combobox", { name: "Sections" })).findByRole("option", { name: "Person" })).toBeInTheDocument();
    expect(api.listFaceClusters).toHaveBeenCalledWith(expect.objectContaining({ named: "yes" }));
    vi.mocked(api.listFaceClusters).mockResolvedValue({ clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 });
  });

  it("offers Person only when people are enabled", async () => {
    people();
    vi.mocked(api.getFaceStatus).mockResolvedValue({ enabled: false } as Awaited<ReturnType<typeof api.getFaceStatus>>);
    library([{ key: "2026-08-16", count: 1 }]);
    const { unmount } = renderPage();
    await tileLink("photo1.jpg");
    expect(within(screen.getByRole("combobox", { name: "Sections" })).queryByRole("option", { name: "Person" })).toBeNull();
    unmount();

    vi.mocked(api.getFaceStatus).mockResolvedValue({ enabled: true } as Awaited<ReturnType<typeof api.getFaceStatus>>);
    renderPage();
    await tileLink("photo1.jpg");
    expect(await within(screen.getByRole("combobox", { name: "Sections" })).findByRole("option", { name: "Person" })).toBeInTheDocument();
  });
});

describe("a preview switched to within a section", () => {
  it("opens where its tile was on screen and scrolls by the change of its top", async () => {
    window.localStorage.setItem("branchdam.assetList.rowHeight", "100");
    library([{ key: "2026-06", count: 40 }]);
    layOut();
    const scrollBy = vi.fn();
    document.documentElement.scrollBy = scrollBy as unknown as typeof document.documentElement.scrollBy;
    try {
      renderPage("/assets?view=grid&sections=month");
      await tileLink("photo1.jpg");
      const tileOf = (id: number) => screen.getByRole("link", { name: `photo${id}.jpg` }).closest<HTMLElement>('[data-testid="asset-tile"]')!;
      const at = (id: number) => {
        const el = tileOf(id);
        const rowEl = el.closest<HTMLElement>('[role="row"]')!;
        return {
          x: parseFloat(el.style.left) || 0,
          y: parseFloat(rowEl.style.top) + (parseFloat(el.style.top) || 0),
          width: parseFloat(el.style.width),
        };
      };
      fireEvent.click(screen.getByRole("link", { name: "photo2.jpg" }), { detail: 1 });
      for (const id of [14, 20]) {
        const was = at(id);
        const onScreen = was.y - scroller().scrollTop;
        scrollBy.mockClear();
        fireEvent.click(screen.getByRole("link", { name: `photo${id}.jpg` }), { detail: 1 });
        expect(tileOf(id)).toHaveAttribute("data-expanded");
        const left = parseFloat(tileOf(id).style.left);
        expect(left).toBeLessThanOrEqual(was.x + was.width / 2);
        expect(left + parseFloat(tileOf(id).style.width)).toBeGreaterThanOrEqual(was.x + was.width / 2);
        // Wherever the section's own anchoring left it, the scroll that
        // follows brings its top to where the clicked tile's was on screen.
        const by = scrollBy.mock.calls.reduce((sum, [arg]) => sum + (arg as { top: number }).top, 0);
        expect(at(id).y - scroller().scrollTop - by).toBeCloseTo(onScreen, 1);
      }
    } finally {
      Reflect.deleteProperty(document.documentElement, "scrollBy");
    }
  });
});
