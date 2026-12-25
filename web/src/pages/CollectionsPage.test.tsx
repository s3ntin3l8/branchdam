import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import CollectionsPage from "./CollectionsPage";
import { api, ApiError } from "../api/client";
import { collectionMapHref } from "../lib/collectionParams";
import type { Collection, CollectionQuery } from "../api/types";

vi.mock("../api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/client")>()),
  api: {
    me: vi.fn(),
    listCollections: vi.fn(),
    getCollectionCount: vi.fn(),
    updateCollection: vi.fn(),
    deleteCollection: vi.fn(),
    createCollection: vi.fn(),
    listLocations: vi.fn(),
    config: vi.fn(),
  },
}));

const MINE: Collection = {
  id: 1,
  name: "Lisbon trams",
  query: { q: "tram", location: "Lisbon" },
  shared: false,
  publishEnabled: false,
  ownerUserId: 7,
  ownerName: "me",
  createdAt: 1,
  updatedAt: 1,
  queryValid: true,
  includedCount: 0,
  excludedCount: 0,
};
const THEIRS: Collection = {
  id: 2,
  name: "Anna uploads",
  query: { uploadedByUserId: 3 },
  shared: true,
  publishEnabled: false,
  ownerUserId: 3,
  ownerName: "anna",
  createdAt: 1,
  updatedAt: 1,
  queryValid: true,
  includedCount: 0,
  excludedCount: 0,
};

function renderPage(
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }),
) {
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <CollectionsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("CollectionsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin: false, attributionUserId: 7 } as never);
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [THEIRS, MINE] });
    vi.mocked(api.getCollectionCount).mockImplementation(async (id: number) => {
      if (id === 2) throw new Error("boom");
      return { total: 12 };
    });
    vi.mocked(api.config).mockResolvedValue({ version: "v1", map: { enabled: true, tileUrl: "t", attribution: "a" } } as never);
    vi.mocked(api.listLocations).mockResolvedValue({
      countries: [],
      cities: [],
      places: [{ id: 1, name: "Ubud", count: 3 }],
    } as never);
  });

  it("links each valid collection to the map, only when the map is enabled", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [MINE, { ...THEIRS, id: 3, name: "Broken", queryValid: false }],
    });
    const { unmount } = renderPage();
    const mine = within(await screen.findByTestId("collection-1"));
    const link = await mine.findByRole("link", { name: "Show on map" });
    expect(link).toHaveAttribute("href", collectionMapHref(1, MINE.query));
    expect(within(screen.getByTestId("collection-3")).queryByRole("link", { name: "Show on map" })).not.toBeInTheDocument();
    unmount();

    vi.mocked(api.config).mockResolvedValue({ version: "v1", map: { enabled: false, tileUrl: "t", attribution: "a" } } as never);
    renderPage();
    const off = within(await screen.findByTestId("collection-1"));
    await waitFor(() => expect(api.config).toHaveBeenCalledTimes(2));
    expect(off.queryByRole("link", { name: "Show on map" })).not.toBeInTheDocument();
  });

  it("describes empty filters as hand-picked and shows the adjustment counts", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [{ ...MINE, query: {}, includedCount: 3, excludedCount: 2 }, THEIRS],
    });
    renderPage();
    const mine = within(await screen.findByTestId("collection-1"));
    expect(mine.getByText("Hand-picked")).toBeInTheDocument();
    expect(mine.getByText("+3 added, −2 removed")).toBeInTheDocument();
    expect(within(screen.getByTestId("collection-2")).queryByText(/added,.*removed/)).not.toBeInTheDocument();
  });

  it("creates a collection from the New collection dialog, with an exclusive end day", async () => {
    vi.mocked(api.createCollection).mockResolvedValue({ ...MINE, id: 9 });
    renderPage();
    await userEvent.click(screen.getByRole("button", { name: "New collection" }));
    const dialog = screen.getByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Name"), "Indonesia 2026");
    await userEvent.type(within(dialog).getByLabelText("Captured from"), "2026-08-03");
    await userEvent.type(within(dialog).getByLabelText("Captured to"), "2026-08-25");
    await within(dialog).findByRole("option", { name: "Ubud (3)" });
    await userEvent.selectOptions(within(dialog).getByLabelText("Location"), "Ubud");
    await userEvent.click(within(dialog).getByLabelText("Share with every user"));
    await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.createCollection).toHaveBeenCalledWith({
        name: "Indonesia 2026",
        shared: true,
        query: {
          capturedFrom: new Date(2026, 7, 3).toISOString(),
          capturedTo: new Date(2026, 7, 26).toISOString(),
          location: "Ubud",
        },
      }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    // The list is fetched again, which shows the new collection.
    await waitFor(() => expect(api.listCollections).toHaveBeenCalledTimes(2));
  });

  it("omits empty fields and shows the API's message on a name collision", async () => {
    vi.mocked(api.createCollection).mockRejectedValue(new ApiError(409, "you already have a collection with that name"));
    renderPage();
    await userEvent.click(screen.getByRole("button", { name: "New collection" }));
    const dialog = screen.getByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Name"), "Lisbon trams");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("you already have a collection with that name");
    expect(api.createCollection).toHaveBeenCalledWith({ name: "Lisbon trams", shared: false, query: {} });
  });

  it("offers Edit filters on own collections only", async () => {
    renderPage();
    const mine = await screen.findByTestId("collection-1");
    await waitFor(() =>
      expect(within(mine).getByRole("link", { name: "Edit filters" })).toHaveAttribute(
        "href",
        "/assets?q=tram&location=Lisbon&collection=1&edit=1",
      ),
    );
    expect(within(screen.getByTestId("collection-2")).queryByRole("link", { name: "Edit filters" })).not.toBeInTheDocument();
  });

  it("lists cards with owner, shared badge and a lazily loaded count", async () => {
    renderPage();
    const mine = await screen.findByTestId("collection-1");
    await waitFor(() => expect(mine).toHaveTextContent("12 assets"));
    expect(mine).toHaveTextContent("by you");
    expect(within(mine).getByRole("link", { name: "Lisbon trams" })).toHaveAttribute(
      "href",
      "/assets?q=tram&location=Lisbon&collection=1",
    );

    const theirs = screen.getByTestId("collection-2");
    expect(theirs).toHaveTextContent("Shared");
    expect(theirs).toHaveTextContent("by anna");
    // One failing count does not break the list.
    await waitFor(() => expect(theirs).toHaveTextContent("Count unavailable"));
    // Not the owner, not an admin: no controls.
    expect(within(theirs).queryByRole("button")).not.toBeInTheDocument();
  });

  it("refetches a total when the hand-picked list sizes change", async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [MINE] });
    renderPage(queryClient);
    const mine = await screen.findByTestId("collection-1");
    await waitFor(() => expect(mine).toHaveTextContent("12 assets"));

    // Another session hand-picks an asset; the live nudge refetches the list.
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...MINE, includedCount: 1 }] });
    vi.mocked(api.getCollectionCount).mockResolvedValue({ total: 13 });
    await queryClient.invalidateQueries({ queryKey: ["collections"] });
    await waitFor(() => expect(mine).toHaveTextContent("13 assets"));
  });

  it("lets the owner rename, share and delete", async () => {
    vi.mocked(api.updateCollection).mockResolvedValue({ ...MINE, shared: true });
    vi.mocked(api.deleteCollection).mockResolvedValue({ ok: true });
    renderPage();
    const mine = await screen.findByTestId("collection-1");

    await userEvent.click(within(mine).getByRole("button", { name: "Share with everyone" }));
    await waitFor(() =>
      expect(api.updateCollection).toHaveBeenCalledWith(1, { name: "Lisbon trams", query: MINE.query, shared: true }),
    );

    await userEvent.click(within(mine).getByRole("button", { name: "Rename" }));
    const input = within(mine).getByLabelText("New name for Lisbon trams");
    await userEvent.clear(input);
    await userEvent.type(input, "Trams");
    await userEvent.click(within(mine).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.updateCollection).toHaveBeenLastCalledWith(1, { name: "Trams", query: MINE.query, shared: false }),
    );

    await userEvent.click(within(mine).getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(api.deleteCollection).toHaveBeenCalledWith(1));
  });

  it("summarizes saved rating and quality thresholds and includes them in the link", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [{ ...MINE, query: { minRating: 4, minQuality: 80 } }],
    });
    renderPage();
    const mine = await screen.findByTestId("collection-1");
    expect(mine).toHaveTextContent("rating ≥ 4 · quality ≥ 80");
    expect(within(mine).getByRole("link", { name: MINE.name })).toHaveAttribute(
      "href",
      "/assets?minRating=4&minQuality=80&collection=1",
    );
  });

  it("summarizes saved capture bounds as inclusive local days", async () => {
    vi.stubEnv("TZ", "UTC");
    try {
      const capturedFrom = "2026-08-02T22:00:00.000Z";
      const capturedTo = "2026-08-25T22:00:00.000Z";
      vi.mocked(api.listCollections).mockResolvedValue({
        collections: [
          { ...MINE, query: { capturedFrom, capturedTo } },
          { ...MINE, id: 2, query: { capturedFrom } },
          { ...MINE, id: 3, query: { capturedTo: "2026-08-26T00:00:00.000Z" } },
          { ...MINE, id: 4, query: { capturedFrom: "0013-08-02T22:00:00.000Z" } },
        ],
      });
      renderPage();
      const full = { day: "numeric", month: "short", year: "numeric" } as const;
      const format = (iso: string, options: Intl.DateTimeFormatOptions = full) =>
        new Date(iso).toLocaleDateString(undefined, options);
      const start = format(capturedFrom, { day: "numeric", month: "short" });
      expect(await screen.findByText(`${start} – ${format("2026-08-25T00:00:00Z")}`)).toBeInTheDocument();
      expect(screen.getByText(`from ${format(capturedFrom)}`)).toBeInTheDocument();
      expect(screen.getByText(`until ${format("2026-08-25T00:00:00Z")}`)).toBeInTheDocument();
      expect(screen.getByText(`from ${format("0013-08-02T22:00:00.000Z")}`)).toBeInTheDocument();
    } finally {
      vi.unstubAllEnvs();
    }
  });

  it("names a saved colour label", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...MINE, query: { label: "Red" } }] });
    renderPage();
    expect(await screen.findByText("label: Red")).toBeInTheDocument();
  });

  it("summarizes every collection filter on its own", async () => {
    const filters = {
      q: "tram",
      smart: "sunset at sea",
      tag: "boat",
      person: "Anna",
      location: "Lisbon",
      cameraMake: "DJI",
      cameraModel: "Osmo Action 5 Pro",
      mediaType: "video",
      minDuration: 0,
      maxDuration: 90,
      graphStatus: "UNLINKED",
      lifecycleState: "ACTIVE",
      storageLocationId: 1,
      unlinkedOnly: true,
      includeCompanions: true,
      undescribed: true,
      uploadedByUserId: 3,
      capturedFrom: "2026-08-02T22:00:00.000Z",
      capturedTo: "2026-08-25T22:00:00.000Z",
      addedFrom: "2026-08-10T10:00:00.000Z",
      addedTo: "2026-08-10T12:00:00.000Z",
      minRating: 4,
      pick: "pick",
      origin: "mobile",
      published: "yes",
      device: "pixel-9",
      label: "Red",
      minQuality: 80,
      hasMetadataConflicts: true,
      editedNotExported: true,
      final: true,
      editOutdated: true,
      minAltitude: "0",
      maxAltitude: "120",
      hdr: "hlg",
      colorProfile: "log",
      orientation: "portrait",
      fps: "29.97",
    } satisfies Required<CollectionQuery>;
    const collections = Object.entries(filters).map(([key, value], index) => ({
      ...MINE,
      id: index + 10,
      name: key,
      query: { [key]: value },
    }));
    vi.mocked(api.listCollections).mockResolvedValue({ collections });
    renderPage();
    await screen.findByRole("link", { name: "q" });
    for (const { id, name } of collections) {
      const summary = screen.getByTestId(`collection-${id}`).querySelector("p[title]");
      expect(summary?.textContent, name).toBeTruthy();
      expect(summary, name).not.toHaveTextContent("All assets");
    }
    expect(screen.getByText("with companions")).toBeInTheDocument();
  });

  it("summarizes a saved semantic search and carries it into the asset list link", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [{ ...MINE, query: { smart: "sunset at sea" } }],
    });
    renderPage();
    const mine = await screen.findByTestId("collection-1");
    expect(mine).toHaveTextContent("“sunset at sea”");
    expect(within(mine).getByRole("link", { name: MINE.name })).toHaveAttribute(
      "href",
      "/assets?smart=sunset+at+sea&collection=1",
    );
  });

  it("summarizes a saved undescribed filter and includes it in the link", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [{ ...MINE, query: { tag: "boat", undescribed: true } }],
    });
    renderPage();
    const mine = await screen.findByTestId("collection-1");
    expect(mine).toHaveTextContent("#boat · undescribed");
    expect(within(mine).getByRole("link", { name: MINE.name })).toHaveAttribute(
      "href",
      "/assets?tag=boat&undescribed=true&collection=1",
    );
  });

  it("flags a stored query that no longer validates instead of summarising it", async () => {
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [{ ...MINE, query: {}, queryValid: false }],
    });
    renderPage();
    const mine = await screen.findByTestId("collection-1");
    expect(mine).toHaveTextContent("Saved query is no longer valid");
    expect(mine).not.toHaveTextContent("All assets");
    expect(api.getCollectionCount).not.toHaveBeenCalled();
    // It can only be deleted: opening it would list the whole library and
    // saving it back would PUT the invalid query.
    await waitFor(() => expect(within(mine).getByRole("button", { name: "Delete" })).toBeInTheDocument());
    expect(within(mine).queryByRole("link")).not.toBeInTheDocument();
    expect(within(mine).queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
    expect(within(mine).queryByRole("button", { name: "Share with everyone" })).not.toBeInTheDocument();
  });

  it("lets an admin delete another user's shared collection", async () => {
    vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin: true, attributionUserId: 7 } as never);
    renderPage();
    const theirs = await screen.findByTestId("collection-2");
    await waitFor(() => expect(within(theirs).getByRole("button", { name: "Delete" })).toBeInTheDocument());
    expect(within(theirs).queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
  });

  it("lets an admin change another user's publishing collection", async () => {
    vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin: true, attributionUserId: 7 } as never);
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [{ ...THEIRS, publishEnabled: true }] });
    renderPage();
    const theirs = await screen.findByTestId("collection-2");
    expect(await within(theirs).findByRole("button", { name: "Rename" })).toBeInTheDocument();
    expect(within(theirs).getByRole("link", { name: "Edit filters" })).toBeInTheDocument();
    expect(within(theirs).queryByRole("button", { name: "Stop sharing" })).not.toBeInTheDocument();
  });
});
