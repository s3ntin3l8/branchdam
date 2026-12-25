import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import type { CompanionPairingListItem } from "../api/types";
import { asset, prunableLocation, renderAt42AfterVisiting43, renderWithClient } from "../test/AssetDetailPage.testUtils";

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
    ownerDisabled: false,
    clientOutdated: false,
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
