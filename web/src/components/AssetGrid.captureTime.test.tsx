import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "../pages/AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset } from "../api/types";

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

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
});

const CAPTURED = 1_786_141_362;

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
    capturedAtUnix: CAPTURED,
    ...overrides,
  };
}

function renderPage() {
  vi.mocked(api.listAssets).mockResolvedValue({
    assets: [asset(1, { captureUtcOffsetMin: 420 }), asset(2)],
    total: 2,
  });
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter initialEntries={["/assets?view=grid&sections=none"]}>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("grid tile capture time", () => {
  it("shows local time at the place of capture only for an asset with an offset", async () => {
    renderPage();

    const withOffset = await screen.findByRole("gridcell", { name: /^photo1\.jpg,/ });
    const without = await screen.findByRole("gridcell", { name: /^photo2\.jpg,/ });

    expect(withOffset).toHaveAccessibleName(/\(UTC\+7\)/);
    // Only the tile with an offset names its time as local to the place.
    expect(document.querySelectorAll("[title*='place of capture']")).toHaveLength(1);
    expect(document.querySelector("[title*='place of capture']")).toHaveTextContent(/\(UTC\+7\)/);
    expect(without).not.toHaveAccessibleName(/\(UTC/);
    expect(without).toHaveAccessibleName(new RegExp(new Date(CAPTURED * 1000).toLocaleString().replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  });
});
