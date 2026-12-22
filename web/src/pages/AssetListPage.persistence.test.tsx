import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Layout } from "../App";
import AssetListPage from "./AssetListPage";
import AssetDetailPage from "./AssetDetailPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import { storeAssetListQuery, storedAssetListQuery } from "../lib/assetView";

vi.mock("../hooks/useEventStream", () => ({
  useEventStream: vi.fn(() => ({ disconnected: false })),
}));

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ...actual,
    api: {
      ...actual.api,
      config: vi.fn().mockResolvedValue({}),
      setupStatus: vi.fn().mockResolvedValue({ readyForSetup: false, mode: "local" }),
      me: vi.fn().mockResolvedValue({
        kind: "user",
        name: "Alice",
        authenticated: true,
        isAdmin: true,
        isLocal: true,
        localUserId: 1,
        attributionUserId: 1,
      }),
      logout: vi.fn().mockResolvedValue(undefined),
      unlinkedCount: vi.fn().mockResolvedValue({ count: 0 }),
      listAssets: vi.fn(),
      listPeople: vi.fn().mockResolvedValue({ people: [] }),
      getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
      getAssetFacets: vi.fn(),
      listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
      listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
      listTags: vi.fn().mockResolvedValue({ tags: [] }),
      listCollections: vi.fn().mockResolvedValue({
        collections: [{ id: 5, name: "Trips", ownerUserId: 1, queryValid: true, query: { q: "trip" } }],
      }),
      listUsers: vi.fn().mockResolvedValue({ users: [] }),
      thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    },
  };
});

function renderApp(initialEntries: string[] = ["/assets"]) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const router = createMemoryRouter(
    [
      {
        path: "/",
        element: <Layout />,
        children: [
          { index: true, element: <AssetListPage /> },
          { path: "assets", element: <AssetListPage /> },
          { path: "assets/:id", element: <AssetDetailPage /> },
          { path: "collections", element: <div>Collections page</div> },
        ],
      },
    ],
    { initialEntries },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

describe("AssetListPage filter persistence across navigation", () => {
  beforeEach(() => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
    window.sessionStorage.clear();
    vi.clearAllMocks();
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [], total: 0 });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    window.sessionStorage.clear();
  });

  it("remembers filters and page when navigating away and returning via sidebar Assets", async () => {
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      if (params?.unlinkedOnly) return { assets: [], total: 0 };
      return {
        assets: [
          {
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
          },
        ],
        total: 120,
      };
    });
    const user = userEvent.setup();
    const router = renderApp(["/assets"]);

    await waitFor(() => {
      expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ limit: 50 }));
    });

    await user.click(screen.getByRole("button", { name: "Videos" }));
    await user.click(await screen.findByRole("button", { name: "Next page" }));

    await waitFor(() => {
      expect(router.state.location.search).toContain("mediaType=video");
      expect(router.state.location.search).toContain("page=2");
    });

    await user.click(screen.getByRole("link", { name: "Collections" }));
    expect(await screen.findByText("Collections page")).toBeInTheDocument();

    vi.mocked(api.listAssets).mockClear();
    await user.click(screen.getByRole("link", { name: "Assets" }));

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/assets");
      expect(new URLSearchParams(router.state.location.search).get("mediaType")).toBe("video");
      expect(new URLSearchParams(router.state.location.search).get("page")).toBe("2");
      expect(api.listAssets).toHaveBeenCalledWith(
        expect.objectContaining({ mediaType: "video", offset: 50 }),
      );
    });
  });

  it("shows an explicit link query without merging and remembers it afterwards", async () => {
    storeAssetListQuery("mediaType=video&page=2");
    const user = userEvent.setup();
    const router = renderApp(["/assets?person=Alice"]);

    await waitFor(() => {
      expect(api.listAssets).toHaveBeenCalledWith(
        expect.objectContaining({ person: "Alice" }),
      );
    });
    const listCalls = vi.mocked(api.listAssets).mock.calls
      .map((c) => c[0])
      .filter((arg) => arg && !arg.unlinkedOnly);
    expect(listCalls.at(-1)?.mediaType).toBeUndefined();
    expect(router.state.location.search).toBe("?person=Alice");

    await user.click(screen.getByRole("link", { name: "Collections" }));
    expect(await screen.findByText("Collections page")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Assets" }));
    expect(router.state.location.search).toBe("?person=Alice");
  });

  it("remembers an unfiltered list after Clear filters", async () => {
    const user = userEvent.setup();
    const router = renderApp(["/assets?mediaType=video"]);

    await waitFor(() => {
      expect(api.listAssets).toHaveBeenCalled();
    });

    await user.click(screen.getByRole("button", { name: "Clear Filters" }));
    expect(router.state.location.search).toBe("");

    await user.click(screen.getByRole("link", { name: "Collections" }));
    expect(await screen.findByText("Collections page")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Assets" }));
    expect(router.state.location.pathname).toBe("/assets");
    expect(router.state.location.search).toBe("");
  });

  it("keeps current filters when clicking Assets while already on the list", async () => {
    const user = userEvent.setup();
    const router = renderApp(["/assets?mediaType=video"]);

    await waitFor(() => {
      expect(api.listAssets).toHaveBeenCalled();
    });

    await user.click(screen.getByRole("link", { name: "Assets" }));
    expect(router.state.location.pathname).toBe("/assets");
    expect(router.state.location.search).toBe("?mediaType=video");
  });

  it("keeps filters when filtering on the index route and clicking sidebar Assets", async () => {
    const user = userEvent.setup();
    const router = renderApp(["/"]);

    await waitFor(() => {
      expect(api.listAssets).toHaveBeenCalled();
    });

    await user.click(screen.getByRole("button", { name: "Videos" }));
    await waitFor(() => {
      expect(router.state.location.search).toContain("mediaType=video");
    });

    await user.click(screen.getByRole("link", { name: "Assets" }));
    expect(router.state.location.pathname).toBe("/assets");
    expect(new URLSearchParams(router.state.location.search).get("mediaType")).toBe("video");

    await user.click(screen.getByRole("link", { name: "Collections" }));
    expect(await screen.findByText("Collections page")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Assets" }));
    expect(router.state.location.pathname).toBe("/assets");
    expect(new URLSearchParams(router.state.location.search).get("mediaType")).toBe("video");
  });

  it("does not store unsaved query changes while editing a collection", async () => {
    storeAssetListQuery("mediaType=video");
    const user = userEvent.setup();
    const router = renderApp(["/assets?collection=5&q=trip&edit=1"]);

    await waitFor(() => {
      expect(api.listAssets).toHaveBeenCalled();
    });

    await user.click(screen.getByRole("button", { name: "Photos" }));
    expect(router.state.location.search).toContain("mediaType=photo");
    expect(storedAssetListQuery()).toBe("mediaType=video");

    await user.click(screen.getByRole("link", { name: "Collections" }));
    expect(await screen.findByText("Collections page")).toBeInTheDocument();
    await user.click(screen.getByRole("link", { name: "Assets" }));
    expect(router.state.location.search).toBe("?mediaType=video");
  });

  it("preserves remembered query on Back to assets in AssetDetailPage", async () => {
    storeAssetListQuery("mediaType=video&page=2");
    renderApp(["/assets/not-an-id"]);

    const back = await screen.findByRole("link", { name: "Back to assets" });
    expect(back).toHaveAttribute("href", "/assets?mediaType=video&page=2");
  });

  it("still works when sessionStorage throws", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => {
      throw new Error("blocked");
    });

    const user = userEvent.setup();
    const router = renderApp(["/assets"]);

    await waitFor(() => {
      expect(api.listAssets).toHaveBeenCalled();
    });

    await user.click(screen.getByRole("button", { name: "Videos" }));
    expect(router.state.location.search).toBe("?page=1&mediaType=video");

    await user.click(screen.getByRole("link", { name: "Collections" }));
    expect(await screen.findByText("Collections page")).toBeInTheDocument();
    await user.click(screen.getByRole("link", { name: "Assets" }));
    expect(router.state.location.pathname).toBe("/assets");
    expect(router.state.location.search).toBe("");
  });

  it("clears the stored query when signing out from UserMenu", async () => {
    storeAssetListQuery("mediaType=video");
    const reloadSpy = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...originalLocation, reload: reloadSpy },
    });

    try {
      const user = userEvent.setup();
      renderApp(["/collections"]);

      await user.click(await screen.findByRole("button", { name: /alice/i }));
      await user.click(screen.getByRole("button", { name: "Sign out" }));

      await waitFor(() => {
        expect(api.logout).toHaveBeenCalled();
        expect(storedAssetListQuery()).toBe("");
      });
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });
});
