import { act, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, Collection } from "../api/types";
import { collectionHref } from "../lib/collectionParams";

vi.mock("../api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/client")>()),
  api: {
    listUsers: vi.fn().mockResolvedValue({ users: [] }),
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    listAssetGroups: vi.fn().mockResolvedValue({ groups: [], truncated: false }),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    me: vi.fn().mockResolvedValue({ authenticated: true, isAdmin: false, attributionUserId: 7 }),
    listCollections: vi.fn(),
    bulkAssets: vi.fn(),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: true, configured: true, reachable: true }),
    createCollection: vi.fn(),
    updateCollection: vi.fn(),
    updateCollectionItems: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    deleteAsset: vi.fn(),
    restoreAsset: vi.fn(),
  },
}));

const LISBON: Collection = {
  id: 4,
  name: "Lisbon",
  query: { location: "Lisbon", uploadedByUserId: 2 },
  shared: true,
  publishEnabled: false,
  ownerUserId: 2,
  ownerName: "anna",
  createdAt: 1,
  updatedAt: 1,
  queryValid: true,
  includedCount: 0,
  excludedCount: 0,
};

const MINE: Collection = {
  ...LISBON,
  id: 5,
  name: "Trams",
  query: { q: "tram", location: "Lisbon" },
  ownerUserId: 7,
  ownerName: "me",
};

function listedAsset(id: number): Asset {
  return { id, fileName: `tram-${id}.jpg`, fileExt: "jpg", lifecycleState: "ACTIVE" } as Asset;
}

async function selectPage() {
  await userEvent.click(await screen.findByRole("checkbox", { name: "Select all on this page" }));
}

async function openCollectionPicker() {
  await userEvent.click(screen.getByRole("button", { name: "Add to collection…" }));
  const dialog = within(screen.getByRole("dialog"));
  await waitFor(() => expect(dialog.getByLabelText("Collection")).toBeEnabled());
  return dialog;
}

function renderAt(url: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const view = render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[url]}>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return { ...view, queryClient };
}

describe("AssetListPage smart collections", () => {
  beforeEach(() => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
    vi.mocked(api.listAssets).mockReset().mockResolvedValue({ assets: [], total: 0 });
    vi.mocked(api.createCollection).mockClear();
    vi.mocked(api.updateCollectionItems).mockReset().mockResolvedValue(MINE);
    vi.mocked(api.listCollections).mockClear();
    vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin: false, attributionUserId: 7 } as never);
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [LISBON] });
  });

  it("opens a collection: applies its literal uploader id and names it in a removable chip", async () => {
    renderAt("/assets?location=Lisbon&uploadedByUserId=2&collection=4");
    expect(await screen.findByText(/Collection: Lisbon/)).toBeInTheDocument();
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ location: "Lisbon", uploadedByUserId: 2 })),
    );
    await userEvent.selectOptions(screen.getByLabelText("Sort"), "name_asc");
    expect(screen.getByText(/Collection: Lisbon/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Remove collection" }));
    expect(screen.queryByText(/Collection: Lisbon/)).not.toBeInTheDocument();
  });

  it("sends the open collection to the list and the export, and drops it with the chip", async () => {
    vi.mocked(api.listAssets).mockClear();
    renderAt("/assets?location=Lisbon&collection=4");
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ collection: 4 })));
    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));
    expect(screen.getByRole("menuitem", { name: "CSV — current filter" }).getAttribute("href")).toContain("collection=4");
    vi.mocked(api.listAssets).mockClear();
    await userEvent.click(screen.getByRole("button", { name: "Remove collection" }));
    await waitFor(() => expect(api.listAssets).toHaveBeenCalled());
    expect(api.listAssets).not.toHaveBeenCalledWith(expect.objectContaining({ collection: 4 }));
  });

  it("uses the collection for section counts", async () => {
    renderAt("/assets?view=grid&sections=month&collection=4");
    await waitFor(() =>
      expect(api.listAssetGroups).toHaveBeenCalledWith(expect.objectContaining({ collection: 4, groupBy: "month" })),
    );
  });

  it("shows only owned collections in the picker and adds the selected IDs", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE, LISBON] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [listedAsset(11), listedAsset(12)], total: 2 });
    renderAt("/assets");
    await selectPage();
    const picker = await openCollectionPicker();
    expect(picker.queryByRole("option", { name: "Lisbon" })).not.toBeInTheDocument();
    await userEvent.selectOptions(picker.getByLabelText("Collection"), "5");
    await userEvent.click(picker.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Included 2 assets in Trams.")).toBeInTheDocument();
    expect(api.updateCollectionItems).toHaveBeenCalledExactlyOnceWith(5, { add: [11, 12] });
  });

  it("resolves all matching IDs from the collection and adds 750 in batches of 500 and 250", async () => {
    const assets = Array.from({ length: 750 }, (_, i) => listedAsset(i + 1));
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE, { ...LISBON, includedCount: 1 }] });
    vi.mocked(api.listAssets).mockImplementation(async ({ limit = 50, offset = 0, stack } = {}) => {
      const rows = stack === false ? assets : assets.slice(0, 1);
      return { assets: rows.slice(offset, offset + limit), total: rows.length };
    });
    renderAt("/assets?location=Lisbon&collection=4");
    await screen.findByText("Collection: Lisbon");
    await selectPage();
    await userEvent.click(screen.getByRole("button", { name: "Select all 750 matching" }));
    await userEvent.selectOptions(screen.getByLabelText("Sort"), "name_asc");
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ sort: "name_asc" })));
    expect(api.listAssets).not.toHaveBeenCalledWith(expect.objectContaining({ sort: "name_asc", stack: false, limit: 1 }));
    expect(screen.getByText("All 750 matching selected")).toBeInTheDocument();
    const picker = await openCollectionPicker();
    await userEvent.selectOptions(picker.getByLabelText("Collection"), "5");
    await userEvent.click(picker.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Included 750 assets in Trams.")).toBeInTheDocument();
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ collection: 4, stack: false, limit: 1 }));
    expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({
      collection: 4, location: "Lisbon", stack: false, limit: 500, offset: 500,
    }));
    expect(vi.mocked(api.updateCollectionItems).mock.calls).toEqual([
      [5, { add: assets.slice(0, 500).map(({ id }) => id) }],
      [5, { add: assets.slice(500).map(({ id }) => id) }],
    ]);
  });

  it("creates a hand-picked collection and reuses it if adding the selection fails", async () => {
    const created = { ...MINE, id: 8, name: "Porto", query: {} };
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [listedAsset(11)], total: 1 });
    vi.mocked(api.createCollection).mockResolvedValue(created);
    vi.mocked(api.updateCollectionItems).mockRejectedValueOnce(new Error("Could not save assets")).mockResolvedValue(created);
    renderAt("/assets");
    await selectPage();
    const picker = await openCollectionPicker();
    await userEvent.selectOptions(picker.getByLabelText("Collection"), "new");
    await userEvent.type(picker.getByLabelText("Name"), "Porto");
    await userEvent.click(picker.getByRole("button", { name: "Add" }));
    expect(await picker.findByRole("alert")).toHaveTextContent("Could not save assets");
    expect(api.createCollection).toHaveBeenCalledExactlyOnceWith({ name: "Porto", query: {} });
    expect(api.updateCollectionItems).toHaveBeenCalledExactlyOnceWith(8, { add: [11] });
    await userEvent.click(picker.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Included 1 asset in Porto.")).toBeInTheDocument();
    expect(api.createCollection).toHaveBeenCalledTimes(1);
    expect(api.updateCollectionItems).toHaveBeenLastCalledWith(8, { add: [11] });
  });

  it.each([MINE, LISBON])("only offers removal from an owned open collection ($name)", async (collection) => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE, LISBON] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [listedAsset(11)], total: 1 });
    vi.mocked(api.updateCollectionItems).mockImplementation(async () => {
      vi.mocked(api.listAssets).mockResolvedValue({ assets: [], total: 0 });
      return { ...MINE, excludedCount: 1 };
    });
    renderAt(collectionHref(collection.id, collection.query));
    await screen.findByText(`Collection: ${collection.name}`);
    await selectPage();
    const removeName = `Remove from ${collection.name}`;
    if (collection === LISBON) {
      expect(screen.queryByRole("button", { name: removeName })).not.toBeInTheDocument();
      expect(api.updateCollectionItems).not.toHaveBeenCalled();
      return;
    }
    await userEvent.click(screen.getByRole("button", { name: removeName }));
    await waitFor(() => expect(screen.queryByRole("checkbox", { name: "Select tram-11.jpg" })).not.toBeInTheDocument());
    expect(api.updateCollectionItems).toHaveBeenCalledExactlyOnceWith(5, { remove: [11] });
  });

  it("explains why bulk actions are disabled when a matching selection becomes empty", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [listedAsset(11)], total: 60 });
    const { queryClient } = renderAt(collectionHref(MINE.id, MINE.query));
    await screen.findByText("Collection: Trams");
    await selectPage();
    await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching" }));
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [], total: 0 });
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["assets"] });
    });
    await screen.findByText("All 0 matching selected");
    for (const name of ["Tag", "Rating", "Label", "Location", "Inherit metadata", "Add to collection…", "Remove from Trams"]) {
      const action = screen.getByRole("button", { name });
      expect(action).toBeDisabled();
      expect(action.parentElement).toHaveAttribute("title", "The matching selection cannot be resolved to asset IDs.");
    }
  });

  it("sends the collection with a metadata edit of all matching assets", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...MINE, includedCount: 2, excludedCount: 1 }] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [listedAsset(11)], total: 60 });
    vi.mocked(api.bulkAssets).mockResolvedValue({ total: 60, succeeded: 60, failed: 0, errors: [], hasMore: false });
    renderAt(collectionHref(MINE.id, MINE.query));
    await screen.findByText("Collection: Trams");
    await selectPage();
    await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Tag" }));
    const dialog = within(screen.getByRole("dialog"));
    await userEvent.type(dialog.getByLabelText("Add tags (comma-separated)"), "tram");
    await userEvent.click(dialog.getByRole("button", { name: "Confirm (60)" }));
    await waitFor(() =>
      expect(api.bulkAssets).toHaveBeenCalledWith(
        { filter: expect.objectContaining({ q: "tram", collection: MINE.id }), operations: { addTags: ["tram"] } },
        expect.any(AbortSignal),
      ),
    );
  });

  it("retries a partial matching removal with the original IDs after the collection changes", async () => {
    const assets = Array.from({ length: 501 }, (_, i) => listedAsset(i + 1));
    const adjusted = { ...MINE, includedCount: 1, excludedCount: 500 };
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...MINE, includedCount: 1 }] });
    vi.mocked(api.listAssets).mockImplementation(async ({ limit = 50, offset = 0 } = {}) => ({
      assets: assets.slice(offset, offset + limit),
      total: assets.length,
    }));
    vi.mocked(api.updateCollectionItems).mockImplementationOnce(async () => {
      vi.mocked(api.listCollections).mockResolvedValue({ collections: [adjusted] });
      vi.mocked(api.listAssets).mockResolvedValue({ assets: assets.slice(500), total: 1 });
      return adjusted;
    }).mockRejectedValueOnce(new Error("Request timed out"));
    renderAt(collectionHref(MINE.id, MINE.query));
    await screen.findByText("Collection: Trams");
    await selectPage();
    await userEvent.click(screen.getByRole("button", { name: "Select all 501 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Remove from Trams" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("500 of 501 assets updated");
    await screen.findByText("All 1 matching selected");
    await userEvent.click(screen.getByRole("button", { name: "Remove from Trams" }));
    await waitFor(() => expect(api.updateCollectionItems).toHaveBeenCalledTimes(4));
    expect(api.updateCollectionItems).toHaveBeenNthCalledWith(3, 5, { remove: assets.slice(0, 500).map(({ id }) => id) });
    expect(api.updateCollectionItems).toHaveBeenNthCalledWith(4, 5, { remove: [501] });
  });

  it("lists the URL's filters when the collection in it is no longer available", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [] });
    vi.mocked(api.listAssets).mockClear();
    renderAt("/assets?location=Lisbon&collection=4");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(
        expect.objectContaining({ location: "Lisbon", collection: undefined }),
      ),
    );
    expect(screen.getByText("Collection: #4")).toBeInTheDocument();
  });

  it("clears the matching selection and closes the picker if the open collection disappears", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE, LISBON] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [listedAsset(11)], total: 60 });
    const { queryClient } = renderAt(collectionHref(LISBON.id, LISBON.query));
    await screen.findByText("Collection: Lisbon");
    await selectPage();
    await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching" }));
    await openCollectionPicker();
    act(() => {
      queryClient.setQueryData(["collections"], { collections: [MINE] });
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByRole("region", { name: "Bulk selection actions" })).not.toBeInTheDocument();
    expect(api.updateCollectionItems).not.toHaveBeenCalled();
  });

  it.each([
    { query: MINE.query, includedCount: 0, excludedCount: 0 },
    { query: MINE.query, includedCount: 1, excludedCount: 0 },
    { query: MINE.query, includedCount: 0, excludedCount: 1 },
    { query: {}, includedCount: 0, excludedCount: 0 },
  ])(
    "offers every matching action in a collection ($query, +$includedCount -$excludedCount)",
    async ({ query, includedCount, excludedCount }) => {
      vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...MINE, query, includedCount, excludedCount }] });
      vi.mocked(api.listAssets).mockResolvedValue({ assets: [listedAsset(1)], total: 120 });
      renderAt(collectionHref(MINE.id, query));
      await screen.findByText("Collection: Trams");
      await selectPage();
      await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));
      expect(screen.getByRole("button", { name: "Add to collection…" })).toBeEnabled();
      expect(screen.getByRole("button", { name: "Remove from Trams" })).toBeEnabled();
      for (const name of ["Tag", "Rating", "Label", "Location", "Inherit metadata"]) {
        expect(screen.getByRole("button", { name })).toBeEnabled();
      }
    },
  );

  it("shows a literal uploader id as a removable filter after the collection chip is gone", async () => {
    renderAt("/assets?location=Lisbon&uploadedByUserId=2&collection=4");
    await userEvent.click(await screen.findByRole("button", { name: "Remove collection" }));
    expect(screen.getByText("Uploaded by user #2")).toBeInTheDocument();
    vi.mocked(api.listAssets).mockClear();
    await userEvent.click(screen.getByRole("button", { name: "Remove uploader filter" }));
    expect(screen.queryByText("Uploaded by user #2")).not.toBeInTheDocument();
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ location: "Lisbon", uploadedByUserId: undefined })),
    );
  });

  it("saves the current filters, without page or sort, as a collection", async () => {
    vi.mocked(api.createCollection).mockResolvedValue({ ...LISBON, id: 9, name: "Trams", shared: false, ownerUserId: 7 });
    renderAt("/assets?q=tram&myUploads=true&page=3&sort=quality&minQuality=73");
    const open = await screen.findByRole("button", { name: "Save as collection" });
    await waitFor(() => expect(open).toBeEnabled());
    await userEvent.click(open);
    await userEvent.type(screen.getByLabelText("Name"), "Trams");
    await userEvent.click(screen.getByLabelText("Share with every user"));
    await userEvent.click(within(screen.getByRole("dialog", { name: "Save as collection" })).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.createCollection).toHaveBeenCalledWith({
        name: "Trams", shared: true, query: { q: "tram", uploadedByUserId: 7, minQuality: 73 },
      }),
    );
  });

  it("saves the undescribed filter and re-applies it when the collection is opened", async () => {
    vi.mocked(api.createCollection).mockResolvedValue({ ...LISBON, id: 9, name: "To describe", shared: false, ownerUserId: 7 });
    const { unmount } = renderAt("/assets?undescribed=true");
    await userEvent.click(await screen.findByRole("button", { name: "Save as collection" }));
    await userEvent.type(screen.getByLabelText("Name"), "To describe");
    await userEvent.click(within(screen.getByRole("dialog", { name: "Save as collection" })).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.createCollection).toHaveBeenCalledWith({ name: "To describe", shared: false, query: { undescribed: true } }),
    );
    unmount();

    vi.mocked(api.listAssets).mockClear();
    renderAt(collectionHref(9, { undescribed: true }));
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ undescribed: true })));
    expect(screen.getByRole("button", { name: "Remove undescribed filter" })).toBeInTheDocument();
  });

  it("drops the chip when a filter changes", async () => {
    renderAt("/assets?location=Lisbon&collection=4");
    expect(await screen.findByText(/Collection: Lisbon/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
    await waitFor(() => expect(screen.queryByText(/Collection: Lisbon/)).not.toBeInTheDocument());
  });

  it("applies and preserves companion inclusion when opening and saving a collection", async () => {
    const query = { includeCompanions: true };
    vi.mocked(api.listAssets).mockClear();
    vi.mocked(api.createCollection).mockResolvedValue({
      ...LISBON, id: 9, name: "With companions", shared: false, ownerUserId: 7, query,
    });
    renderAt(collectionHref(4, query));

    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining(query)));
    await userEvent.click(screen.getByRole("button", { name: "Save as collection" }));
    await userEvent.type(screen.getByLabelText("Name"), "With companions");
    await userEvent.click(within(screen.getByRole("dialog", { name: "Save as collection" })).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.createCollection).toHaveBeenCalledWith({ name: "With companions", shared: false, query }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ includeCompanions: undefined })),
    );
  });

  it("keeps the collection chip apart from the filter chips", async () => {
    renderAt("/assets?location=Lisbon&collection=4");
    expect(await screen.findByText(/Collection: Lisbon/)).toBeInTheDocument();
    // One filter: the collection is neither counted nor offered to "Clear all".
    expect(screen.getByRole("button", { name: "+ Filter" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear all" })).not.toBeInTheDocument();
    const chips = screen.getByRole("group", { name: "Active filters" });
    expect(chips).not.toHaveTextContent("Collection");
    await userEvent.click(screen.getByRole("button", { name: "Remove collection" }));
    expect(screen.getByText("Place: Lisbon")).toBeInTheDocument();
  });

  it("edit mode keeps the collection while filters change and saves them back to it", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    vi.mocked(api.updateCollection).mockImplementation(async (_id, body) => ({ ...MINE, query: body.query }));
    renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    const save = await screen.findByRole("button", { name: "Save to Trams" });
    expect(screen.queryByRole("button", { name: "Remove collection" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Undescribed only" }));
    await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
    expect(screen.getByText(/Collection: Trams/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Undescribed only" }));
    // Saved while the search box's debounce is still pending.
    await userEvent.type(screen.getByLabelText("Search"), "boat");
    await userEvent.click(save);
    await waitFor(() =>
      expect(api.updateCollection).toHaveBeenCalledWith(5, {
        name: "Trams",
        shared: true,
        query: { q: "boat", undescribed: true },
      }),
    );
    // Back on the normal list with the saved collection open.
    expect(await screen.findByRole("button", { name: "Remove collection" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save to Trams" })).not.toBeInTheDocument();
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ q: "boat", undescribed: true })),
    );
  });

  it("sends collectionPreview only in edit mode, and keeps it off the map link", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    vi.mocked(api.config).mockResolvedValue({ map: { enabled: true } } as never);
    vi.mocked(api.listAssets).mockClear();
    const view = renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    await screen.findByRole("button", { name: "Save to Trams" });
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ collection: 5, collectionPreview: true })),
    );
    const mapLink = await screen.findByRole("link", { name: "Show on map" });
    expect(mapLink.getAttribute("href")).toContain("collection=5");
    expect(mapLink.getAttribute("href")).not.toContain("collectionPreview");
    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));
    expect(screen.getByRole("menuitem", { name: "CSV — current filter" }).getAttribute("href")).toContain(
      "collectionPreview=true",
    );
    view.unmount();

    vi.mocked(api.listAssets).mockClear();
    renderAt(collectionHref(5, MINE.query));
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ collection: 5 })));
    expect(api.listAssets).not.toHaveBeenCalledWith(expect.objectContaining({ collectionPreview: true }));
    vi.mocked(api.config).mockResolvedValue({} as never);
  });

  it("notes that saving without filters keeps only the hand-picked assets", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    await screen.findByRole("button", { name: "Save to Trams" });
    const note = /Without filters, the collection holds only its hand-picked assets/;
    expect(screen.queryByText(note)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
    expect(await screen.findByText(note)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Undescribed only" }));
    await waitFor(() => expect(screen.queryByText(note)).not.toBeInTheDocument());
  });

  it("cancelling edit mode drops the unsaved changes and keeps the collection open", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    vi.mocked(api.updateCollection).mockClear();
    renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    await screen.findByRole("button", { name: "Save to Trams" });
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Undescribed only" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel editing" }));
    expect(screen.queryByRole("button", { name: "Remove undescribed filter" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove collection" })).toBeInTheDocument();
    expect(api.updateCollection).not.toHaveBeenCalled();
  });

  it("keeps unchanged capture instants and includeCompanions when saving", async () => {
    // Stored from another time zone: neither instant is a local midnight here.
    const query = {
      capturedFrom: new Date(2026, 7, 3, 2).toISOString(),
      capturedTo: new Date(2026, 7, 26, 2).toISOString(),
      includeCompanions: true,
    };
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...MINE, query }] });
    vi.mocked(api.updateCollection).mockClear().mockResolvedValue({ ...MINE, query });
    renderAt(`${collectionHref(5, query)}&edit=1`);
    await userEvent.click(await screen.findByRole("button", { name: "Save to Trams" }));
    await waitFor(() => expect(api.updateCollection).toHaveBeenCalledWith(5, { name: "Trams", shared: true, query }));
  });

  it("saves a stored filter the list has no URL param for, but not one removed from the list", async () => {
    const query = { location: "Lisbon", hdr: "pq", futureFilter: "kept" } as Collection["query"];
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...MINE, query }] });
    vi.mocked(api.updateCollection).mockClear().mockResolvedValue({ ...MINE, query });
    // The list as it looks once the HDR filter has been taken off.
    renderAt("/assets?location=Lisbon&collection=5&edit=1");
    await userEvent.click(await screen.findByRole("button", { name: "Save to Trams" }));
    await waitFor(() =>
      expect(api.updateCollection).toHaveBeenCalledWith(5, {
        name: "Trams",
        shared: true,
        query: { location: "Lisbon", futureFilter: "kept" },
      }),
    );
  });

  it("stays in edit mode when a filter changes while the save is in flight", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    let respond: (c: Collection) => void = () => {};
    vi.mocked(api.updateCollection).mockImplementation(() => new Promise<Collection>((resolve) => (respond = resolve)));
    renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    await userEvent.click(await screen.findByRole("button", { name: "Save to Trams" }));
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Undescribed only" }));
    respond(MINE);
    expect(await screen.findByRole("button", { name: "Save to Trams" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Remove undescribed filter" })).toBeInTheDocument();
  });

  it("leaves edit mode when the collections cannot be loaded", async () => {
    vi.mocked(api.listCollections).mockRejectedValue(new Error("boom"));
    renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    expect(await screen.findByRole("button", { name: "Remove collection" })).toBeInTheDocument();
  });

  it("ignores edit mode on another user's shared collection", async () => {
    renderAt(`${collectionHref(4, LISBON.query)}&edit=1`);
    expect(await screen.findByText(/Collection: Lisbon/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("button", { name: "Remove collection" })).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: /Save to/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
    await waitFor(() => expect(screen.queryByText(/Collection: Lisbon/)).not.toBeInTheDocument());
  });

  it("lets an admin edit another user's publishing collection", async () => {
    vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin: true, attributionUserId: 7 } as never);
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...LISBON, publishEnabled: true }] });
    renderAt(`${collectionHref(4, LISBON.query)}&edit=1`);
    expect(await screen.findByRole("button", { name: "Save to Lisbon" })).toBeInTheDocument();
  });

  it("drops the chip when a search typed before edit mode was ruled out commits after it", async () => {
    let respond: (value: { collections: Collection[] }) => void = () => {};
    vi.mocked(api.listCollections).mockImplementation(() => new Promise((resolve) => (respond = resolve)));
    renderAt(`${collectionHref(4, LISBON.query)}&edit=1`);
    await userEvent.type(screen.getByLabelText("Search"), "boat");
    respond({ collections: [LISBON] });
    expect(await screen.findByText(/Collection: Lisbon/)).toBeInTheDocument();
    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ q: "boat" })));
    expect(screen.queryByText(/Collection: Lisbon/)).not.toBeInTheDocument();
  });

  it("offers no save button without filters", async () => {
    renderAt("/assets");
    await waitFor(() => expect(api.listAssets).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "Save as collection" })).not.toBeInTheDocument();
    // No chip to name, so the collections list is not fetched.
    expect(api.listCollections).not.toHaveBeenCalled();
  });

  it("saves a describe-it search and its other filters as a collection", async () => {
    vi.mocked(api.createCollection).mockResolvedValue({ ...LISBON, id: 9, name: "Sunsets", shared: false, ownerUserId: 7 });
    renderAt("/assets?smart=sunset&location=Lisbon");
    await userEvent.click(await screen.findByRole("button", { name: "Save as collection" }));
    await userEvent.type(screen.getByLabelText("Name"), "Sunsets");
    await userEvent.click(within(screen.getByRole("dialog", { name: "Save as collection" })).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.createCollection).toHaveBeenCalledWith({
        name: "Sunsets", shared: false, query: { smart: "sunset", location: "Lisbon" },
      }),
    );
  });

  it("holds the save while my user id is unknown on a my-uploads list", async () => {
    vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin: false, attributionUserId: 0 } as never);
    renderAt("/assets?q=tram&myUploads=true");
    const open = await screen.findByRole("button", { name: "Save as collection" });
    await waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(open).toBeDisabled();
  });
});
