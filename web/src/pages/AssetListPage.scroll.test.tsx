import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, Outlet } from "react-router";
import { RouterProvider } from "react-router/dom";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { forgetPreviousVisit } from "../hooks/useListScroll";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, AssetQueryParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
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

function asset(id: number): Asset {
  return {
    id,
    nodeUuid: `uuid-${id}`,
    filePath: `/scratch/clip${id}.mp4`,
    fileName: `clip${id}.mp4`,
    fileExt: ".mp4",
    sizeBytes: 2048,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
  };
}

type ListParams = AssetQueryParams & { limit?: number; offset?: number };
const page = async ({ offset = 0 }: ListParams = {}) => ({ assets: [asset(offset + 1)], total: 120 });

function renderApp(url = "/assets") {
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
          { path: "assets/:id", element: <p>detail page</p> },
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
  return { router, queryClient };
}

const main = () => screen.getByRole("main");
const row = (id: number) => screen.findByRole("checkbox", { name: `Select clip${id}.mp4` });
function scrollTo(top: number) {
  main().scrollTop = top;
  fireEvent.scroll(main());
}
type Router = ReturnType<typeof renderApp>["router"];
const go = (router: Router, to: string | number) =>
  act(async () => {
    // The branches narrow `to` for navigate's two overloads.
    if (typeof to === "number") await router.navigate(to);
    else await router.navigate(to);
  });

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  window.localStorage.clear();
  window.sessionStorage.clear();
  vi.mocked(api.listAssets).mockReset().mockImplementation(page);
});

describe("AssetListPage scroll position", () => {
  it("is restored on Back from an asset", async () => {
    const { router } = renderApp("/assets?page=2");
    await row(51);
    scrollTo(640);

    await go(router, "/assets/51");
    expect(screen.getByText("detail page")).toBeInTheDocument();
    main().scrollTop = 0;

    await go(router, -1);
    await row(51);
    expect(main().scrollTop).toBe(640);
  });

  it("is restored only after the rows render when they are no longer cached", async () => {
    const { router, queryClient } = renderApp();
    await row(1);
    scrollTo(640);
    await go(router, "/assets/1");
    main().scrollTop = 0;

    queryClient.removeQueries({ queryKey: ["assets"] });
    let arrive = () => {};
    vi.mocked(api.listAssets).mockImplementation(
      (params) => new Promise((resolve) => (arrive = () => resolve(page(params)))),
    );
    await go(router, -1);
    expect(screen.queryByRole("checkbox", { name: "Select clip1.mp4" })).not.toBeInTheDocument();
    expect(main().scrollTop).toBe(0);

    await act(async () => arrive());
    await row(1);
    await waitFor(() => expect(main().scrollTop).toBe(640));
  });

  it("starts at the top on a new page, and Back and Forward return to each page's place", async () => {
    const { router } = renderApp();
    await row(1);
    scrollTo(640);

    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    await row(51);
    expect(main().scrollTop).toBe(0);
    scrollTo(300);

    await go(router, -1);
    await row(1);
    expect(main().scrollTop).toBe(640);

    await go(router, 1);
    await row(51);
    expect(main().scrollTop).toBe(300);
  });

  it("starts at the top when a filter changes", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({ label: [{ value: "Red", label: "Red", count: 3 }] }),
    );
    renderApp();
    await row(1);
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Colour label" }));
    scrollTo(640);

    await userEvent.click(await screen.findByRole("option", { name: /Red/ }));
    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ label: "Red" })));
    await row(1);
    expect(main().scrollTop).toBe(0);
  });

  it("returns to the top on Back to an entry that was never scrolled", async () => {
    const { router } = renderApp();
    await row(1);
    await go(router, "/assets?label=Red");
    await row(1);
    scrollTo(300);

    await go(router, -1);
    await row(1);
    expect(main().scrollTop).toBe(0);
  });

  it("starts the grid at the top on a new list and leaves Back to the grid", async () => {
    const { router } = renderApp("/assets?view=grid&sections=none");
    const tile = () => screen.findByRole("link", { name: "clip1.mp4" });
    await tile();
    // jsdom has no layout: place the grid by its scroller's scroll position.
    const scroller = main();
    const rect = vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
      return { top: this === scroller ? 0 : -scroller.scrollTop } as DOMRect;
    });
    onTestFinished(() => rect.mockRestore());
    scrollTo(640);

    await go(router, "/assets?view=grid&sections=none&label=Red");
    await tile();
    expect(main().scrollTop).toBe(0);

    await go(router, -1);
    await tile();
    expect(main().scrollTop).toBe(640);
  });

  it("keeps its place when only the view changes", async () => {
    renderApp("/assets?sections=none");
    await row(1);
    scrollTo(120);

    await userEvent.click(screen.getByRole("radio", { name: "Grid" }));
    await screen.findByRole("link", { name: "clip1.mp4" });
    expect(main().scrollTop).toBe(120);
  });

  it("is restored for an entry that was switched to and never scrolled", async () => {
    const { router } = renderApp("/assets?view=grid&sections=none");
    await screen.findByRole("link", { name: "clip1.mp4" });
    await userEvent.click(screen.getByRole("radio", { name: "Table" }));
    await row(1);
    scrollTo(120);
    await userEvent.click(screen.getByRole("radio", { name: "Grid" }));
    await screen.findByRole("link", { name: "clip1.mp4" });
    await userEvent.click(screen.getByRole("radio", { name: "Table" }));
    await row(1);

    await go(router, "/assets/1");
    main().scrollTop = 0;
    await go(router, -1);
    await row(1);
    expect(main().scrollTop).toBe(120);
  });

  it("forgets the first entry's position on a new page load, not on a reload", () => {
    window.sessionStorage.setItem("assetListScroll:default?page=2", "300");
    window.sessionStorage.setItem("assetListScroll:abc123", "200");

    forgetPreviousVisit("reload");
    expect(window.sessionStorage.getItem("assetListScroll:default?page=2")).toBe("300");

    forgetPreviousVisit("navigate");
    expect(window.sessionStorage.getItem("assetListScroll:default?page=2")).toBeNull();
    expect(window.sessionStorage.getItem("assetListScroll:abc123")).toBe("200");
  });

  it("starts at the top on a link to the list it already shows", async () => {
    const { router } = renderApp("/assets?view=table");
    await row(1);
    scrollTo(640);

    await go(router, "/assets");
    await row(1);
    expect(main().scrollTop).toBe(0);
  });

  it("starts at the top when a link leads to the list", async () => {
    const { router } = renderApp();
    await row(1);
    scrollTo(640);
    await go(router, "/assets/1");

    await go(router, "/assets");
    await row(1);
    expect(main().scrollTop).toBe(0);
  });
});
