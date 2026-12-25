import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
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
    "XMP-xmpMM:DerivedFromDocumentID": "uuid-parent",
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
