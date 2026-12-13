import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset, Me } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn(),
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listUsers: vi.fn().mockResolvedValue({ users: [] }),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn().mockResolvedValue({ cameraMakes: [], cameraModels: [] }),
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
});
