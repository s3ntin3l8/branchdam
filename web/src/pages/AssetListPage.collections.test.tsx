import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Collection } from "../api/types";
import { collectionHref } from "../lib/collectionParams";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getAssetFacets: vi.fn().mockResolvedValue({ cameraMakes: [], cameraModels: [] }),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    me: vi.fn().mockResolvedValue({ authenticated: true, isAdmin: false, attributionUserId: 7 }),
    listCollections: vi.fn(),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: true, configured: true, reachable: true }),
    createCollection: vi.fn(),
    updateCollection: vi.fn(),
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

function renderAt(url: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[url]}>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AssetListPage smart collections", () => {
  beforeEach(() => {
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

  it.each([
    { includedCount: 0, excludedCount: 0, offered: true },
    { includedCount: 1, excludedCount: 0, offered: false },
    { includedCount: 0, excludedCount: 1, offered: false },
  ])(
    "offers select-all-matching only in a collection without hand-picked assets (+$includedCount -$excludedCount)",
    async ({ includedCount, excludedCount, offered }) => {
      vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...LISBON, includedCount, excludedCount }] });
      vi.mocked(api.listAssets).mockResolvedValue({
        assets: [{ id: 1, fileName: "tram.jpg", fileExt: "jpg", lifecycleState: "ACTIVE" }],
        total: 120,
      } as never);
      renderAt("/assets?location=Lisbon&collection=4");
      await screen.findByText(/Collection: Lisbon/);
      await userEvent.click(await screen.findByRole("checkbox", { name: "Select all on this page" }));
      expect(screen.getByText("1 selected")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Select all 120 matching" }) !== null).toBe(offered);
      vi.mocked(api.listAssets).mockResolvedValue({ assets: [], total: 0 } as never);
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
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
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
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.createCollection).toHaveBeenCalledWith({ name: "To describe", shared: false, query: { undescribed: true } }),
    );
    unmount();

    vi.mocked(api.listAssets).mockClear();
    renderAt(collectionHref(9, { undescribed: true }));
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ undescribed: true })));
    expect(screen.getByLabelText("Undescribed Only")).toBeChecked();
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
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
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
    expect(screen.getByRole("button", { name: "More filters" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear all" })).not.toBeInTheDocument();
    const chips = screen.getByRole("group", { name: "Active filters" });
    expect(chips).not.toHaveTextContent("Collection");
    await userEvent.click(screen.getByRole("button", { name: "Remove collection" }));
    expect(screen.getByText("Location: Lisbon")).toBeInTheDocument();
  });

  it("edit mode keeps the collection while filters change and saves them back to it", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    vi.mocked(api.updateCollection).mockImplementation(async (_id, body) => ({ ...MINE, query: body.query }));
    renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    const save = await screen.findByRole("button", { name: "Save to Trams" });
    expect(screen.queryByRole("button", { name: "Remove collection" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^More filters/ }));
    await userEvent.click(screen.getByLabelText("Undescribed Only"));
    await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
    expect(screen.getByText(/Collection: Trams/)).toBeInTheDocument();
    await userEvent.click(screen.getByLabelText("Undescribed Only"));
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

  it("cancelling edit mode drops the unsaved changes and keeps the collection open", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    vi.mocked(api.updateCollection).mockClear();
    renderAt(`${collectionHref(5, MINE.query)}&edit=1`);
    await screen.findByRole("button", { name: "Save to Trams" });
    await userEvent.click(screen.getByRole("button", { name: /^More filters/ }));
    await userEvent.click(screen.getByLabelText("Undescribed Only"));
    await userEvent.click(screen.getByRole("button", { name: "Cancel editing" }));
    expect(screen.getByLabelText("Undescribed Only")).not.toBeChecked();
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
    await userEvent.click(screen.getByRole("button", { name: /^More filters/ }));
    await userEvent.click(screen.getByLabelText("Undescribed Only"));
    respond(MINE);
    expect(await screen.findByRole("button", { name: "Save to Trams" })).toBeEnabled();
    expect(screen.getByLabelText("Undescribed Only")).toBeChecked();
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
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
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
