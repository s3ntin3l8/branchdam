import { useEffect } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation, useNavigate, useNavigationType, type NavigateFunction } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import AssetDetailPage from "./AssetDetailPage";
import { api } from "../api/client";
import type { AssetDetail, Collection, CompanionPairingListItem, StorageLocation } from "../api/types";
import { encodeListContext } from "../lib/listContext";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false, attributionUserId: 7 }),
    config: vi.fn().mockResolvedValue({ version: "test" }),
    listPairings: vi.fn().mockResolvedValue({ pairings: [], total: 0 }),
    listProcessingFailures: vi.fn(),
    listAssets: vi.fn(),
    putAssetField: vi.fn(),
    retryProcessing: vi.fn(),
    getAsset: vi.fn(),
    listCollections: vi.fn(),
    updateCollectionItems: vi.fn(),
    getSimilarAssets: vi.fn().mockResolvedValue({ assets: [] }),
    getAssetMetadata: vi.fn().mockResolvedValue({ metadata: [] }),
    getSmartSearchStatus: vi.fn(),
    listAssetTags: vi.fn().mockResolvedValue({ tags: [] }),
    listAssetAnnotations: vi.fn().mockResolvedValue({ annotations: [] }),
    getAssetFields: vi.fn().mockResolvedValue({ fields: [] }),
    addAssetTag: vi.fn(),
    deleteAssetTag: vi.fn(),
    getAssetPeople: vi.fn().mockResolvedValue({ people: [] }),
    deleteAssetPerson: vi.fn(),
    getAssetTrack: vi.fn().mockResolvedValue({ type: "FeatureCollection", features: [] }),
    getAssetLocation: vi.fn().mockResolvedValue({ location: null }),
    putAssetLocation: vi.fn(),
    deleteAssetLocation: vi.fn(),
    getAssetLineage: vi.fn(),
    getAssetSyncStatus: vi.fn().mockResolvedValue({ sync: [] }),
    getAssetEnrichment: vi.fn().mockResolvedValue({
      nodeId: 42,
      faces: { state: "done", reason: "", updatedAt: 1700000000 },
      smartSearch: { state: "pending", reason: "" },
      transcript: { state: "notApplicable", reason: "" },
      ocr: { state: "disabled", reason: "" },
      summary: { state: "notApplicable", reason: "" },
    }),
    retrySync: vi.fn(),
    pruneCache: vi.fn(),
    listStorageLocations: vi.fn(),
    inheritMetadata: vi.fn(),
    deleteAsset: vi.fn(),
    trashAsset: vi.fn(),
    listAssetFrames: vi.fn().mockResolvedValue({ frames: [], total: 0 }),
    restoreAsset: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    streamUrl: vi.fn((id: number) => `/api/v1/assets/${id}/stream`),
  },
}));

const asset: AssetDetail = {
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

const prunableLocation: StorageLocation = {
  id: 7,
  name: "scratch",
  rootPath: "/mnt/scratch",
  tier: "TIER1_LOCAL_SCRATCH",
  readOnly: false,
  prunable: true,
};

function renderWithClient() {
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

const otherAsset: AssetDetail = { ...asset, id: 43, fileName: "a43.jpg", filePath: "/mnt/scratch/a43.jpg" };

it.each(["ACTIVE", "MISSING"] as const)("adds the displayed %s asset to a collection", async (lifecycleState) => {
  const collection: Collection = {
    id: 9, name: "Porto", ownerUserId: 7, ownerName: "me", query: {}, queryValid: true, shared: false,
    createdAt: 1, updatedAt: 1, includedCount: 0, excludedCount: 0,
  };
  const displayedAsset = { ...asset, lifecycleState };
  vi.mocked(api.getAsset).mockResolvedValueOnce(displayedAsset);
  vi.mocked(api.getAssetLineage).mockResolvedValueOnce({ rootId: 42, nodes: [displayedAsset], edges: [] });
  vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [] });
  vi.mocked(api.listCollections).mockResolvedValue({ collections: [collection] });
  vi.mocked(api.updateCollectionItems).mockResolvedValue({ ...collection, includedCount: 1 });
  renderWithClient();

  await userEvent.click(await screen.findByRole("button", { name: "Add to collection…" }));
  const picker = within(screen.getByRole("dialog"));
  await picker.findByRole("option", { name: "Porto" });
  await userEvent.selectOptions(picker.getByLabelText("Collection"), "9");
  await userEvent.click(picker.getByRole("button", { name: "Add" }));
  expect(await screen.findByText("Included 1 asset in Porto.")).toBeInTheDocument();
  expect(api.updateCollectionItems).toHaveBeenCalledExactlyOnceWith(9, { add: [42] });
});

it.each(["ARCHIVED", "TRASHED"] as const)("hides Add to collection for a %s asset", async (lifecycleState) => {
  const unavailableAsset = { ...asset, lifecycleState };
  vi.mocked(api.getAsset).mockResolvedValueOnce(unavailableAsset);
  vi.mocked(api.getAssetLineage).mockResolvedValueOnce({ rootId: 42, nodes: [unavailableAsset], edges: [] });
  vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [] });
  renderWithClient();

  await screen.findByRole("heading", { name: asset.fileName });
  expect(screen.queryByRole("button", { name: "Add to collection…" })).not.toBeInTheDocument();
});

describe("AssetDetailPage metadata conflicts", () => {
  it("shows a warning with both source values for each conflict", async () => {
    vi.mocked(api.getAsset).mockResolvedValueOnce({
      ...asset,
      metadataConflicts: [
        { key: "rating", embedded: "5", sidecar: "1" },
        { key: "keywords", embedded: '["beach","seagull"]', sidecar: '["coast"]' },
        { key: "captureTime", embedded: "2025-01-02T11:30:00", sidecar: "2025-01-02T11:45:00" },
      ],
    });
    vi.mocked(api.getAssetMetadata).mockResolvedValueOnce({
      metadata: [
        { nodeId: 42, source: "exiftool", key: "XMP:Rating", value: "1" },
        { nodeId: 42, source: "internal", key: "internal:conflict:rating", value: "5" },
        { nodeId: 42, source: "internal", key: "internal:conflict-sidecar:rating", value: "1" },
      ],
    });
    renderWithClient();

    const chip = await screen.findByText("3 metadata conflicts");
    await userEvent.click(chip);
    const warning = within(chip.closest("details")!);
    expect(warning.getByText("Rating")).toBeVisible();
    expect(warning.getByText("5")).toBeVisible();
    expect(warning.getByText("1")).toBeVisible();
    expect(warning.getByText("Keywords")).toBeVisible();
    expect(warning.getByText("beach, seagull")).toBeVisible();
    expect(warning.getByText("coast")).toBeVisible();
    expect(warning.getAllByText("Sidecar (used)")).toHaveLength(2);
    expect(warning.getByText("Capture time")).toBeVisible();
    expect(warning.getByText("Sidecar", { exact: true })).toBeVisible();
    expect(await screen.findByText("Extracted Tags & EXIF (1)")).toBeVisible();
    const extractedTags = within(screen.getByRole("region", { name: "Extracted metadata" }));
    expect(extractedTags.getByText("XMP:Rating")).toBeVisible();
    expect(extractedTags.queryByText(/^internal:conflict/)).not.toBeInTheDocument();
  });

  it("hides the warning when there are no conflicts", async () => {
    vi.mocked(api.getAsset).mockResolvedValueOnce(asset);
    renderWithClient();
    await screen.findByText(/Extracted Tags & EXIF/);
    expect(screen.queryByText(/metadata conflict/)).not.toBeInTheDocument();
  });
});

describe("AssetDetailPage processing row", () => {
  it("renders the Processing heading with enrichment chips", async () => {
    vi.mocked(api.getAsset).mockResolvedValueOnce(asset);
    renderWithClient();
    expect(await screen.findByRole("heading", { name: "Processing" })).toBeVisible();
    expect(screen.getByText("Faces")).toBeVisible();
    expect(screen.getByText("pending")).toBeVisible();
  });
});

describe("AssetDetailPage quality", () => {
  it("explains the stored measurements and shows a badge on a scored similar-asset card", async () => {
    vi.mocked(api.getAsset).mockResolvedValueOnce(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.getSmartSearchStatus).mockResolvedValueOnce({
      enabled: true, configured: true, reachable: true, model: "", reindexing: false,
      indexed: 2, backlog: 0, failed: 0, skipped: 0,
    });
    vi.mocked(api.getSimilarAssets).mockResolvedValueOnce({ assets: [{ ...otherAsset, distance: 4 }] });
    const storedQuality = (nodeId: number, values: Record<string, string>) =>
      Object.entries(values).map(([key, value]) => ({ nodeId, source: "internal", key: `quality:${key}`, value }));
    vi.mocked(api.getAssetMetadata)
      .mockResolvedValueOnce({ metadata: storedQuality(42, {
        score: "86.3", sharpness: "312.5", exposure_mean: "0.48", clipped_pct: "1.2", face_score: "0.032",
      }) })
      .mockResolvedValueOnce({ metadata: storedQuality(43, { score: "71.2" }) });
    renderWithClient();

    const quality = within(await screen.findByRole("region", { name: "Quality score" }));
    expect(quality.getByText("Quality 86.3/100")).toBeInTheDocument();
    expect(quality.getByText("Sharpness")).toBeInTheDocument();
    expect(quality.getByText("312.5")).toBeInTheDocument();
    expect(quality.getByText("Exposure")).toBeInTheDocument();
    expect(quality.getByText("48% brightness · 1.2% clipped")).toBeInTheDocument();
    expect(quality.getByText("Face score")).toBeInTheDocument();
    expect(quality.getByText("0.032")).toBeInTheDocument();
    expect(await within(screen.getByRole("link", { name: /a43\.jpg/ })).findByText("Quality 71.2/100")).toBeInTheDocument();
  });
});

describe("AssetDetailPage video production fields", () => {
  it("summarizes the frame rate, timecode, HDR and reel/take a clip was recorded with", async () => {
    vi.mocked(api.getAsset).mockResolvedValueOnce(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.getSmartSearchStatus).mockResolvedValueOnce({
      enabled: false, configured: false, reachable: false, model: "", reindexing: false,
      indexed: 0, backlog: 0, failed: 0, skipped: 0,
    });
    const row = (source: string, key: string, value: string) => ({ nodeId: 42, source, key, value });
    vi.mocked(api.getAssetMetadata).mockResolvedValueOnce({
      metadata: [
        row("ffprobe", "ffprobe:fps", "29.97"),
        row("ffprobe", "ffprobe:start_timecode", "01:02:03;04"),
        row("ffprobe", "ffprobe:hdr", "pq"),
        row("internal", "internal:color_profile", "dlog_m"),
        row("exiftool", "XMP:TapeName", "A001"),
      ],
    });
    renderWithClient();

    const production = within(await screen.findByLabelText("Video production"));
    expect(production.getByRole("link", { name: "29.97 fps" })).toHaveAttribute("href", "/assets?fps=29.97");
    expect(production.getByText("01:02:03;04")).toBeInTheDocument();
    expect(production.getByRole("link", { name: "HDR (PQ)" })).toHaveAttribute("href", "/assets?hdr=pq");
    expect(production.getByRole("link", { name: "D-Log M (log, needs a LUT)" })).toHaveAttribute(
      "href",
      "/assets?colorProfile=log",
    );
    expect(production.getByText("Reel")).toBeInTheDocument();
    expect(production.getByText("A001")).toBeInTheDocument();
  });

  it("omits Colour profile from Video production when internal:color_profile is absent", async () => {
    vi.mocked(api.getAsset).mockResolvedValueOnce(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.getSmartSearchStatus).mockResolvedValueOnce({
      enabled: false, configured: false, reachable: false, model: "", reindexing: false,
      indexed: 0, backlog: 0, failed: 0, skipped: 0,
    });
    const row = (source: string, key: string, value: string) => ({ nodeId: 42, source, key, value });
    vi.mocked(api.getAssetMetadata).mockResolvedValueOnce({
      metadata: [row("ffprobe", "ffprobe:fps", "29.97")],
    });
    renderWithClient();

    const production = within(await screen.findByLabelText("Video production"));
    expect(production.queryByText("Colour profile")).not.toBeInTheDocument();
  });
});

// renderAt42AfterVisiting43 renders the page at /assets/43 first, then
// navigates to /assets/42: 43 is then in the query cache, so navigating back
// to it renders straight away with no loading state in between -- the case
// where the page instance (and its controls' local state) is reused.
async function renderAt42AfterVisiting43() {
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

describe("AssetDetailPage purge control", () => {
  // A purge planned for 42 must not survive a navigation to 43, where
  // Confirm Purge would execute 43 under 42's candidate list.
  it("drops a planned purge when navigating to another asset", async () => {
    vi.mocked(api.pruneCache).mockReset();
    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: false,
      candidates: [{ nodeId: 42, filePath: asset.filePath, sizeBytes: asset.sizeBytes, purged: false }],
    });
    const goTo = await renderAt42AfterVisiting43();

    await userEvent.click(await screen.findByRole("button", { name: /purge cache/i }));
    await waitFor(() => expect(screen.getByRole("button", { name: /confirm purge/i })).toBeInTheDocument());

    await goTo("/assets/43");
    await waitFor(() => expect(screen.getByText("a43.jpg")).toBeInTheDocument());

    expect(screen.queryByRole("button", { name: /confirm purge/i })).not.toBeInTheDocument();
    expect(api.pruneCache).toHaveBeenCalledTimes(1);
  });

  it("checks eligibility then executes on confirm", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: false,
      candidates: [{ nodeId: 42, filePath: asset.filePath, sizeBytes: asset.sizeBytes, purged: false }],
    });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    const purgeButton = await screen.findByRole("button", { name: /purge cache/i });
    await userEvent.click(purgeButton);
    await waitFor(() =>
      expect(api.pruneCache).toHaveBeenCalledWith({ storageLocationId: 7, nodeIds: [42] }),
    );
    await waitFor(() => expect(screen.getByRole("button", { name: /confirm purge/i })).toBeInTheDocument());

    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: true,
      candidates: [{ nodeId: 42, filePath: asset.filePath, sizeBytes: asset.sizeBytes, purged: true }],
    });
    await userEvent.click(screen.getByRole("button", { name: /confirm purge/i }));
    await waitFor(() =>
      expect(api.pruneCache).toHaveBeenCalledWith({ storageLocationId: 7, nodeIds: [42], execute: true }),
    );
    await waitFor(() => expect(screen.getByText("Cache purged.")).toBeInTheDocument());
  });

  it("reports ineligible when the plan returns no candidates", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.pruneCache).mockResolvedValueOnce({ executed: false, candidates: [] });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    const purgeButton = await screen.findByRole("button", { name: /purge cache/i });
    await userEvent.click(purgeButton);
    await waitFor(() => expect(screen.getByText(/not eligible for pruning/i)).toBeInTheDocument());
  });

  // Execute re-verifies eligibility right before deleting (TOCTOU fix), so
  // a 200 response can still report purged=false for this asset's own
  // candidate -- e.g. the Tier-3 master went MISSING between the dry-run
  // and this click. The UI must key its message off that per-candidate
  // outcome, not off the request having merely succeeded.
  it("shows a failure message when the confirmed purge reports purged=false", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: false,
      candidates: [{ nodeId: 42, filePath: asset.filePath, sizeBytes: asset.sizeBytes, purged: false }],
    });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    const purgeButton = await screen.findByRole("button", { name: /purge cache/i });
    await userEvent.click(purgeButton);
    await waitFor(() => expect(screen.getByRole("button", { name: /confirm purge/i })).toBeInTheDocument());

    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: true,
      candidates: [{
        nodeId: 42, filePath: asset.filePath, sizeBytes: asset.sizeBytes, purged: false,
        error: "node is no longer eligible for pruning: verified Tier-3 ancestor lost since Plan",
      }],
    });
    await userEvent.click(screen.getByRole("button", { name: /confirm purge/i }));

    await waitFor(() => expect(screen.getByText(/purge failed/i)).toBeInTheDocument());
    expect(screen.queryByText("Cache purged.")).not.toBeInTheDocument();
  });
});

describe("AssetDetailPage trash control", () => {
  it("does not mutate until the dialog is confirmed, and Cancel dismisses it", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    await userEvent.click(await screen.findByRole("button", { name: /trash/i }));
    expect(await screen.findByRole("dialog", { name: /trash/i })).toBeInTheDocument();
    expect(api.trashAsset).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: /cancel/i }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.trashAsset).not.toHaveBeenCalled();
  });

  it("trashes on confirm and closes the dialog", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.trashAsset).mockResolvedValueOnce({ ok: true });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    await userEvent.click(await screen.findByRole("button", { name: /trash/i }));
    await userEvent.click(await screen.findByRole("button", { name: /confirm trash/i }));

    await waitFor(() => expect(api.trashAsset).toHaveBeenCalledWith(42, { keepExports: false }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("Escape dismisses the dialog without mutating", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    await userEvent.click(await screen.findByRole("button", { name: /trash/i }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.trashAsset).not.toHaveBeenCalled();
  });
});

describe("AssetDetailPage trash dialog: remove from devices", () => {
  const pairing: CompanionPairingListItem = {
    id: 1,
    agentId: "phone",
    friendlyLabel: "Phone",
    createdAtUnix: 1700000000,
    createdBy: "admin",
    activeKeyCount: 1,
    deleteDefault: "ask",
  };

  function setup(opts: { isAdmin?: boolean; defaultOn: boolean; pairings: CompanionPairingListItem[] }) {
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: opts.isAdmin ?? true, attributionUserId: 7 });
    vi.mocked(api.config).mockResolvedValue({ version: "test", trash: { removeFromDevicesDefault: opts.defaultOn } });
    vi.mocked(api.listPairings).mockResolvedValue({ pairings: opts.pairings, total: opts.pairings.length });
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.trashAsset).mockReset();
    vi.mocked(api.trashAsset).mockResolvedValue({ ok: true });
  }

  afterEach(() => {
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false, attributionUserId: 7 });
  });

  it("ticks the box when the setting is true and sends the value", async () => {
    setup({ defaultOn: true, pairings: [pairing] });
    renderWithClient();
    await userEvent.click(await screen.findByRole("button", { name: "Trash" }));
    const box = await screen.findByRole("checkbox", { name: /also remove from my devices/i });
    await waitFor(() => expect(box).toBeChecked());
    expect(screen.getByText(/phones ask before deleting/i)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /confirm trash/i }));
    await waitFor(() => expect(api.trashAsset).toHaveBeenCalledWith(42, { keepExports: false, removeFromDevices: true }));
  });

  it("leaves the box unticked when the setting is false and sends the chosen value", async () => {
    setup({ defaultOn: false, pairings: [pairing] });
    renderWithClient();
    await userEvent.click(await screen.findByRole("button", { name: "Trash" }));
    const box = await screen.findByRole("checkbox", { name: /also remove from my devices/i });
    expect(box).not.toBeChecked();
    await userEvent.click(screen.getByRole("button", { name: /confirm trash/i }));
    await waitFor(() => expect(api.trashAsset).toHaveBeenCalledWith(42, { keepExports: false, removeFromDevices: false }));

    vi.mocked(api.trashAsset).mockClear();
    await userEvent.click(await screen.findByRole("button", { name: "Trash" }));
    await userEvent.click(await screen.findByRole("checkbox", { name: /also remove from my devices/i }));
    await userEvent.click(screen.getByRole("button", { name: /confirm trash/i }));
    await waitFor(() => expect(api.trashAsset).toHaveBeenCalledWith(42, { keepExports: false, removeFromDevices: true }));
  });

  it("hides the box when there are no active pairings", async () => {
    setup({ defaultOn: true, pairings: [{ ...pairing, revokedAtUnix: 1700000100 }] });
    renderWithClient();
    await userEvent.click(await screen.findByRole("button", { name: "Trash" }));
    await screen.findByRole("dialog", { name: "Trash Asset" });
    await waitFor(() => expect(api.listPairings).toHaveBeenCalled());
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /confirm trash/i }));
    await waitFor(() => expect(api.trashAsset).toHaveBeenCalledWith(42, { keepExports: false }));
  });

  it("hides the box for non-admins without asking for pairings", async () => {
    setup({ isAdmin: false, defaultOn: true, pairings: [pairing] });
    renderWithClient();
    await userEvent.click(await screen.findByRole("button", { name: "Trash" }));
    await screen.findByRole("dialog", { name: "Trash Asset" });
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    expect(api.listPairings).not.toHaveBeenCalled();
  });
});

describe("AssetDetailPage frame set", () => {
  const first: AssetDetail = { ...asset, frameSet: { kind: "timelapse", frameCount: 240, foldedCount: 239 } };

  it("names the frame count before trashing the whole set", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(first);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.trashAsset).mockReset();
    vi.mocked(api.trashAsset).mockResolvedValueOnce({ ok: true });

    renderWithClient();
    await userEvent.click(await screen.findByRole("button", { name: "Trash" }));
    expect(await screen.findByRole("dialog", { name: "Trash all 240 frames?" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /confirm trash/i }));
    await waitFor(() => expect(api.trashAsset).toHaveBeenCalledWith(42, { keepExports: false }));
  });

  it("restores the whole set of a trashed first frame", async () => {
    vi.mocked(api.getAsset).mockResolvedValue({ ...first, lifecycleState: "TRASHED" });
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.restoreAsset).mockResolvedValueOnce({ ok: true });

    renderWithClient();
    await userEvent.click(await screen.findByRole("button", { name: "Restore all 240 frames" }));
    await waitFor(() => expect(api.restoreAsset).toHaveBeenCalledWith(42));
  });
});

describe("AssetDetailPage MISSING asset", () => {
  it("offers neither Trash nor Free Up Space for a MISSING asset", async () => {
    vi.mocked(api.getAsset).mockResolvedValue({ ...asset, lifecycleState: "MISSING" });
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    expect(screen.getByText("Missing on disk")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^trash$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /free up space/i })).not.toBeInTheDocument();
    // Its file is gone, so there is nothing to write inherited tags into.
    expect(screen.queryByRole("button", { name: /inherit metadata/i })).not.toBeInTheDocument();
  });
});

describe("AssetDetailPage TRASHED asset", () => {
  it("does not offer Inherit Metadata for a TRASHED asset", async () => {
    vi.mocked(api.getAsset).mockResolvedValue({ ...asset, lifecycleState: "TRASHED" });
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    // Its file was moved into .trash/: Restore first, then inherit.
    expect(screen.getByRole("button", { name: /restore asset/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /inherit metadata/i })).not.toBeInTheDocument();
  });
});

describe("AssetDetailPage inherit-metadata control", () => {
  function mockPage() {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
  }
  const plannedTags = {
    "EXIF:Make": "SONY",
    "EXIF:LensModel": "FE 24-70mm F2.8 GM",
    "XMP-dc:Identifier": "uuid-child",
    "XMP-xmpMM:DerivedFrom": "uuid-parent",
  };

  // The endpoint rewrites the file in place: the button must only ask the
  // server for a dry-run plan, show it, and write nothing until Confirm.
  it("previews the planned tags with a dry run and writes only on confirm", async () => {
    vi.mocked(api.inheritMetadata).mockReset();
    mockPage();
    vi.mocked(api.inheritMetadata)
      .mockResolvedValueOnce({ inherited: plannedTags, dryRun: true, parentId: 7, parentFileName: "master.arw" })
      .mockResolvedValueOnce({ inherited: plannedTags });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    await userEvent.click(await screen.findByRole("button", { name: /inherit metadata/i }));

    const dialog = await screen.findByRole("dialog", { name: "Inherit Metadata" });
    expect(api.inheritMetadata).toHaveBeenCalledTimes(1);
    expect(api.inheritMetadata).toHaveBeenCalledWith(42, { dryRun: true });
    expect(within(dialog).getByText("master.arw")).toBeInTheDocument();
    expect(within(dialog).getByText("EXIF:LensModel")).toBeInTheDocument();
    expect(within(dialog).getByText("FE 24-70mm F2.8 GM")).toBeInTheDocument();

    await userEvent.click(within(dialog).getByRole("button", { name: "Write Tags" }));

    await waitFor(() => expect(api.inheritMetadata).toHaveBeenCalledTimes(2));
    expect(api.inheritMetadata).toHaveBeenLastCalledWith(42);
    await waitFor(() => expect(screen.getByText("Inherited 2 tags.")).toBeInTheDocument());
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  // React reuses the page across /assets/:id changes, so the preview must
  // be scoped to the asset: one opened on 42 must not survive a navigation
  // to 43, where Write Tags would write 43 under 42's previewed plan.
  it("drops an open preview when navigating to another asset", async () => {
    vi.mocked(api.inheritMetadata).mockReset();
    vi.mocked(api.inheritMetadata).mockResolvedValueOnce({
      inherited: plannedTags,
      dryRun: true,
      parentId: 7,
      parentFileName: "master.arw",
    });
    const goTo = await renderAt42AfterVisiting43();

    await userEvent.click(await screen.findByRole("button", { name: /inherit metadata/i }));
    await screen.findByRole("dialog", { name: "Inherit Metadata" });

    await goTo("/assets/43");
    await waitFor(() => expect(screen.getByText("a43.jpg")).toBeInTheDocument());

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.inheritMetadata).toHaveBeenCalledTimes(1);
  });

  it("writes nothing when the preview is cancelled", async () => {
    vi.mocked(api.inheritMetadata).mockReset();
    mockPage();
    vi.mocked(api.inheritMetadata).mockResolvedValueOnce({ inherited: plannedTags, dryRun: true });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    await userEvent.click(await screen.findByRole("button", { name: /inherit metadata/i }));
    const dialog = await screen.findByRole("dialog", { name: "Inherit Metadata" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.inheritMetadata).toHaveBeenCalledTimes(1);
    expect(api.inheritMetadata).toHaveBeenCalledWith(42, { dryRun: true });
  });

  it("reports nothing new, without a dialog, when the dry run plans no tags", async () => {
    vi.mocked(api.inheritMetadata).mockReset();
    mockPage();
    vi.mocked(api.inheritMetadata).mockResolvedValueOnce({ inherited: {}, dryRun: true });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    await userEvent.click(await screen.findByRole("button", { name: /inherit metadata/i }));
    await waitFor(() => expect(screen.getByText("Nothing new to inherit.")).toBeInTheDocument());
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.inheritMetadata).toHaveBeenCalledTimes(1);
  });

  // The server's 409/422/503 responses carry the actual reason (no resolved
  // parent, read-only location, exiftool unavailable, ...) -- surfaced
  // as-is rather than re-derived client-side, since the eligibility rules
  // are the server's, not the SPA's, to own. The dry run runs the same
  // checks, so the refusal arrives before any confirm is offered.
  it("surfaces the server's error message from the dry run", async () => {
    vi.mocked(api.inheritMetadata).mockReset();
    mockPage();
    vi.mocked(api.inheritMetadata).mockRejectedValueOnce(
      new Error("asset has no resolved parent edge to inherit from"),
    );

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    await userEvent.click(await screen.findByRole("button", { name: /inherit metadata/i }));
    await waitFor(() =>
      expect(screen.getByText(/asset has no resolved parent edge to inherit from/i)).toBeInTheDocument(),
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("hides the control for an ARCHIVED asset", async () => {
    vi.mocked(api.getAsset).mockResolvedValue({ ...asset, lifecycleState: "ARCHIVED" });
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    expect(screen.queryByRole("button", { name: /inherit metadata/i })).not.toBeInTheDocument();
  });
});

describe("AssetDetailPage sync status", () => {
  it("surfaces exhausted badge and retry count when sync is exhausted", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.getAssetSyncStatus).mockResolvedValue({
      sync: [
        {
          remote: "immich",
          syncStatus: "PUSH_FAILED",
          retryCount: 3,
          exhausted: true,
          lastError: "connection refused",
        },
      ],
    });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    expect(screen.getByText("immich")).toBeInTheDocument();
    expect(screen.getByText("PUSH_FAILED")).toBeInTheDocument();
    expect(screen.getByText("Exhausted (max retries reached)")).toBeInTheDocument();
    expect(screen.getByText("Retries: 3")).toBeInTheDocument();
    expect(screen.getByText("Error: connection refused")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /retry/i })).toBeInTheDocument();
  });

  it("surfaces retry count without exhausted badge when retry count > 0 but not exhausted", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.getAssetSyncStatus).mockResolvedValue({
      sync: [
        {
          remote: "immich",
          syncStatus: "PUSH_FAILED",
          retryCount: 2,
          exhausted: false,
        },
      ],
    });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    expect(screen.getByText("Retries: 2")).toBeInTheDocument();
    expect(screen.queryByText("Exhausted (max retries reached)")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /retry/i })).toBeInTheDocument();
  });

  it("omits retry count when retryCount is 0", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.getAssetSyncStatus).mockResolvedValue({
      sync: [
        {
          remote: "immich",
          syncStatus: "PUSHED",
          retryCount: 0,
          exhausted: false,
        },
      ],
    });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    expect(screen.getByText("PUSHED")).toBeInTheDocument();
    expect(screen.queryByText(/retries:/i)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /retry/i })).not.toBeInTheDocument();
  });

  it("clicking retry triggers api.retrySync", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.getAssetSyncStatus).mockResolvedValue({
      sync: [
        {
          remote: "immich",
          syncStatus: "PUSH_FAILED",
          retryCount: 3,
          exhausted: true,
        },
      ],
    });
    vi.mocked(api.retrySync).mockResolvedValue({ requeued: 1 });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    const retryButton = screen.getByRole("button", { name: /retry/i });
    await userEvent.click(retryButton);

    await waitFor(() => expect(api.retrySync).toHaveBeenCalledWith(42));
  });

  it("surfaces error message when retrySync fails", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.getAssetSyncStatus).mockResolvedValue({
      sync: [
        {
          remote: "immich",
          syncStatus: "PUSH_FAILED",
          retryCount: 3,
          exhausted: true,
        },
      ],
    });
    vi.mocked(api.retrySync).mockRejectedValueOnce(new Error("server unavailable"));

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    const retryButton = screen.getByRole("button", { name: /retry/i });
    await userEvent.click(retryButton);

    await waitFor(() =>
      expect(screen.getByText(/failed to retry sync: error: server unavailable/i)).toBeInTheDocument(),
    );
  });

  it("hides retry button for an ARCHIVED asset even if sync failed", async () => {
    vi.mocked(api.getAsset).mockResolvedValue({ ...asset, lifecycleState: "ARCHIVED" });
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.getAssetSyncStatus).mockResolvedValue({
      sync: [
        {
          remote: "immich",
          syncStatus: "PUSH_FAILED",
          retryCount: 3,
          exhausted: true,
        },
      ],
    });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("proxy.jpg")).toBeInTheDocument());

    expect(screen.getByText("immich")).toBeInTheDocument();
    expect(screen.getByText("Exhausted (max retries reached)")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /retry/i })).not.toBeInTheDocument();
  });
});

describe("AssetDetailPage media preview", () => {
  // The inline preview is the thumbnail; the master is only streamed once
  // the operator opens the lightbox.
  it("previews images from the thumbnail and streams the master only in the lightbox", async () => {
    const readyAsset: AssetDetail = { ...asset, thumbState: "READY" };
    vi.mocked(api.getAsset).mockResolvedValue(readyAsset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [readyAsset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByRole("heading", { name: "proxy.jpg" })).toBeInTheDocument());

    const preview = screen.getByTestId("asset-image-preview");
    expect(within(preview).getByRole("img", { name: "proxy.jpg" })).toHaveAttribute(
      "src",
      "/api/v1/assets/42/thumbnail",
    );
    expect(document.querySelector('img[src="/api/v1/assets/42/stream"]')).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: /view full resolution/i }));

    const lightbox = screen.getByRole("dialog", { name: "proxy.jpg" });
    expect(within(lightbox).getByRole("img", { name: "proxy.jpg" })).toHaveAttribute("src", "/api/v1/assets/42/stream");

    await userEvent.click(screen.getByTestId("lightbox-close-button"));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /view full resolution/i }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("renders video player when asset has video extension", async () => {
    const videoAsset: AssetDetail = { ...asset, fileName: "video.mp4", fileExt: "mp4" };
    vi.mocked(api.getAsset).mockResolvedValue(videoAsset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [videoAsset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByText("video.mp4")).toBeInTheDocument());

    const video = screen.getByTestId("asset-video-player");
    expect(video).toBeInTheDocument();
    expect(video.querySelector("source")).toHaveAttribute("src", "/api/v1/assets/42/stream");
    expect(video.querySelector("source")).toHaveAttribute("type", "video/mp4");
  });

  it("switches stream source when proxy pair is available in lineage", async () => {
    const originalAsset: AssetDetail = { ...asset, id: 42, fileName: "clip.mov", fileExt: "mov" };
    const proxyAsset: AssetDetail = { ...asset, id: 43, fileName: "clip_proxy.mp4", fileExt: "mp4" };
    vi.mocked(api.getAsset).mockResolvedValue(originalAsset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({
      rootId: 42,
      nodes: [originalAsset, proxyAsset],
      edges: [
        {
          id: 101,
          sourceNodeId: 42,
          targetNodeId: 43,
          relationshipType: "PROXY_OF",
          confidence: 1.0,
          reviewState: "CONFIRMED",
          resolver: "test",
        },
      ],
    });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });

    renderWithClient();
    await waitFor(() => expect(screen.getByRole("heading", { name: "clip.mov" })).toBeInTheDocument());

    const originalBtn = screen.getByRole("button", { name: /original \(mov\)/i });
    const proxyBtn = screen.getByRole("button", { name: /proxy \(mp4\)/i });
    expect(originalBtn).toBeInTheDocument();
    expect(proxyBtn).toBeInTheDocument();

    // Initially original is selected
    expect(screen.getByTestId("asset-video-player").querySelector("source")).toHaveAttribute(
      "src",
      "/api/v1/assets/42/stream",
    );

    // Switch to proxy
    await userEvent.click(proxyBtn);
    expect(screen.getByTestId("asset-video-player").querySelector("source")).toHaveAttribute(
      "src",
      "/api/v1/assets/43/stream",
    );
  });
});

describe("AssetDetailPage load errors", () => {
  it("says the asset is not found only for a 404", async () => {
    vi.mocked(api.getAsset).mockRejectedValue(Object.assign(new Error("asset not found"), { status: 404 }));
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });

    renderWithClient();
    expect(await screen.findByRole("heading", { name: "Asset not found" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /retry/i })).not.toBeInTheDocument();
  });

  it("reports other failures as a load error with a retry, not as not-found", async () => {
    vi.mocked(api.getAsset).mockRejectedValueOnce(
      Object.assign(new Error("internal server error"), { status: 500 }),
    );
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });

    renderWithClient();
    expect(await screen.findByRole("heading", { name: "Couldn't load this asset" })).toBeInTheDocument();
    expect(screen.getByText("internal server error")).toBeInTheDocument();
    expect(screen.queryByText("Asset not found")).not.toBeInTheDocument();

    vi.mocked(api.getAsset).mockResolvedValue(asset);
    await userEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(await screen.findByRole("heading", { name: "proxy.jpg" })).toBeInTheDocument();
  });

  it("explains a non-numeric id instead of fetching it", async () => {
    vi.mocked(api.getAsset).mockClear();
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/assets/018f-uuid-42"]}>
          <Routes>
            <Route path="/assets/:id" element={<AssetDetailPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.getByRole("heading", { name: "Invalid asset id" })).toBeInTheDocument();
    expect(api.getAsset).not.toHaveBeenCalled();
  });

  it("falls back to depth 2 for a fractional or out-of-range ?depth", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });

    const renderAt = (path: string) =>
      render(
        <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
          <MemoryRouter initialEntries={[path]}>
            <Routes>
              <Route path="/assets/:id" element={<AssetDetailPage />} />
            </Routes>
          </MemoryRouter>
        </QueryClientProvider>,
      );

    for (const raw of ["2.5", "9", "abc"]) {
      vi.mocked(api.getAssetLineage).mockClear();
      const { unmount } = renderAt(`/assets/42?depth=${raw}`);
      await waitFor(() => expect(api.getAssetLineage).toHaveBeenCalled());
      expect(api.getAssetLineage).toHaveBeenCalledWith(42, 2);
      expect(await screen.findByLabelText("Traversal depth")).toHaveValue("2");
      unmount();
    }

    // A whole number in range is honoured.
    vi.mocked(api.getAssetLineage).mockClear();
    renderAt("/assets/42?depth=4");
    await waitFor(() => expect(api.getAssetLineage).toHaveBeenCalledWith(42, 4));
    expect(await screen.findByLabelText("Traversal depth")).toHaveValue("4");
  });

  it("shows the size human-readable, with exact bytes on hover", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });

    renderWithClient();
    const size = await screen.findByText("12.1 KB");
    expect(size).toHaveAttribute("title", `${(12345).toLocaleString()} bytes`);
  });
});

describe("AssetDetailPage similar", () => {
  it("renders similar thumbnails with distance", async () => {
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [asset], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.getSimilarAssets).mockResolvedValue({
      assets: [
        {
          id: 7,
          nodeUuid: "uuid-7",
          filePath: "/mnt/scratch/twin.jpg",
          fileName: "twin.jpg",
          thumbState: "PENDING",
          distance: 3,
        },
      ],
    });

    renderWithClient();

    const link = await screen.findByRole("link", { name: /twin\.jpg/i });
    expect(link).toHaveAttribute("href", "/assets/7");
    expect(screen.getByText("distance 3")).toBeInTheDocument();
  });
});

describe("AssetDetailPage processing failures", () => {
  const counts = {
    transcription: 0, ocr: 1, smartSearch: 0, faces: 0, summaries: 0, thumbnails: 0, hashBackfill: 0, rehash: 0,
  };
  const admin = { kind: "user", authenticated: true, isAdmin: true } as const;

  function arrange(me: { kind: "user"; authenticated: boolean; isAdmin: boolean }) {
    vi.mocked(api.me).mockResolvedValue(me);
    vi.mocked(api.getAsset).mockResolvedValue(asset);
    vi.mocked(api.getAssetLineage).mockResolvedValue({ rootId: 42, nodes: [], edges: [] });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [prunableLocation] });
    vi.mocked(api.listProcessingFailures).mockClear();
  }

  it("lists this asset's failed steps and retries one", async () => {
    arrange(admin);
    vi.mocked(api.listProcessingFailures).mockResolvedValue({
      items: [{ worker: "ocr", assetId: 42, path: asset.filePath, error: "engine said no", attempts: 3, lastAttemptAt: null }],
      total: 1,
      counts,
    });
    vi.mocked(api.retryProcessing).mockResolvedValue({ requeued: 1 });
    const user = userEvent.setup();
    renderWithClient();

    expect(await screen.findByText("engine said no")).toBeInTheDocument();
    expect(api.listProcessingFailures).toHaveBeenCalledWith({ assetId: 42 });
    await user.click(screen.getByRole("button", { name: "Retry OCR" }));
    await waitFor(() => expect(api.retryProcessing).toHaveBeenCalledWith({ worker: "ocr", assetId: 42 }));
  });

  it("keeps the confirmation when the retried step leaves the list", async () => {
    arrange(admin);
    vi.mocked(api.listProcessingFailures)
      .mockResolvedValueOnce({
        items: [{ worker: "thumbnails", assetId: 42, path: asset.filePath, error: "FAILED", attempts: 3, lastAttemptAt: null }],
        total: 1,
        counts,
      })
      .mockResolvedValue({ items: [], total: 0, counts });
    vi.mocked(api.retryProcessing).mockResolvedValue({ requeued: 1 });
    const user = userEvent.setup();
    renderWithClient();

    await user.click(await screen.findByRole("button", { name: "Retry Thumbnails" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Retry Thumbnails" })).not.toBeInTheDocument());
    expect(screen.getByText("Re-queued 1 item.")).toBeInTheDocument();
  });

  it("renders nothing without failures", async () => {
    arrange(admin);
    vi.mocked(api.listProcessingFailures).mockResolvedValue({ items: [], total: 0, counts });
    renderWithClient();

    await screen.findByRole("heading", { name: "proxy.jpg" });
    await waitFor(() => expect(api.listProcessingFailures).toHaveBeenCalled());
    expect(screen.queryByText("Failed processing steps")).not.toBeInTheDocument();
  });

  it("renders nothing and requests nothing for a non-admin", async () => {
    arrange({ ...admin, isAdmin: false });
    renderWithClient();

    await screen.findByRole("heading", { name: "proxy.jpg" });
    await waitFor(() => expect(api.me).toHaveBeenCalled());
    await act(async () => {});
    expect(api.listProcessingFailures).not.toHaveBeenCalled();
    expect(screen.queryByText("Failed processing steps")).not.toBeInTheDocument();
  });
});

describe("AssetDetailPage camera fields", () => {
  it("renders camera make alongside camera model", async () => {
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    vi.mocked(api.getAsset).mockResolvedValueOnce({
      ...asset,
      cameraMake: "DJI",
      cameraModel: "NEO2",
    });
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({
      rootId: asset.id,
      nodes: [],
      edges: [],
    });
    vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [prunableLocation] });

    renderWithClient();
    await screen.findByRole("heading", { name: "proxy.jpg" });
    expect(screen.getByText("Camera make")).toBeInTheDocument();
    expect(screen.getByText("DJI")).toBeInTheDocument();
    expect(screen.getByText("Camera model")).toBeInTheDocument();
    expect(screen.getByText("NEO2")).toBeInTheDocument();
  });
});

describe("AssetDetailPage companion files", () => {
  it("lists paired .srt, .lrf and .aac companions under Companion files with links and sizes", async () => {
    const mp4Asset = {
      ...asset,
      id: 42,
      fileName: "DJI_0001.MP4",
      fileExt: "mp4",
      mimeType: "video/mp4",
    };
    const srtCompanion = {
      ...asset,
      id: 43,
      nodeUuid: "uuid-43",
      fileName: "DJI_0001.SRT",
      fileExt: "srt",
      mimeType: "application/x-subrip",
      sizeBytes: 2048,
    };
    const lrfCompanion = {
      ...asset,
      id: 44,
      nodeUuid: "uuid-44",
      fileName: "DJI_0001.LRF",
      fileExt: "lrf",
      mimeType: "video/mp4",
      sizeBytes: 1048576,
    };
    const aacCompanion = {
      ...asset,
      id: 45,
      nodeUuid: "uuid-45",
      fileName: "DJI_0001.AAC",
      fileExt: ".AAC",
      mimeType: "audio/aac",
      sizeBytes: 4096,
    };
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    vi.mocked(api.getAsset).mockResolvedValueOnce(mp4Asset);
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({
      rootId: 42,
      nodes: [mp4Asset, srtCompanion, lrfCompanion, aacCompanion],
      edges: [
        {
          id: 1,
          sourceNodeId: 42,
          targetNodeId: 43,
          relationshipType: "PROXY_OF",
          confidence: 0.9,
          reviewState: "AUTO_ACCEPTED",
          resolver: "filename_stem",
        },
        {
          id: 2,
          sourceNodeId: 42,
          targetNodeId: 44,
          relationshipType: "PROXY_OF",
          confidence: 0.95,
          reviewState: "AUTO_ACCEPTED",
          resolver: "filename_stem",
        },
        {
          id: 3,
          sourceNodeId: 42,
          targetNodeId: 45,
          relationshipType: "DERIVED_FROM",
          confidence: 0.95,
          reviewState: "AUTO_ACCEPTED",
          resolver: "filename_stem",
        },
      ],
    });
    vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [prunableLocation] });

    renderWithClient();
    await screen.findByRole("heading", { name: "DJI_0001.MP4" });

    const section = screen.getByRole("region", { name: "Companion files" });
    expect(section).toBeInTheDocument();

    const srtLink = screen.getByRole("link", { name: "DJI_0001.SRT" });
    expect(srtLink).toHaveAttribute("href", "/assets/43");
    expect(section).toHaveTextContent("2 KB");

    const lrfLink = screen.getByRole("link", { name: "DJI_0001.LRF" });
    expect(lrfLink).toHaveAttribute("href", "/assets/44");
    expect(section).toHaveTextContent("1 MB");

    const aacLink = within(section).getByRole("link", { name: "DJI_0001.AAC" });
    expect(aacLink).toHaveAttribute("href", "/assets/45");
    expect(section).toHaveTextContent("4 KB");
  });

  it("renders no Companion files section when the video has no paired companions", async () => {
    const mp4Asset = {
      ...asset,
      id: 42,
      fileName: "DJI_0002.MP4",
      fileExt: "mp4",
      mimeType: "video/mp4",
    };
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    vi.mocked(api.getAsset).mockResolvedValueOnce(mp4Asset);
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({
      rootId: 42,
      nodes: [mp4Asset],
      edges: [],
    });
    vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [prunableLocation] });

    renderWithClient();
    await screen.findByRole("heading", { name: "DJI_0002.MP4" });
    expect(screen.queryByRole("region", { name: "Companion files" })).not.toBeInTheDocument();
  });

  it("excludes rejected PROXY_OF edges and non-companion proxy targets", async () => {
    const mp4Asset = {
      ...asset,
      id: 42,
      fileName: "DJI_0003.MP4",
      fileExt: "mp4",
      mimeType: "video/mp4",
    };
    const rejectedSrt = {
      ...asset,
      id: 45,
      nodeUuid: "uuid-45",
      fileName: "DJI_0003.SRT",
      fileExt: "srt",
      sizeBytes: 512,
    };
    const proxyMp4 = {
      ...asset,
      id: 46,
      nodeUuid: "uuid-46",
      fileName: "DJI_0003_proxy.mp4",
      fileExt: "mp4",
      sizeBytes: 4096,
    };
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    vi.mocked(api.getAsset).mockResolvedValueOnce(mp4Asset);
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({
      rootId: 42,
      nodes: [mp4Asset, rejectedSrt, proxyMp4],
      edges: [
        {
          id: 3,
          sourceNodeId: 42,
          targetNodeId: 45,
          relationshipType: "PROXY_OF",
          confidence: 0.9,
          reviewState: "REJECTED",
          resolver: "filename_stem",
        },
        {
          id: 4,
          sourceNodeId: 42,
          targetNodeId: 46,
          relationshipType: "PROXY_OF",
          confidence: 0.9,
          reviewState: "AUTO_ACCEPTED",
          resolver: "filename_stem",
        },
      ],
    });
    vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [prunableLocation] });

    renderWithClient();
    await screen.findByRole("heading", { name: "DJI_0003.MP4" });
    expect(screen.queryByRole("region", { name: "Companion files" })).not.toBeInTheDocument();
  });

  it("lists .xmp companions linked via PROJECT_SIDECAR and excludes project files", async () => {
    const rawAsset = {
      ...asset,
      id: 42,
      fileName: "DSC01101.ARW",
      fileExt: "arw",
      mimeType: "image/x-sony-arw",
    };
    const xmpCompanion = {
      ...asset,
      id: 47,
      nodeUuid: "uuid-47",
      fileName: "DSC01101.xmp",
      fileExt: "xmp",
      mimeType: "application/rdf+xml",
      sizeBytes: 3072,
    };
    const edlProject = {
      ...asset,
      id: 48,
      nodeUuid: "uuid-48",
      fileName: "selects.edl",
      fileExt: "edl",
      sizeBytes: 1024,
    };
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    vi.mocked(api.getAsset).mockResolvedValueOnce(rawAsset);
    vi.mocked(api.getAssetLineage).mockResolvedValueOnce({
      rootId: 42,
      nodes: [rawAsset, xmpCompanion, edlProject],
      edges: [
        {
          id: 5,
          sourceNodeId: 42,
          targetNodeId: 47,
          relationshipType: "PROJECT_SIDECAR",
          confidence: 1.0,
          reviewState: "CONFIRMED",
          resolver: "project_sidecar",
        },
        {
          id: 6,
          sourceNodeId: 42,
          targetNodeId: 48,
          relationshipType: "PROJECT_SIDECAR",
          confidence: 1.0,
          reviewState: "CONFIRMED",
          resolver: "project_sidecar",
        },
      ],
    });
    vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [prunableLocation] });

    renderWithClient();
    await screen.findByRole("heading", { name: "DSC01101.ARW" });

    const section = screen.getByRole("region", { name: "Companion files" });
    expect(section).toBeInTheDocument();

    const xmpLink = screen.getByRole("link", { name: "DSC01101.xmp" });
    expect(xmpLink).toHaveAttribute("href", "/assets/47");
    expect(section).toHaveTextContent("3 KB");
    expect(within(section).queryByText("selects.edl")).not.toBeInTheDocument();
  });
});

// 51 assets, ids 101..151, so the list has two pages of 50 and 1.
const LIST = Array.from({ length: 51 }, (_, i) => ({ ...asset, id: 101 + i, fileName: `clip${101 + i}.mp4`, fileExt: "mp4", thumbState: "READY" as const }));

function LocationProbe() {
  const location = useLocation();
  const type = useNavigationType();
  return <output data-testid="location">{`${type} ${location.pathname}`}</output>;
}

function renderStepping(id: number, pos: number | undefined, listed = LIST) {
  vi.mocked(api.listAssets).mockImplementation(async ({ limit = 50, offset = 0 } = {}) => ({
    assets: listed.slice(offset, offset + limit),
    total: listed.length,
  }));
  vi.mocked(api.getAsset).mockImplementation(async (wanted) => LIST.find((a) => a.id === wanted)!);
  vi.mocked(api.putAssetField).mockReset().mockResolvedValue({ field: "rating", effective: null, sources: [] });
  const ctx =
    pos === undefined ? "" : `?ctx=${encodeURIComponent(encodeListContext({ search: "mediaType=video", params: { mediaType: "video" }, pos }))}`;
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[`/assets/${id}${ctx}`]}>
        <LocationProbe />
        <Routes>
          <Route path="/assets/:id" element={<AssetDetailPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const nextButton = () => screen.getByRole("button", { name: "Next →" });
const previousButton = () => screen.getByRole("button", { name: "← Previous" });
const heading = (name: string) => screen.findByRole("heading", { level: 1, name });

describe("AssetDetailPage stepping through the list", () => {
  it("disables Previous at the start, and → replaces the entry with the second asset", async () => {
    // Set by property only for the prefetch; rendered images use attributes.
    const imageSrc = vi.spyOn(window.HTMLImageElement.prototype, "src", "set");
    renderStepping(101, 0);
    await heading("clip101.mp4");
    expect(await screen.findByText("1 of 51")).toBeVisible();
    expect(previousButton()).toBeDisabled();
    // With nowhere to go, the arrow is left to the browser.
    expect(fireEvent.keyDown(window, { key: "ArrowLeft" })).toBe(true);
    expect(api.listAssets).toHaveBeenCalledWith({ mediaType: "video", limit: 50, offset: 0 });
    // The next asset's detail data is read ahead.
    await waitFor(() => expect(api.getAsset).toHaveBeenCalledWith(102));
    expect(imageSrc).toHaveBeenCalledWith("/api/v1/assets/102/thumbnail");
    imageSrc.mockRestore();

    await userEvent.keyboard("{ArrowRight}");

    await heading("clip102.mp4");
    expect(screen.getByTestId("location")).toHaveTextContent("REPLACE /assets/102");
    expect(screen.getByText("2 of 51")).toBeVisible();

    await userEvent.keyboard("{ArrowLeft}");
    await heading("clip101.mp4");
  });

  it("continues onto the next page from a page's last row, and stops at the list's end", async () => {
    renderStepping(150, 49);
    await heading("clip150.mp4");
    await waitFor(() => expect(nextButton()).toBeEnabled());
    expect(api.listAssets).toHaveBeenCalledWith({ mediaType: "video", limit: 50, offset: 50 });

    await userEvent.keyboard("{ArrowRight}");

    await heading("clip151.mp4");
    expect(await screen.findByText("51 of 51")).toBeVisible();
    expect(nextButton()).toBeDisabled();
    expect(screen.getByRole("link", { name: "Back to list" })).toHaveAttribute("href", "/assets?mediaType=video&page=2");
    // Back across the boundary.
    await waitFor(() => expect(previousButton()).toBeEnabled());
    await userEvent.click(previousButton());
    await heading("clip150.mp4");
    expect(screen.getByRole("link", { name: "Back to list" })).toHaveAttribute("href", "/assets?mediaType=video&page=1");
  });

  it("finds the asset by id when the list has shifted", async () => {
    renderStepping(103, 1);
    expect(await screen.findByText("3 of 51")).toBeVisible();
    await userEvent.click(nextButton());
    await heading("clip104.mp4");
  });

  it("steps to the asset that took its place when the current one left the list", async () => {
    renderStepping(102, 1, LIST.filter((a) => a.id !== 102));
    await heading("clip102.mp4");
    await waitFor(() => expect(nextButton()).toBeEnabled());
    await userEvent.click(nextButton());
    await heading("clip103.mp4");
    expect(screen.getByText("2 of 50")).toBeVisible();
  });

  it("finds an asset that has moved onto the next page", async () => {
    // Saved at position 48; it is now at 50.
    renderStepping(151, 48);
    expect(await screen.findByText("51 of 51")).toBeVisible();
    expect(screen.getByRole("link", { name: "Back to list" })).toHaveAttribute("href", "/assets?mediaType=video&page=2");
    await userEvent.click(previousButton());
    await heading("clip150.mp4");
  });

  it("uses where the asset was last seen once it leaves the list", async () => {
    // Saved at position 1, found at 2, then filtered out by the rating.
    let listed = LIST;
    renderStepping(103, 1);
    vi.mocked(api.listAssets).mockImplementation(async ({ limit = 50, offset = 0 } = {}) => ({
      assets: listed.slice(offset, offset + limit),
      total: listed.length,
    }));
    await screen.findByText("3 of 51");
    listed = LIST.filter((a) => a.id !== 103);

    await userEvent.keyboard("1");
    expect(await screen.findByText("3 of 50")).toBeVisible();
    await userEvent.click(nextButton());
    await heading("clip104.mp4");
  });

  it("links back to the list's last page when the asset at its end leaves it", async () => {
    renderStepping(151, 50, LIST.slice(0, 50));
    expect(await screen.findByText("50 of 50")).toBeVisible();
    expect(screen.getByRole("link", { name: "Back to list" })).toHaveAttribute("href", "/assets?mediaType=video&page=1");
  });

  it("removes the previous asset's player when stepping", async () => {
    const { container } = renderStepping(101, 0);
    await heading("clip101.mp4");
    const player = await waitFor(() => {
      const video = container.querySelector("video");
      expect(video).not.toBeNull();
      return video!;
    });
    await waitFor(() => expect(nextButton()).toBeEnabled());
    await userEvent.click(nextButton());
    await heading("clip102.mp4");
    expect(player).not.toBeInTheDocument();
  });

  it("shows no stepping controls and ignores the keys without a context", async () => {
    renderStepping(101, undefined);
    await heading("clip101.mp4");
    expect(screen.queryByRole("navigation", { name: "List navigation" })).not.toBeInTheDocument();
    await userEvent.keyboard("{ArrowRight}4");
    expect(screen.getByTestId("location")).toHaveTextContent("/assets/101");
    expect(api.putAssetField).not.toHaveBeenCalled();
  });

  it("leaves the keys to a tag input being typed in", async () => {
    renderStepping(101, 0);
    await heading("clip101.mp4");
    await waitFor(() => expect(nextButton()).toBeEnabled());

    await userEvent.type(await screen.findByRole("textbox", { name: "Add tag" }), "a{ArrowRight}4");

    expect(screen.getByTestId("location")).toHaveTextContent("/assets/101");
    expect(api.putAssetField).not.toHaveBeenCalled();
  });

  it("sets the rating with a number key and says so", async () => {
    renderStepping(101, 0);
    await heading("clip101.mp4");
    await screen.findByText("1 of 51");

    await userEvent.keyboard("4");

    expect(api.putAssetField).toHaveBeenCalledWith(101, "rating", "4");
    expect(await screen.findByText("Rated 4 of 5 stars: clip101.mp4")).toBeVisible();
    await userEvent.keyboard("{Control>}5{/Control}6");
    expect(api.putAssetField).toHaveBeenCalledTimes(1);
  });

  it("wraps the stepper and page body in one root element so grid layout keeps them together", async () => {
    const { container } = renderStepping(101, 0);
    const nav = await screen.findByRole("navigation", { name: "List navigation" });
    const loading = screen.getByText("Loading…");
    expect(container.children).toHaveLength(2);
    expect(nav.parentElement).not.toBe(container);
    expect(nav.parentElement).toBe(loading.parentElement);
    await heading("clip101.mp4");
  });
});
