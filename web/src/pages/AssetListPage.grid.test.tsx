import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset, AssetQueryParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn().mockResolvedValue({ cameraMakes: [], cameraModels: [] }),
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
const query = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");

function renderPage(url = "/assets?view=grid") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[url]}>
        <Routes>
          <Route path="/assets" element={<><AssetListPage /><CurrentSearch /></>} />
          <Route path="/assets/:id" element={<p>detail page</p>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const tiles = () => screen.queryAllByTestId("asset-tile");
const tileLink = (name: string) => screen.findByRole("link", { name });

beforeEach(() => {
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
    expect(await tileLink("photo1.jpg")).toHaveAttribute("href", "/assets/1");
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Grid" })).toBeChecked();
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ limit: 100, offset: 0 }));
    expect(api.listAssets).not.toHaveBeenCalledWith(expect.objectContaining({ limit: 50 }));
  });

  it("versions tile thumbnails by content and thumbnail generation", async () => {
    listing([asset(1, { fastHash: "abc", thumbVersion: "v2" })]);
    renderPage();
    await tileLink("photo1.jpg");
    expect(api.thumbnailUrl).toHaveBeenCalledWith(1, "abc-v2");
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
    const first = renderPage("/assets");
    await user.click(screen.getByRole("radio", { name: "Grid" }));
    first.unmount();
    renderPage("/assets");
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
    const grid = tiles()[0].parentElement as HTMLElement;
    vi.spyOn(grid, "getBoundingClientRect").mockReturnValue({ top: -800 } as DOMRect);
    fireEvent.scroll(window);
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
    await user.click(await tileLink("photo2.jpg"));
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
});
