import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter } from "react-router";
import { RouterProvider } from "react-router/dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, AssetGroup, AssetListParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listAssetGroups: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getFaceStatus: vi.fn().mockResolvedValue({ enabled: false }),
    listFaceClusters: vi.fn().mockResolvedValue({ clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 }),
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

// Assets from the second section on are wide panoramas, so their sections come
// out shorter once loaded than the 3:2 the grid estimates them at.
function asset(id: number): Asset {
  const wide = id > 150;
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
    displayHeight: wide ? 1000 : 2000,
  };
}

const groups: AssetGroup[] = ["2026-08", "2026-07", "2026-06"].map((key, i) => ({
  key,
  label: key,
  count: 150,
  offset: i * 150,
}));
const assets = Array.from({ length: 450 }, (_, i) => asset(i + 1));

// While held, chunks at or past this offset answer late.
let hold: { from: number; release: () => void; promise: Promise<void> } | null = null;
function serve() {
  vi.mocked(api.listAssetGroups).mockResolvedValue({ groups, truncated: false });
  vi.mocked(api.listAssets).mockImplementation(async (params: AssetListParams = {}) => {
    const offset = params.offset ?? 0;
    if (hold && offset >= hold.from) await hold.promise;
    return { assets: assets.slice(offset, offset + (params.limit ?? 50)), total: assets.length };
  });
}
function holdFrom(from: number) {
  let release = () => {};
  const promise = new Promise<void>((resolve) => (release = resolve));
  hold = { from, release, promise };
}

// jsdom has no layout: the grid sits at the top of the document and moves with
// its scroll position.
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
const go = (router: ReturnType<typeof renderApp>["router"], to: string | number) =>
  act(async () => {
    if (typeof to === "number") await router.navigate(to);
    else await router.navigate(to);
  });

function renderApp() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter(
    [
      { path: "/assets", element: <AssetListPage /> },
      { path: "/assets/:id", element: <p>detail page</p> },
    ],
    { initialEntries: [{ pathname: "/assets", search: "?view=grid&sections=month", key: `restore-${Math.random()}` }] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { router, queryClient };
}

// Leaves the list at the given position (past its second section's top) and
// returns where the view settled.
async function leaveAt(router: ReturnType<typeof renderApp>["router"], top: number) {
  await screen.findByRole("link", { name: "photo1.jpg" });
  scrollTo(top);
  await screen.findAllByRole("link", { name: /^photo\d+\.jpg$/ });
  await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ offset: 150 })));
  await act(async () => {});
  // jsdom fires no scroll event for the grid's own scroll writes; a browser does.
  fireEvent.scroll(document);
  const left = scroller().scrollTop;
  await go(router, "/assets/1");
  expect(screen.getByText("detail page")).toBeInTheDocument();
  scroller().scrollTop = 0;
  return left;
}

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  window.localStorage.clear();
  window.sessionStorage.clear();
  scroller().scrollTop = 0;
  hold = null;
  vi.mocked(api.listAssets).mockReset();
  vi.mocked(api.listAssetGroups).mockReset();
  serve();
  layOut();
});
afterEach(() => {
  vi.restoreAllMocks();
});

describe("sectioned grid scroll restoration", () => {
  it.each([12000, 12130, 12290, 12470, 12650])("lands on the saved row at %i when the first layout is shorter than the settled one", async (at) => {
    const { router, queryClient } = renderApp();
    const left = await leaveAt(router, at);
    expect(left).toBeGreaterThan(9000);

    // Back: the sections below the first are estimated until their chunks arrive.
    queryClient.removeQueries({ queryKey: ["assets"] });
    holdFrom(100);
    vi.mocked(api.listAssets).mockClear();
    await go(router, -1);
    // The restore has run once the chunks at the restored position are asked for.
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ offset: 150 })));
    // A slow server: well past any fixed settle time.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 1300));
    });
    await act(async () => hold!.release());
    await screen.findAllByRole("link", { name: /^photo\d+\.jpg$/ });
    await act(async () => {});
    await waitFor(() => expect(Math.abs(scroller().scrollTop - left)).toBeLessThanOrEqual(2));
  });

  it.each([12000, 12470, 12650])("lands on the saved row at %i when Back finds the data cached", async (at) => {
    const { router } = renderApp();
    const left = await leaveAt(router, at);
    expect(left).toBeGreaterThan(9000);

    vi.mocked(api.listAssets).mockClear();
    await go(router, -1);
    await screen.findAllByRole("link", { name: /^photo\d+\.jpg$/ });
    await act(async () => {});
    await waitFor(() => expect(Math.abs(scroller().scrollTop - left)).toBeLessThanOrEqual(2));
  });

  it("keeps the position a user scroll chose during the restore", async () => {
    const { router, queryClient } = renderApp();
    await leaveAt(router, 12000);

    queryClient.removeQueries({ queryKey: ["assets"] });
    holdFrom(100);
    vi.mocked(api.listAssets).mockClear();
    await go(router, -1);
    // The restore has run once the chunks at the restored position are asked for.
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ offset: 150 })));
    // The user scrolls to the top before the later sections arrive.
    scrollTo(200);
    await act(async () => hold!.release());
    await act(async () => {});
    await act(async () => {});
    expect(Math.abs(scroller().scrollTop - 200)).toBeLessThanOrEqual(2);
  });
});
