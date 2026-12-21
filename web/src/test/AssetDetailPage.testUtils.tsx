import { useEffect } from "react";
import { act, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useNavigate, type NavigateFunction } from "react-router";
import { vi } from "vitest";
import AssetDetailPage from "../pages/AssetDetailPage";
import { api } from "../api/client";
import type { AssetDetail, StorageLocation } from "../api/types";

export const asset: AssetDetail = {
  duplicateCopies: [],
  metadataConflicts: [],
  catalogEdits: [],
  id: 42,
  nodeUuid: "uuid-42",
  filePath: "/mnt/scratch/proxy.jpg",
  fileName: "proxy.jpg",
  fileExt: "jpg",
  sizeBytes: 12345,
  indexingStatus: "INDEXED_SHALLOW",
  graphStatus: "UNLINKED",
  lifecycleState: "ACTIVE",
  storageLocationId: 7,
  thumbState: "PENDING",
  orphanedCompanion: false,
};


export const prunableLocation: StorageLocation = {
  id: 7,
  name: "scratch",
  rootPath: "/mnt/scratch",
  tier: "TIER1_LOCAL_SCRATCH",
  readOnly: false,
  prunable: true,
};


export function renderWithClient() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/assets/42"]}>
        <Routes>
          <Route path="/assets/:id" element={<AssetDetailPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}


export const otherAsset: AssetDetail = { ...asset, id: 43, fileName: "a43.jpg", filePath: "/mnt/scratch/a43.jpg" };

// renderAt42AfterVisiting43 renders the page at /assets/43 first, then
// navigates to /assets/42: 43 is then in the query cache, so navigating back
// to it renders straight away with no loading state in between -- the case
// where the page instance (and its controls' local state) is reused.
export async function renderAt42AfterVisiting43() {
  vi.mocked(api.getAsset).mockImplementation(async (id: number) => (id === 43 ? otherAsset : asset));
  vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
  vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

  let navigate: NavigateFunction | undefined;
  function NavigateProbe() {
    const current = useNavigate();
    useEffect(() => {
      navigate = current;
    }, [current]);
    return null;
  }
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter initialEntries={["/assets/43"]}>
        <NavigateProbe />
        <Routes>
          <Route path="/assets/:id" element={<AssetDetailPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  await waitFor(() => expect(screen.getByText("a43.jpg")).toBeInTheDocument());
  const goTo = async (path: string) => {
    await act(async () => {
      await navigate?.(path);
    });
  };
  await goTo("/assets/42");
  await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());
  return goTo;
}
