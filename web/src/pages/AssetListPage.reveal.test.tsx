import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, Outlet, useParams } from "react-router";
import { RouterProvider } from "react-router/dom";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import ListStepper from "../components/ListStepper";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import { SECTION_HEADER_HEIGHT } from "../lib/assetSections";
import { encodeListContext, LIST_CONTEXT_PARAM } from "../lib/listContext";
import type { Asset, AssetGroup, AssetListParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listAssetGroups: vi.fn(),
    getFaceStatus: vi.fn().mockResolvedValue({ enabled: false }),
    listFaceClusters: vi.fn().mockResolvedValue({ clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 }),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    getAsset: vi.fn(),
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

// serve lists photo1..photoN, without the ids in `missing`.
function serve(total: number, missing: number[] = []) {
  const all = Array.from({ length: total }, (_, i) => i + 1)
    .filter((id) => !missing.includes(id))
    .map(asset);
  vi.mocked(api.listAssets).mockImplementation(async (params: AssetListParams = {}) => ({
    assets: all.slice(params.offset ?? 0, (params.offset ?? 0) + (params.limit ?? 50)),
    total: all.length,
  }));
  return all;
}

function sectioned(counts: number[]) {
  let offset = 0;
  const groups: AssetGroup[] = counts.map((count, i) => {
    const group = { key: `2026-0${counts.length - i}`, label: `2026-0${counts.length - i}`, count, offset };
    offset += count;
    return group;
  });
  vi.mocked(api.listAssetGroups).mockResolvedValue({ groups, truncated: false });
  serve(offset);
}

function Detail() {
  const id = Number(useParams().id);
  return (
    <>
      <p>detail page</p>
      <ListStepper assetId={id} />
    </>
  );
}

function renderApp(url: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter(
    [
      {
        path: "/",
        // Like Layout, <main> is what scrolls and it outlives the routes.
        element: (
          <main>
            <Outlet />
          </main>
        ),
        children: [
          { path: "assets", element: <AssetListPage /> },
          { path: "assets/:id", element: <Detail /> },
        ],
      },
    ],
    { initialEntries: [url] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  // jsdom has no layout: the grid moves with <main>'s scroll position.
  const scroller = screen.getByRole("main");
  const rect = vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    return { top: this === scroller ? 0 : -scroller.scrollTop } as DOMRect;
  });
  onTestFinished(() => rect.mockRestore());
  return { router, scroller };
}

// The detail page of asset `id`, as stepped to from a list at `pos`.
function detailUrl(id: number, pos: number, search: string, params: AssetListParams = {}) {
  const ctx = encodeListContext({ search, params, pos });
  return `/assets/${id}?${LIST_CONTEXT_PARAM}=${encodeURIComponent(ctx)}`;
}

const GRID = "view=grid&sections=none";
const tile = (id: number) => screen.findByRole("link", { name: `photo${id}.jpg` });
// The top of the tile's row in the grid, which is where the grid scrolls to
// (less the gap), as the toolbar is not laid out here.
const rowTop = async (id: number) => parseFloat((await tile(id)).closest<HTMLElement>('[role="row"]')!.style.top);
const backToList = () => userEvent.click(screen.getByRole("link", { name: "Back to list" }));

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  window.localStorage.clear();
  window.sessionStorage.clear();
  vi.mocked(api.listAssets).mockReset();
  vi.mocked(api.listAssetGroups).mockReset();
  vi.mocked(api.getAsset).mockReset().mockImplementation(async (id: number) => ({ ...asset(id) }) as never);
});

describe("Back to list in the grid", () => {
  it("loads pages until the asset's and scrolls to its tile", async () => {
    serve(400);
    const { scroller } = renderApp(detailUrl(250, 249, GRID));
    await backToList();

    const top = await rowTop(250);
    await waitFor(() => expect(scroller.scrollTop).toBe(top - 8));
    expect(top).toBeGreaterThan(0);
    // Three pages of 100 hold position 249.
    expect(vi.mocked(api.listAssets).mock.calls.filter(([p]) => p?.limit === 100).map(([p]) => p?.offset)).toEqual([0, 100, 200]);
  });

  it("goes to the old position when the asset left the list, with no error", async () => {
    serve(400, [250]);
    const { scroller } = renderApp(detailUrl(250, 249, GRID));
    await backToList();

    // Position 249 is now photo251's.
    const top = await rowTop(251);
    await waitFor(() => expect(scroller.scrollTop).toBe(top - 8));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("is limited to the end of a list that shrank", async () => {
    serve(120);
    const { scroller } = renderApp(detailUrl(500, 499, GRID));
    await backToList();

    const top = await rowTop(120);
    await waitFor(() => expect(scroller.scrollTop).toBe(top - 8));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("leaves the URL alone", async () => {
    serve(400);
    const { router } = renderApp(detailUrl(250, 249, GRID));
    await backToList();
    await tile(250);
    expect(router.state.location.search).toBe(`?${GRID}&page=${Math.floor(249 / 50) + 1}`);
  });

  it("does not override a scroll made while pages load", async () => {
    serve(400);
    const { scroller } = renderApp(detailUrl(250, 249, GRID));
    const first = vi.mocked(api.listAssets).getMockImplementation()!;
    let release = () => {};
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      if (params?.limit === 100 && (params.offset ?? 0) >= 100) await new Promise<void>((resolve) => (release = resolve));
      return first(params!);
    });
    await backToList();
    await tile(1);

    fireEvent.wheel(scroller);
    scroller.scrollTop = 120;
    fireEvent.scroll(scroller);
    await act(async () => release());
    await act(async () => release());
    await waitFor(() => expect(vi.mocked(api.listAssets).mock.calls.some(([p]) => p?.offset === 200)).toBe(true));
    expect(scroller.scrollTop).toBe(120);
  });

  it("restores the saved position on Back to the entry, not the tile again", async () => {
    serve(400);
    const { scroller, router } = renderApp(detailUrl(250, 249, GRID));
    await backToList();
    const top = await rowTop(250);
    await waitFor(() => expect(scroller.scrollTop).toBe(top - 8));

    scroller.scrollTop = 300;
    fireEvent.scroll(scroller);
    await act(async () => router.navigate("/assets/1"));
    scroller.scrollTop = 0;
    await act(async () => router.navigate(-1));
    await tile(1);
    await waitFor(() => expect(scroller.scrollTop).toBe(300));
  });
});

describe("Back to list in the sectioned grid", () => {
  it("requests the chunk that holds the asset and scrolls to its tile", async () => {
    sectioned([150, 150, 150]);
    const { scroller } = renderApp(detailUrl(381, 380, "view=grid&sections=month", { groupBy: "month" }));
    await backToList();

    const row = (await tile(381)).closest<HTMLElement>('[role="row"]')!;
    const box = row.closest<HTMLElement>('[role="rowgroup"]')!;
    // The row sits under the section's header, which stays above the tile
    // (the toolbar is not laid out here).
    const top = parseFloat(box.style.top) + parseFloat(row.style.top) - SECTION_HEADER_HEIGHT - 8;
    await waitFor(() => expect(scroller.scrollTop).toBe(top));
    expect(top).toBeGreaterThan(0);
    expect(vi.mocked(api.listAssets).mock.calls.some(([p]) => p?.offset === 300)).toBe(true);
  });

  it("goes to the old position when the asset left the list", async () => {
    sectioned([150, 150, 150]);
    const { scroller } = renderApp(detailUrl(9999, 380, "view=grid&sections=month", { groupBy: "month" }));
    await backToList();

    const row = (await tile(381)).closest<HTMLElement>('[role="row"]')!;
    const box = row.closest<HTMLElement>('[role="rowgroup"]')!;
    const top = parseFloat(box.style.top) + parseFloat(row.style.top) - SECTION_HEADER_HEIGHT - 8;
    await waitFor(() => expect(scroller.scrollTop).toBe(top));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("restores the saved position on Back to the entry, not the tile again", async () => {
    sectioned([150, 150, 150]);
    const { scroller, router } = renderApp(detailUrl(381, 380, "view=grid&sections=month", { groupBy: "month" }));
    await backToList();
    const row = (await tile(381)).closest<HTMLElement>('[role="row"]')!;
    const box = row.closest<HTMLElement>('[role="rowgroup"]')!;
    const top = parseFloat(box.style.top) + parseFloat(row.style.top) - SECTION_HEADER_HEIGHT - 8;
    await waitFor(() => expect(scroller.scrollTop).toBe(top));

    scroller.scrollTop = 300;
    fireEvent.scroll(scroller);
    await act(async () => router.navigate("/assets/1"));
    scroller.scrollTop = 0;
    await act(async () => router.navigate(-1));
    await waitFor(() => expect(scroller.scrollTop).toBe(300));
  });
});
