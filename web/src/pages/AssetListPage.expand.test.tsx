import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, AssetGroup, AssetQueryParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listAssetGroups: vi.fn(),
    listAssetFrames: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    streamUrl: vi.fn((id: number) => `/api/v1/assets/${id}/stream`),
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
    fileExt: "jpg",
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

const assets = (count: number) => Array.from({ length: count }, (_, i) => asset(i + 1));

function listing(list: Asset[]) {
  vi.mocked(api.listAssets).mockImplementation(async (params: AssetQueryParams & { limit?: number; offset?: number } = {}) => ({
    assets: list.slice(params.offset ?? 0, (params.offset ?? 0) + (params.limit ?? 50)),
    total: list.length,
  }));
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

async function renderPage(list: Asset[], sections = "none", serve = () => listing(list)) {
  serve();
  const utils = render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter initialEntries={[`/assets?view=grid&sections=${sections}`]}>
        <Routes>
          <Route path="/assets" element={<AssetListPage />} />
          <Route path="/assets/:id" element={<DetailStub />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  await screen.findByRole("link", { name: list[0].fileName });
  return utils;
}

const link = (id: number) => screen.getByRole("link", { name: `photo${id}.jpg` });
const tile = (id: number) => link(id).closest<HTMLElement>('[data-testid="asset-tile"]')!;
const cell = (id: number) => link(id).closest<HTMLElement>("[data-asset-id]")!;
const row = (id: number) => tile(id).closest<HTMLElement>('[role="row"]')!;
const click = (id: number, init: MouseEventInit = {}) => fireEvent.click(link(id), { detail: 1, ...init });
const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key });
const box = (id: number) => ({ left: tile(id).style.left, top: tile(id).style.top, row: row(id).style.top });
const expandedIds = () =>
  [...document.querySelectorAll('[aria-expanded="true"][data-asset-id]')].map((e) => Number(e.getAttribute("data-asset-id")));

let scrollBy: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  observers = [];
  globalThis.IntersectionObserver = ControlledObserver as unknown as typeof IntersectionObserver;
  window.localStorage.clear();
  // At 800 px wide, five 3:2 tiles a row.
  window.localStorage.setItem("branchdam.assetList.rowHeight", "100");
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
  vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue();
  vi.mocked(api.listAssets).mockReset();
  scrollBy = vi.fn();
  document.documentElement.scrollBy = scrollBy as unknown as typeof document.documentElement.scrollBy;
});
afterEach(() => {
  vi.restoreAllMocks();
  globalThis.IntersectionObserver = RealObserver;
  window.localStorage.clear();
  Reflect.deleteProperty(document.documentElement, "scrollBy");
});

describe("expanded tile: clicks", () => {
  it("expands in place, moves to another tile and collapses on a second click", async () => {
    await renderPage(assets(20));
    const before = box(1);
    const above = box(1);
    click(2);
    expect(expandedIds()).toEqual([2]);
    expect(cell(2)).toHaveFocus();
    expect(screen.getByTestId("asset-expanded-strip")).toHaveTextContent("photo2.jpg");
    expect(parseFloat(tile(2).style.height)).toBe(204);
    expect(row(2).style.height).toBe("204px");
    // The tile before it stays where it was, beside it.
    expect(box(1)).toEqual(before);
    expect(parseFloat(tile(2).style.left)).toBeGreaterThan(0);
    expect(screen.queryByTestId("asset-peek")).not.toBeInTheDocument();

    click(8);
    expect(expandedIds()).toEqual([8]);
    expect(cell(8)).toHaveFocus();
    // Its row is the second: the first doesn't move.
    expect(box(1)).toEqual(above);

    click(8);
    expect(expandedIds()).toEqual([]);
    expect(screen.queryByTestId("asset-expanded")).not.toBeInTheDocument();
    expect(cell(8)).toHaveFocus();
  });

  // The place of a tile in the grid, and its width.
  const at = (id: number) => ({
    x: parseFloat(tile(id).style.left) || 0,
    y: parseFloat(row(id).style.top) + (parseFloat(tile(id).style.top) || 0),
    width: parseFloat(tile(id).style.width),
  });
  const holdsCentre = (id: number, was: { x: number; width: number }) => {
    const left = parseFloat(tile(id).style.left);
    const centre = was.x + was.width / 2;
    expect(left).toBeLessThanOrEqual(centre);
    expect(left + parseFloat(tile(id).style.width)).toBeGreaterThanOrEqual(centre);
  };

  it("opens another tile where it was on screen, scrolling by the change of its top", async () => {
    await renderPage(assets(30));
    click(2);
    for (const id of [9, 13, 18, 25]) {
      const was = at(id);
      scrollBy.mockClear();
      click(id);
      expect(expandedIds()).toEqual([id]);
      holdsCentre(id, was);
      const now = at(id);
      // The top lands where the clicked tile's was.
      const moved = now.y - was.y;
      if (Math.abs(moved) >= 1) expect(scrollBy).toHaveBeenCalledWith({ top: moved, behavior: "smooth" });
      else expect(scrollBy).not.toHaveBeenCalled();
    }
  });

  it("opens the next tile of Right where it was on screen", async () => {
    await renderPage(assets(30));
    click(7);
    const was = at(8);
    act(() => cell(7).focus());
    fireEvent.keyDown(cell(7), { key: "ArrowRight" });
    expect(expandedIds()).toEqual([8]);
    holdsCentre(8, was);
  });

  it("opens from a closed grid as before, and forgets the anchor on closing", async () => {
    await renderPage(assets(30));
    click(13);
    expect(scrollBy).not.toHaveBeenCalled();
    const fromClosed = box(13);
    click(13);
    click(2);
    click(13);
    click(13);
    click(13);
    expect(box(13)).toEqual(fromClosed);
  });

  it("expands from the button and P, and closes from the strip", async () => {
    await renderPage(assets(10));
    fireEvent.click(screen.getByRole("button", { name: "Preview photo3.jpg" }));
    expect(expandedIds()).toEqual([3]);
    fireEvent.click(screen.getByRole("button", { name: "Close preview" }));
    expect(expandedIds()).toEqual([]);
    expect(cell(3)).toHaveFocus();
    press("p");
    expect(expandedIds()).toEqual([3]);
    press("p");
    expect(expandedIds()).toEqual([]);
    expect(cell(3)).toHaveFocus();
  });

  it("leaves Enter and Space to the strip's controls", async () => {
    await renderPage(assets(10));
    click(2);
    const close = screen.getByRole("button", { name: "Close preview" });
    act(() => close.focus());
    // Not prevented, so the browser presses the button.
    expect(fireEvent.keyDown(close, { key: "Enter" })).toBe(true);
    expect(fireEvent.keyDown(close, { key: " " })).toBe(true);
    expect(fireEvent.keyUp(close, { key: " " })).toBe(true);
    expect(screen.queryByText("detail page")).not.toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select photo2.jpg" })).not.toBeChecked();
  });

  it.each([
    ["Ctrl", { ctrlKey: true }],
    ["Cmd", { metaKey: true }],
    ["middle", { button: 1 }],
  ])("leaves a %s click to the link", async (_, init) => {
    await renderPage(assets(10));
    // Not prevented, so the browser opens a new tab.
    expect(click(1, init)).toBe(true);
    expect(expandedIds()).toEqual([]);
    // The same click without the modifier expands.
    expect(click(1)).toBe(false);
    expect(expandedIds()).toEqual([1]);
  });

  it("opens the asset page on double-click, even where another tile took the second click", async () => {
    await renderPage(assets(20));
    click(2);
    fireEvent.click(link(7), { detail: 2 });
    expect(expandedIds()).toEqual([2]);
    fireEvent.doubleClick(link(7));
    expect(await screen.findByText("detail page")).toBeInTheDocument();
  });
});

describe("expanded tile: clicks that miss", () => {
  it("doesn't open the asset page on a double-click that starts on the close button", async () => {
    await renderPage(assets(10));
    click(2);
    fireEvent.click(screen.getByRole("button", { name: "Close preview" }), { detail: 1 });
    fireEvent.doubleClick(link(2));
    expect(screen.queryByText("detail page")).not.toBeInTheDocument();
  });
});

describe("expanded tile: keys", () => {
  it("doesn't expand a neighbour that loads after the tile was closed", async () => {
    const groups: AssetGroup[] = [
      { key: "2026-08-02", label: "2026-08-02", count: 100, offset: 0 },
      { key: "2026-08-01", label: "2026-08-01", count: 3, offset: 100 },
    ];
    vi.mocked(api.listAssetGroups).mockResolvedValue({ groups, truncated: false });
    const height = window.innerHeight;
    window.innerHeight = 3000;
    let arrive = () => {};
    const list = assets(103);
    await renderPage(list, "day", () => {
      vi.mocked(api.listAssets).mockImplementation(async (params) => {
        const offset = params?.offset ?? 0;
        if (offset > 0) await new Promise<void>((resolve) => (arrive = resolve));
        return { assets: list.slice(offset, offset + 100), total: list.length };
      });
    });
    await screen.findByRole("link", { name: "photo100.jpg" });
    click(100);
    press("ArrowRight");
    press("Escape");
    await act(async () => arrive());
    await screen.findByRole("link", { name: "photo101.jpg" });
    expect(expandedIds()).toEqual([]);
    window.innerHeight = height;
  });

  it("moves with Left and Right across rows, and closes with Escape", async () => {
    await renderPage(assets(20));
    click(5);
    press("ArrowRight");
    expect(expandedIds()).toEqual([6]);
    expect(cell(6)).toHaveFocus();
    press("ArrowLeft");
    expect(expandedIds()).toEqual([5]);
    press("Escape");
    expect(expandedIds()).toEqual([]);
    expect(cell(5)).toHaveFocus();
    // Closed, Right only moves the focus.
    press("ArrowRight");
    expect(expandedIds()).toEqual([]);
    expect(cell(6)).toHaveFocus();
  });

  it("closes before Escape clears the selection", async () => {
    await renderPage(assets(10));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    act(() => cell(2).focus());
    press("p");
    press("Escape");
    expect(expandedIds()).toEqual([]);
    expect(screen.getByRole("checkbox", { name: "Select photo1.jpg" })).toBeChecked();
    press("Escape");
    expect(screen.getByRole("checkbox", { name: "Select photo1.jpg" })).not.toBeChecked();
  });

  it("moves across a section boundary", async () => {
    const groups: AssetGroup[] = [
      { key: "2026-08-02", label: "2026-08-02", count: 3, offset: 0 },
      { key: "2026-08-01", label: "2026-08-01", count: 3, offset: 3 },
    ];
    vi.mocked(api.listAssetGroups).mockResolvedValue({ groups, truncated: false });
    await renderPage(assets(6), "day");
    await screen.findByRole("link", { name: "photo6.jpg" });
    const section = (id: number) => tile(id).closest('[role="rowgroup"]');
    click(3);
    press("ArrowRight");
    expect(expandedIds()).toEqual([4]);
    expect(cell(4)).toHaveFocus();
    expect(section(4)).not.toBe(section(3));
    expect(parseFloat(tile(4).style.height)).toBe(204);
    press("ArrowLeft");
    expect(expandedIds()).toEqual([3]);
  });

  it("steps a frame set with , and .", async () => {
    vi.mocked(api.listAssetFrames).mockResolvedValue({
      total: 3,
      frames: [1, 2, 3].map((id) => ({ id, fileName: `frame${id}.jpg`, thumbnailUrl: `/frames/${id}` })),
    });
    await renderPage([asset(1, { frameSet: { kind: "timelapse", frameCount: 3, foldedCount: 0 } })]);
    click(1);
    const frames = await screen.findAllByTestId("asset-peek-frame");
    frames.forEach((img) => fireEvent.load(img));
    const current = () => document.querySelector("img[data-current]")!.getAttribute("alt");
    expect(current()).toBe("frame1.jpg");
    press(".");
    expect(current()).toBe("frame2.jpg");
    press(",");
    press(",");
    expect(current()).toBe("frame3.jpg");
  });
});

describe("expanded tile: scrolling", () => {
  // jsdom has no layout: the grid's top is where the test puts it.
  const placeGrid = (top: number) =>
    vi.spyOn(screen.getByRole("grid"), "getBoundingClientRect").mockReturnValue({ top } as DOMRect);

  it("scrolls down to show a tile near the bottom, and not on closing", async () => {
    await renderPage(assets(20));
    placeGrid(window.innerHeight - 100);
    click(2);
    expect(scrollBy).toHaveBeenCalledExactlyOnceWith({ top: 204 + 8 - 100, behavior: "smooth" });
    press("Escape");
    expect(scrollBy).toHaveBeenCalledTimes(1);
  });

  it("scrolls a tile under the sticky bars clear of them", async () => {
    await renderPage(assets(20));
    const bar = document.body.appendChild(document.createElement("div"));
    bar.setAttribute("data-sticky-top", "");
    Object.defineProperty(bar, "offsetHeight", { value: 60 });
    placeGrid(10);
    click(2);
    expect(scrollBy).toHaveBeenLastCalledWith({ top: -50, behavior: "smooth" });
    bar.remove();
  });
});

describe("expanded tile: lifecycle", () => {
  it("stays expanded when the next page loads", async () => {
    await renderPage(assets(150));
    click(2);
    scrollToEnd();
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ offset: 100 })));
    await waitFor(() => expect(screen.queryByText("Loading more…")).not.toBeInTheDocument());
    expect(expandedIds()).toEqual([2]);
  });

  it("closes when a tile is selected", async () => {
    await renderPage(assets(10));
    for (const select of [
      () => fireEvent.click(screen.getByRole("checkbox", { name: "Select photo4.jpg" })),
      () => click(5, { shiftKey: true }),
    ]) {
      // Once something is selected, a click toggles: the button still expands.
      fireEvent.click(screen.getByRole("button", { name: "Preview photo2.jpg" }));
      expect(expandedIds()).toEqual([2]);
      select();
      expect(expandedIds()).toEqual([]);
    }
  });

  it("is not expanded after coming back from the asset page", async () => {
    await renderPage(assets(10));
    click(2);
    fireEvent.click(within(screen.getByTestId("asset-expanded-strip")).getByRole("link", { name: "Open details" }));
    fireEvent.click(await screen.findByRole("button", { name: "Back" }));
    await screen.findByRole("link", { name: "photo2.jpg" });
    expect(expandedIds()).toEqual([]);
    expect(screen.queryByTestId("asset-expanded")).not.toBeInTheDocument();
  });

  it("comes back to the same asset after opening a tile below the expanded one", async () => {
    await renderPage(assets(60));
    const topOf = (id: number) => parseFloat(row(id).style.top);
    const closed = new Map(assets(60).map((a) => [a.id, topOf(a.id)]));
    click(2);
    // The row the view's top is at, and the asset it starts with.
    const open = topOf(41);
    const first = Number(row(41).querySelector<HTMLElement>("[data-tile]")!.dataset.tile);
    expect(open).not.toBe(closed.get(first));
    vi.spyOn(screen.getByRole("grid"), "getBoundingClientRect").mockReturnValue({ top: -open } as DOMRect);
    fireEvent.click(within(screen.getByTestId("asset-expanded-strip")).getByRole("link", { name: "Open details" }));
    const rect = vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue({ top: 0 } as DOMRect);
    document.documentElement.scrollTop = 0;
    fireEvent.click(await screen.findByRole("button", { name: "Back" }));
    await screen.findByRole("link", { name: "photo41.jpg" });
    expect(document.documentElement.scrollTop).toBeCloseTo(closed.get(first)!, 0);
    rect.mockRestore();
    document.documentElement.scrollTop = 0;
  });

  it("uses no popover in the grid", async () => {
    await renderPage(assets(3));
    expect(screen.getByRole("button", { name: "Preview photo1.jpg" })).not.toHaveAttribute("aria-haspopup");
    click(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    // The strip's close button takes over from the tile's preview button.
    expect(screen.queryByRole("button", { name: "Preview photo1.jpg" })).not.toBeInTheDocument();
  });
});
