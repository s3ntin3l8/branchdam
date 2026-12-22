import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, Me } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn(),
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listUsers: vi.fn().mockResolvedValue({ users: [] }),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    deleteAsset: vi.fn(),
    restoreAsset: vi.fn(),
    purgeTrash: vi.fn(),
  },
}));

function trashed(id: number, name: string, uploadedByUserId?: number): Asset {
  return {
    id,
    nodeUuid: `uuid-${id}`,
    filePath: `/scratch/${name}`,
    fileName: name,
    fileExt: ".jpg",
    sizeBytes: 2048,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "TRASHED",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
    uploadedByUserId,
  };
}

function renderTrashView(me: Partial<Me>) {
  vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false, ...me } as Me);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/assets?lifecycleState=TRASHED"]}>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AssetListPage permanent delete", () => {
  beforeEach(() => {
    vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
    vi.mocked(api.purgeTrash).mockReset();
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [trashed(1, "mine.jpg", 7), trashed(2, "theirs.jpg", 8), trashed(3, "scanned.jpg")],
      total: 3,
    });
  });

  it("lets a non-admin select only their own trashed uploads and deletes them after confirming", async () => {
    vi.mocked(api.purgeTrash).mockResolvedValue({ purged: [1], skipped: [], hasMore: false, nextAfterId: 1 });
    renderTrashView({ attributionUserId: 7 });
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Select mine.jpg" })).toBeEnabled());
    expect(screen.getByRole("checkbox", { name: "Select theirs.jpg" })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "Select scanned.jpg" })).toBeDisabled();

    await userEvent.click(screen.getByRole("checkbox", { name: "Select mine.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Delete permanently" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("cannot be undone");
    expect(api.purgeTrash).not.toHaveBeenCalled();

    await userEvent.click(within(dialog).getByRole("button", { name: "Delete permanently" }));
    await waitFor(() => expect(api.purgeTrash).toHaveBeenCalledWith({ assetIds: [1], afterId: 0 }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(await screen.findByRole("status")).toHaveTextContent("Deleted 1 asset permanently.");
  });

  it("Empty trash asks first, then deletes everything the caller may delete", async () => {
    // Two batches: the hook follows hasMore/nextAfterId.
    vi.mocked(api.purgeTrash)
      .mockResolvedValueOnce({ purged: [1, 2], skipped: [], hasMore: true, nextAfterId: 2 })
      .mockResolvedValueOnce({ purged: [3], skipped: [], hasMore: false, nextAfterId: 3 });
    renderTrashView({ isAdmin: true, attributionUserId: 1 });
    await userEvent.click(await screen.findByRole("button", { name: "Empty trash" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Permanently delete all 3 trashed assets?");

    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(api.purgeTrash).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Empty trash" }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete permanently" }));
    await waitFor(() => expect(api.purgeTrash).toHaveBeenCalledTimes(2));
    expect(api.purgeTrash).toHaveBeenNthCalledWith(1, { all: true, afterId: 0 });
    expect(api.purgeTrash).toHaveBeenNthCalledWith(2, { all: true, afterId: 2 });
    expect(await screen.findByRole("status")).toHaveTextContent("Deleted 3 assets permanently.");
  });

  it("shows no purge controls outside the trash view", async () => {
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true } as Me);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/assets"]}>
          <AssetListPage />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText("/scratch/mine.jpg")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "Empty trash" })).not.toBeInTheDocument();
  });

  it("offers Select all N matching in trash view and purges all 120 resolved ids in one chunk", async () => {
    const allAssets = Array.from({ length: 120 }, (_, i) => trashed(i + 1, `trash-${i + 1}.jpg`, 1));
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      const offset = params?.offset ?? 0;
      const limit = params?.limit ?? 50;
      return {
        assets: allAssets.slice(offset, offset + limit),
        total: 120,
      };
    });
    vi.mocked(api.purgeTrash).mockResolvedValue({
      purged: allAssets.map((a) => a.id),
      skipped: [],
      hasMore: false,
      nextAfterId: 120,
    });

    renderTrashView({ isAdmin: true, attributionUserId: 1 });
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Select trash-1.jpg" })).toBeEnabled());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    expect(screen.getByText("50 selected")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));
    expect(screen.getByText("All 120 matching selected")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select trash-1.jpg" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Delete permanently" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Permanently delete all 120 matching trashed assets?");

    await userEvent.click(within(dialog).getByRole("button", { name: "Delete permanently" }));
    await waitFor(() => expect(api.purgeTrash).toHaveBeenCalledTimes(1));
    expect(api.purgeTrash).toHaveBeenCalledWith({
      assetIds: allAssets.map((a) => a.id),
      afterId: 0,
    });
    expect(vi.mocked(api.purgeTrash).mock.calls[0][0]).not.toHaveProperty("all");
    expect(await screen.findByRole("status")).toHaveTextContent("Deleted 120 assets permanently.");
  });

  it("splits a purge of 1,500 resolved ids into two requests (1000 + 500) without all", async () => {
    const allAssets = Array.from({ length: 1500 }, (_, i) => trashed(i + 1, `trash-${i + 1}.jpg`, 1));
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      const offset = params?.offset ?? 0;
      const limit = params?.limit ?? 50;
      return {
        assets: allAssets.slice(offset, offset + limit),
        total: 1500,
      };
    });
    vi.mocked(api.purgeTrash)
      .mockResolvedValueOnce({
        purged: allAssets.slice(0, 1000).map((a) => a.id),
        skipped: [],
        hasMore: false,
        nextAfterId: 1000,
      })
      .mockResolvedValueOnce({
        purged: allAssets.slice(1000).map((a) => a.id),
        skipped: [],
        hasMore: false,
        nextAfterId: 1500,
      });

    renderTrashView({ isAdmin: true, attributionUserId: 1 });
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Select trash-1.jpg" })).toBeEnabled());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 1500 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Delete permanently" }));

    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete permanently" }));

    await waitFor(() => expect(api.purgeTrash).toHaveBeenCalledTimes(2));
    expect(api.purgeTrash).toHaveBeenNthCalledWith(1, {
      assetIds: allAssets.slice(0, 1000).map((a) => a.id),
      afterId: 0,
    });
    expect(api.purgeTrash).toHaveBeenNthCalledWith(2, {
      assetIds: allAssets.slice(1000).map((a) => a.id),
      afterId: 0,
    });
    expect(vi.mocked(api.purgeTrash).mock.calls[0][0]).not.toHaveProperty("all");
    expect(vi.mocked(api.purgeTrash).mock.calls[1][0]).not.toHaveProperty("all");
    expect(await screen.findByRole("status")).toHaveTextContent("Deleted 1500 assets permanently.");
  });

  it("purges nothing and shows the error when resolveMatchingIds fails", async () => {
    const pageAssets = Array.from({ length: 50 }, (_, i) => trashed(i + 1, `trash-${i + 1}.jpg`, 1));
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      if (params?.limit === 500) {
        return { assets: [trashed(1, "trash-1.jpg", 1)], total: 121 };
      }
      return { assets: pageAssets, total: 120 };
    });

    renderTrashView({ isAdmin: true, attributionUserId: 1 });
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Select trash-1.jpg" })).toBeEnabled());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 120 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Delete permanently" }));

    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete permanently" }));

    expect(
      await within(dialog).findByText(/The matching selection changed while reading asset IDs\. Try again\./),
    ).toBeInTheDocument();
    expect(api.purgeTrash).not.toHaveBeenCalled();
  });

  it("excludes other users' and scanned trashed assets when a non-admin purges all matching", async () => {
    const allAssets = Array.from({ length: 60 }, (_, i) => {
      const id = i + 1;
      if (id % 3 === 0) return trashed(id, `mine-${id}.jpg`, 7);
      if (id % 3 === 1) return trashed(id, `theirs-${id}.jpg`, 8);
      return trashed(id, `scanned-${id}.jpg`);
    });
    const ownIds = allAssets.filter((a) => a.uploadedByUserId === 7).map((a) => a.id);
    vi.mocked(api.listAssets).mockImplementation(async (params) => {
      const offset = params?.offset ?? 0;
      const limit = params?.limit ?? 50;
      return {
        assets: allAssets.slice(offset, offset + limit),
        total: 60,
      };
    });
    vi.mocked(api.purgeTrash).mockResolvedValue({
      purged: ownIds,
      skipped: [],
      hasMore: false,
      nextAfterId: 60,
    });

    renderTrashView({ isAdmin: false, attributionUserId: 7 });
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Select mine-3.jpg" })).toBeEnabled());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching" }));
    await userEvent.click(screen.getByRole("button", { name: "Delete permanently" }));

    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete permanently" }));

    await waitFor(() => expect(api.purgeTrash).toHaveBeenCalledTimes(1));
    expect(api.purgeTrash).toHaveBeenCalledWith({
      assetIds: ownIds,
      afterId: 0,
    });
    expect(await screen.findByRole("status")).toHaveTextContent(`Deleted ${ownIds.length} assets permanently.`);
  });
});
