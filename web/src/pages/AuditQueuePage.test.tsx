import { describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import AuditQueuePage from "./AuditQueuePage";
import { api } from "../api/client";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn().mockResolvedValue({ kind: "user", name: "admin" }),
    listAuditQueue: vi.fn(),
    confirmEdge: vi.fn(),
    rejectEdge: vi.fn(),
    createEdge: vi.fn(),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
  },
}));

function renderWithClient(
  ui: React.ReactElement,
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  const router = createMemoryRouter(
    [{ path: "/", element: ui }],
    { initialEntries: ["/"] },
  );
  return render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

describe("AuditQueuePage", () => {
  it("shows an empty state when there is nothing to review", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({ entries: [], total: 0 });
    renderWithClient(<AuditQueuePage />);

    expect(await screen.findByText(/nothing needs review/i)).toBeInTheDocument();
  });

  it("renders queue entries with side-by-side nodes and flags a missing parent", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 1,
          sourceNodeId: 10,
          targetNodeId: 20,
          relationshipType: "PROXY_OF",
          confidence: 0.6,
          tier: 3,
          resolver: "filename_stem",
          evidenceJson: "{}",
          parentAlive: false,
          parentMissing: true,
          sourceNode: {
            id: 10,
            nodeUuid: "uuid-10",
            fileName: "RAW_001.ARW",
            filePath: "/storage/RAW_001.ARW",
            thumbState: "READY",
          },
          targetNode: {
            id: 20,
            nodeUuid: "uuid-20",
            fileName: "EXPORT_001.JPG",
            filePath: "/storage/EXPORT_001.JPG",
            thumbState: "READY",
          },
          captureDeltaSeconds: 5,
          phashDistance: 2,
        },
      ],
      total: 1,
    });
    renderWithClient(<AuditQueuePage />);

    expect(await screen.findByText("PROXY_OF")).toBeInTheDocument();
    expect(screen.getByText(/parent missing/i)).toBeInTheDocument();
    expect(screen.getByText("RAW_001.ARW")).toBeInTheDocument();
    expect(screen.getByText("EXPORT_001.JPG")).toBeInTheDocument();
    expect(screen.getByText("5s")).toBeInTheDocument();
    expect(screen.getByText("2 bits")).toBeInTheDocument();
  });

  it("marks an assistant-reviewed edge and can filter the queue to them", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 3,
          sourceNodeId: 10,
          targetNodeId: 20,
          relationshipType: "DERIVED_FROM",
          confidence: 0.9,
          tier: 2,
          resolver: "xmp_original_document_id",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          reviewSource: "assistant",
          sourceNode: { id: 10, nodeUuid: "uuid-10", fileName: "A.NEF", filePath: "/a", thumbState: "READY" },
          targetNode: { id: 20, nodeUuid: "uuid-20", fileName: "A.JPG", filePath: "/b", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    const user = userEvent.setup();
    renderWithClient(<AuditQueuePage />);

    expect(await screen.findByText("AI")).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Reviewed by"), "assistant");
    await waitFor(() => {
      expect(api.listAuditQueue).toHaveBeenCalledWith(expect.objectContaining({ reviewSource: "assistant" }));
    });
  });

  it("labels a CLIP lineage proposal as visually similar and shows its evidence", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 4,
          sourceNodeId: 11,
          targetNodeId: 21,
          relationshipType: "DERIVED_FROM",
          confidence: 0.69,
          tier: 3,
          resolver: "clip_similarity",
          evidenceJson: JSON.stringify({ clip_similarity: { score: 0.96, frameMs: 4000, cand_frameMs: 9000 } }),
          parentAlive: true,
          parentMissing: false,
          sourceNode: { id: 11, nodeUuid: "uuid-11", fileName: "A001.MXF", filePath: "/a", thumbState: "READY" },
          targetNode: { id: 21, nodeUuid: "uuid-21", fileName: "final.mp4", filePath: "/b", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    renderWithClient(<AuditQueuePage />);

    expect(await screen.findByText("visually similar")).toBeInTheDocument();
    expect(screen.getByText("Visually similar (CLIP)")).toBeInTheDocument();
    expect(screen.getByText(/Frame \(candidate\)/)).toBeInTheDocument();
  });

  it("renders nested per-resolver evidence as labelled groups, never [object Object]", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 7,
          sourceNodeId: 10,
          targetNodeId: 20,
          relationshipType: "DERIVED_FROM",
          confidence: 0.85,
          tier: 2,
          resolver: "filename_stem",
          evidenceJson: JSON.stringify({
            filename_stem: {
              filename_stem: "dsc01301",
              same_capture_day: true,
              same_camera_model: "ILCE-7M4",
              same_directory: true,
            },
            heuristic_spatial_temporal: {
              camera_serial: "SN123",
              capture_delta_seconds: 3.456,
              hamming_distance: 4,
              extra: { nested: { deep: true } },
            },
          }),
          parentAlive: true,
          parentMissing: false,
          sourceNode: { id: 10, nodeUuid: "uuid-10", fileName: "DSC01301.ARW", filePath: "/s/DSC01301.ARW", thumbState: "READY" },
          targetNode: { id: 20, nodeUuid: "uuid-20", fileName: "DSC01301.JPG", filePath: "/s/DSC01301.JPG", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    const { container } = renderWithClient(<AuditQueuePage />);

    const evidence = await screen.findByRole("group", { name: /^evidence/i });
    expect(container.textContent).not.toContain("[object Object]");
    // The panel must not be a landmark (one per audit row); scoped to the
    // evidence panel because other parts of the page legitimately render regions.
    expect(screen.queryByRole("region", { name: /evidence/i })).not.toBeInTheDocument();

    const stemGroup = within(evidence).getByRole("group", { name: "Filename stem" });
    expect(within(stemGroup).getByText("Same capture day:")).toBeInTheDocument();
    expect(within(stemGroup).getByText("yes (ILCE-7M4)")).toBeInTheDocument();
    expect(within(stemGroup).getByText("dsc01301")).toBeInTheDocument();

    const heuristicGroup = within(evidence).getByRole("group", { name: "Spatial-temporal heuristic" });
    expect(within(heuristicGroup).getByText("3.5s")).toBeInTheDocument();
    expect(within(heuristicGroup).getByText("4 bits")).toBeInTheDocument();
    expect(within(heuristicGroup).getByText('{"nested":{"deep":true}}')).toBeInTheDocument();
  });

  it("groups flat rows under 'Other signals' when mixed with resolver groups", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 9, sourceNodeId: 1, targetNodeId: 2, relationshipType: "DERIVED_FROM",
          confidence: 0.5, tier: 2, resolver: "filename_stem",
          evidenceJson: JSON.stringify({ reason: "manual", filename_stem: { same_directory: true } }),
          parentAlive: true, parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "uuid-1", fileName: "a", filePath: "/a", thumbState: "READY" },
          targetNode: { id: 2, nodeUuid: "uuid-2", fileName: "b", filePath: "/b", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    renderWithClient(<AuditQueuePage />);

    const evidence = await screen.findByRole("group", { name: /^evidence/i });
    const other = within(evidence).getByRole("group", { name: "Other signals" });
    expect(within(other).getByText("manual")).toBeInTheDocument();
    const stem = within(evidence).getByRole("group", { name: "Filename stem" });
    expect(within(stem).getByText("Same directory:")).toBeInTheDocument();
  });

  it("falls back to the raw evidence string when it is not valid JSON", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 8, sourceNodeId: 1, targetNodeId: 2, relationshipType: "DERIVED_FROM",
          confidence: 0.5, tier: 3, resolver: "agent", evidenceJson: "not-json{",
          parentAlive: true, parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "uuid-1", fileName: "a", filePath: "/a", thumbState: "READY" },
          targetNode: { id: 2, nodeUuid: "uuid-2", fileName: "b", filePath: "/b", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    renderWithClient(<AuditQueuePage />);

    expect(await screen.findByText("Evidence: not-json{")).toBeInTheDocument();
  });

  it("calls confirmEdge when Confirm is clicked", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 42,
          sourceNodeId: 1,
          targetNodeId: 2,
          relationshipType: "DERIVED_FROM",
          confidence: 0.75,
          tier: 2,
          resolver: "filename_stem",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "uuid-1", fileName: "src.arw", filePath: "/src.arw", thumbState: "READY" },
          targetNode: { id: 2, nodeUuid: "uuid-2", fileName: "tgt.jpg", filePath: "/tgt.jpg", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    vi.mocked(api.confirmEdge).mockResolvedValue({ ok: true });

    renderWithClient(<AuditQueuePage />);
    const button = await screen.findByRole("button", { name: /confirm/i });
    await userEvent.click(button);

    await waitFor(() => expect(api.confirmEdge).toHaveBeenCalledWith(42));
  });

  it("opens manual link modal and submits createEdge", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({ entries: [], total: 0 });
    vi.mocked(api.createEdge).mockResolvedValue({
      id: 99,
      sourceNodeId: 100,
      targetNodeId: 200,
      relationshipType: "DERIVED_FROM",
      confidence: 1.0,
      reviewState: "CONFIRMED",
      resolver: "manual",
    });

    renderWithClient(<AuditQueuePage />);
    const manualBtn = await screen.findByRole("button", { name: /\+ manual link edge/i });
    await userEvent.click(manualBtn);

    expect(screen.getByText("Manual Link Edge")).toBeInTheDocument();

    const inputs = screen.getAllByRole("spinbutton");
    await userEvent.type(inputs[0], "100");
    await userEvent.type(inputs[1], "200");

    const submitBtn = screen.getByRole("button", { name: /create link/i });
    await userEvent.click(submitBtn);

    await waitFor(() =>
      expect(api.createEdge).toHaveBeenCalledWith({
        sourceNodeId: 100,
        targetNodeId: 200,
        relationshipType: "DERIVED_FROM",
      })
    );
  });

  it("shows the FRAME_OF direction hint in the manual link modal", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({ entries: [], total: 0 });

    renderWithClient(<AuditQueuePage />);
    await userEvent.click(await screen.findByRole("button", { name: /\+ manual link edge/i }));

    const select = screen.getByLabelText("Relationship Type");
    expect(screen.queryByText(/set's first frame/i)).not.toBeInTheDocument();

    await userEvent.selectOptions(select, "FRAME_OF");
    expect(select).toHaveAccessibleDescription(/source must be the set's first frame/i);
  });

  it("surfaces error message when confirmEdge fails", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 42,
          sourceNodeId: 1,
          targetNodeId: 2,
          relationshipType: "DERIVED_FROM",
          confidence: 0.75,
          tier: 2,
          resolver: "filename_stem",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "uuid-1", fileName: "s.arw", filePath: "/s.arw", thumbState: "READY" },
          targetNode: { id: 2, nodeUuid: "uuid-2", fileName: "t.jpg", filePath: "/t.jpg", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    vi.mocked(api.confirmEdge).mockRejectedValue(new Error("Database write failure"));

    renderWithClient(<AuditQueuePage />);
    const button = await screen.findByRole("button", { name: /confirm/i });
    await userEvent.click(button);

    expect(await screen.findByText(/Failed to confirm edge: Error: Database write failure/i)).toBeInTheDocument();
  });

  it("surfaces error message when rejectEdge fails", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 43,
          sourceNodeId: 1,
          targetNodeId: 3,
          relationshipType: "DERIVED_FROM",
          confidence: 0.75,
          tier: 2,
          resolver: "filename_stem",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "uuid-1", fileName: "s.arw", filePath: "/s.arw", thumbState: "READY" },
          targetNode: { id: 3, nodeUuid: "uuid-3", fileName: "t.jpg", filePath: "/t.jpg", thumbState: "READY" },
        },
      ],
      total: 1,
    });
    vi.mocked(api.rejectEdge).mockRejectedValue(new Error("Network disconnect"));

    renderWithClient(<AuditQueuePage />);
    const button = await screen.findByRole("button", { name: /^reject$/i });
    await userEvent.click(button);
    // Reject is gated behind a confirm step; the failure shows in that dialog.
    await userEvent.click(await screen.findByRole("button", { name: "Reject Edge" }));

    expect(await screen.findByText(/Failed to reject edge: Error: Network disconnect/i)).toBeInTheDocument();
  });

  it("uses keyset pagination: first page beforeId=0", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 100, sourceNodeId: 1, targetNodeId: 2, relationshipType: "DERIVED_FROM",
          confidence: 0.9, tier: 2, resolver: "x", evidenceJson: "{}",
          parentAlive: true, parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "u-1", fileName: "s.arw", filePath: "/s.arw", thumbState: "READY" },
          targetNode: { id: 2, nodeUuid: "u-2", fileName: "t.jpg", filePath: "/t.jpg", thumbState: "READY" },
        },
        {
          id: 101, sourceNodeId: 3, targetNodeId: 4, relationshipType: "DERIVED_FROM",
          confidence: 0.85, tier: 2, resolver: "x", evidenceJson: "{}",
          parentAlive: true, parentMissing: false,
          sourceNode: { id: 3, nodeUuid: "u-3", fileName: "s2.arw", filePath: "/s2.arw", thumbState: "READY" },
          targetNode: { id: 4, nodeUuid: "u-4", fileName: "t2.jpg", filePath: "/t2.jpg", thumbState: "READY" },
        },
      ],
      total: 5, // more than the page size, so Next is enabled
    });

    renderWithClient(<AuditQueuePage />);
    await screen.findByText("s.arw"); // wait for first page to render

    // First page: no cursor, beforeId=0.
    expect(api.listAuditQueue).toHaveBeenLastCalledWith(
      expect.objectContaining({ limit: 50, beforeId: 0 }),
    );
  });

  it("Next button is disabled when entries.length < PAGE_SIZE (last page)", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 200, sourceNodeId: 1, targetNodeId: 2, relationshipType: "DERIVED_FROM",
          confidence: 0.9, tier: 2, resolver: "x", evidenceJson: "{}",
          parentAlive: true, parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "u-1", fileName: "s.arw", filePath: "/s.arw", thumbState: "READY" },
          targetNode: { id: 2, nodeUuid: "u-2", fileName: "t.jpg", filePath: "/t.jpg", thumbState: "READY" },
        },
      ],
      total: 1,
    });

    renderWithClient(<AuditQueuePage />);
    const nextBtn = await screen.findByRole("button", { name: "Next page" });
    expect(nextBtn).toBeDisabled();
  });

  it("renders pagination buttons with aria-label attributes", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 200, sourceNodeId: 1, targetNodeId: 2, relationshipType: "DERIVED_FROM",
          confidence: 0.9, tier: 2, resolver: "x", evidenceJson: "{}",
          parentAlive: true, parentMissing: false,
          sourceNode: { id: 1, nodeUuid: "u-1", fileName: "s.arw", filePath: "/s.arw", thumbState: "READY" },
          targetNode: { id: 2, nodeUuid: "u-2", fileName: "t.jpg", filePath: "/t.jpg", thumbState: "READY" },
        },
      ],
      total: 1,
    });

    renderWithClient(<AuditQueuePage />);
    expect(await screen.findByRole("button", { name: "First page" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeInTheDocument();
  });

  it("restores focus to trigger button after closing manual link modal", async () => {
    const user = userEvent.setup();
    vi.mocked(api.listAuditQueue).mockResolvedValue({ entries: [], total: 0 });

    renderWithClient(<AuditQueuePage />);
    const openBtn = await screen.findByRole("button", { name: "+ Manual Link Edge" });
    openBtn.focus();
    expect(document.activeElement).toBe(openBtn);

    await user.click(openBtn);
    expect(await screen.findByRole("dialog")).toBeInTheDocument();

    const cancelBtn = screen.getByRole("button", { name: "Cancel" });
    await user.click(cancelBtn);

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(document.activeElement).toBe(openBtn);
    });
  });

  it("opens node picker for target node, selects an asset, and submits createEdge", async () => {
    const user = userEvent.setup();
    vi.mocked(api.listAuditQueue).mockResolvedValue({ entries: [], total: 0 });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        {
          id: 55,
          nodeUuid: "uuid-target-55",
          filePath: "/exports/final_render.jpg",
          fileName: "final_render.jpg",
          fileExt: ".jpg",
          sizeBytes: 4000000,
          indexingStatus: "INDEXED_FULL",
          graphStatus: "UNLINKED",
          lifecycleState: "ACTIVE",
          storageLocationId: 1,
          cameraModel: "Sony A7IV",
          thumbState: "READY",
          orphanedCompanion: false,
        },
      ],
      total: 1,
    });
    vi.mocked(api.createEdge).mockResolvedValue({
      id: 101,
      sourceNodeId: 42,
      targetNodeId: 55,
      relationshipType: "FINAL_EXPORT",
      confidence: 1.0,
      reviewState: "CONFIRMED",
      resolver: "manual",
    });

    renderWithClient(<AuditQueuePage />);
    const manualBtn = await screen.findByRole("button", { name: /\+ manual link edge/i });
    await user.click(manualBtn);

    const inputs = screen.getAllByRole("spinbutton");
    await user.type(inputs[0], "42");

    // Click "Pick Node" for target node
    const pickTargetBtn = screen.getByRole("button", { name: "Select Target Asset" });
    await user.click(pickTargetBtn);

    // NodePickerModal opens
    expect(await screen.findByRole("dialog", { name: "Select Child (Target) Node" })).toBeInTheDocument();
    expect(screen.getByText("final_render.jpg")).toBeInTheDocument();

    // Select the asset
    const assetCard = screen.getByText("final_render.jpg");
    await user.click(assetCard);

    // NodePickerModal closes and target input is populated
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Select Child (Target) Node" })).not.toBeInTheDocument();
    });
    expect(inputs[1]).toHaveValue(55);

    // Select relationship type and submit
    const relSelect = screen.getByLabelText("Relationship Type");
    await user.selectOptions(relSelect, "FINAL_EXPORT");

    const submitBtn = screen.getByRole("button", { name: /create link/i });
    await user.click(submitBtn);

    await waitFor(() =>
      expect(api.createEdge).toHaveBeenCalledWith({
        sourceNodeId: 42,
        targetNodeId: 55,
        relationshipType: "FINAL_EXPORT",
      })
    );
  });

  it("handles batch confirmation of filtered edges sequentially with progress modal", async () => {
    const user = userEvent.setup();
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 101,
          sourceNodeId: 10,
          targetNodeId: 20,
          relationshipType: "PROXY_OF",
          confidence: 0.8,
          tier: 1,
          resolver: "sidecar",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          sourceNode: {
            id: 10,
            nodeUuid: "uuid-10",
            fileName: "RAW_001.ARW",
            filePath: "/storage/RAW_001.ARW",
            thumbState: "READY",
          },
          targetNode: {
            id: 20,
            nodeUuid: "uuid-20",
            fileName: "RAW_001.jpg",
            filePath: "/storage/RAW_001.jpg",
            thumbState: "READY",
          },
        },
        {
          id: 102,
          sourceNodeId: 11,
          targetNodeId: 21,
          relationshipType: "PROXY_OF",
          confidence: 0.9,
          tier: 1,
          resolver: "sidecar",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          sourceNode: {
            id: 11,
            nodeUuid: "uuid-11",
            fileName: "RAW_002.ARW",
            filePath: "/storage/RAW_002.ARW",
            thumbState: "READY",
          },
          targetNode: {
            id: 21,
            nodeUuid: "uuid-21",
            fileName: "RAW_002.jpg",
            filePath: "/storage/RAW_002.jpg",
            thumbState: "READY",
          },
        },
      ],
      total: 2,
    });
    vi.mocked(api.confirmEdge).mockResolvedValue({
      ok: true,
    });

    renderWithClient(<AuditQueuePage />);

    // Batch actions act on the selection: select the page, then confirm it.
    await user.click(await screen.findByRole("checkbox", { name: "Select this page" }));
    const batchBtn = screen.getByRole("button", { name: /confirm selected \(2\)/i });
    await user.click(batchBtn);

    // Modal dialog opens
    expect(await screen.findByRole("dialog", { name: /batch confirm edges/i })).toBeInTheDocument();

    // Click "Confirm Selected" inside modal
    const confirmBtn = screen.getByRole("button", { name: "Confirm Selected" });
    await user.click(confirmBtn);

    // Verify sequential confirmEdge calls
    await waitFor(() => {
      expect(api.confirmEdge).toHaveBeenCalledWith(101);
      expect(api.confirmEdge).toHaveBeenCalledWith(102);
    });

    // Verify modal closes upon successful completion
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: /batch confirm edges/i })).not.toBeInTheDocument();
    });
  });

  it("keeps batch modal open and displays error feedback when an edge fails", async () => {
    const user = userEvent.setup();
    vi.mocked(api.listAuditQueue).mockResolvedValue({
      entries: [
        {
          id: 201,
          sourceNodeId: 10,
          targetNodeId: 20,
          relationshipType: "PROXY_OF",
          confidence: 0.8,
          tier: 1,
          resolver: "sidecar",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          sourceNode: {
            id: 10,
            nodeUuid: "uuid-10",
            fileName: "RAW_001.ARW",
            filePath: "/storage/RAW_001.ARW",
            thumbState: "READY",
          },
          targetNode: {
            id: 20,
            nodeUuid: "uuid-20",
            fileName: "RAW_001.jpg",
            filePath: "/storage/RAW_001.jpg",
            thumbState: "READY",
          },
        },
        {
          id: 202,
          sourceNodeId: 11,
          targetNodeId: 21,
          relationshipType: "PROXY_OF",
          confidence: 0.9,
          tier: 1,
          resolver: "sidecar",
          evidenceJson: "{}",
          parentAlive: true,
          parentMissing: false,
          sourceNode: {
            id: 11,
            nodeUuid: "uuid-11",
            fileName: "RAW_002.ARW",
            filePath: "/storage/RAW_002.ARW",
            thumbState: "READY",
          },
          targetNode: {
            id: 21,
            nodeUuid: "uuid-21",
            fileName: "RAW_002.jpg",
            filePath: "/storage/RAW_002.jpg",
            thumbState: "READY",
          },
        },
      ],
      total: 2,
    });
    vi.mocked(api.confirmEdge).mockImplementation(async (id: number) => {
      if (id === 202) {
        throw new Error("network error");
      }
      return { ok: true };
    });

    renderWithClient(<AuditQueuePage />);

    await user.click(await screen.findByRole("checkbox", { name: "Select this page" }));
    await user.click(screen.getByRole("button", { name: /confirm selected \(2\)/i }));

    const dialog = await screen.findByRole("dialog", { name: /batch confirm edges/i });
    expect(dialog).toBeInTheDocument();

    const confirmBtn = screen.getByRole("button", { name: "Confirm Selected" });
    await user.click(confirmBtn);

    // Verify error message is rendered and modal remains open
    expect(await screen.findByText(/1 of 2 edges failed to confirm/i)).toBeInTheDocument();
    expect(dialog).toBeInTheDocument();

    // Verify button text changes to "Close"
    const closeBtn = screen.getByRole("button", { name: "Close" });
    expect(closeBtn).toBeInTheDocument();

    // Clicking Close closes the modal
    await user.click(closeBtn);
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: /batch confirm edges/i })).not.toBeInTheDocument();
    });
  });

  it("does not dim on a background refetch, but dims while a page change loads", async () => {
    const user = userEvent.setup();
    const makeEntry = (i: number) => ({
      id: 100 + i,
      sourceNodeId: 1000 + i,
      targetNodeId: 2000 + i,
      relationshipType: "PROXY_OF" as const,
      confidence: 0.6,
      tier: 3,
      resolver: "filename_stem",
      evidenceJson: "{}",
      parentAlive: true,
      parentMissing: false,
      sourceNode: {
        id: 1000 + i,
        nodeUuid: `uuid-s-${i}`,
        fileName: `RAW_${i}.ARW`,
        filePath: `/storage/RAW_${i}.ARW`,
        thumbState: "READY" as const,
      },
      targetNode: {
        id: 2000 + i,
        nodeUuid: `uuid-t-${i}`,
        fileName: `EXPORT_${i}.JPG`,
        filePath: `/storage/EXPORT_${i}.JPG`,
        thumbState: "READY" as const,
      },
    });
    const page0 = {
      entries: Array.from({ length: 50 }, (_, i) => makeEntry(i)),
      total: 101,
    };
    const page1 = {
      entries: Array.from({ length: 50 }, (_, i) => makeEntry(50 + i)),
      total: 101,
    };
    const page2 = {
      entries: [makeEntry(100)],
      total: 101,
    };
    vi.mocked(api.listAuditQueue).mockResolvedValue(page0);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithClient(<AuditQueuePage />, queryClient);

    const firstFile = await screen.findByText("RAW_0.ARW");
    const list = firstFile.closest(".space-y-4");
    expect(list).not.toBeNull();
    expect(list).not.toHaveClass("opacity-70");

    // Pause a background refetch and verify the list stays at full opacity and Next stays enabled.
    let pendingResolve: (() => void) | null = null;
    vi.mocked(api.listAuditQueue).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page0); }),
    );
    act(() => {
      void queryClient.invalidateQueries({ queryKey: ["audit-queue"] });
    });
    await waitFor(() => expect(pendingResolve).not.toBeNull());
    expect(list).not.toHaveClass("opacity-70");
    expect(screen.getByRole("button", { name: "Next page" })).toBeEnabled();
    pendingResolve!();
    pendingResolve = null;

    // Pause a page change and verify the list dims until the next page arrives.
    vi.mocked(api.listAuditQueue).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page1); }),
    );
    await user.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(list).toHaveClass("opacity-70"));
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
    pendingResolve!();
    pendingResolve = null;

    const page2File = await screen.findByText("RAW_50.ARW");
    expect(page2File.closest(".space-y-4")).not.toHaveClass("opacity-70");

    // On page 2, First page and Previous page are enabled; verify they stay enabled on a background refetch.
    const firstBtn = () => screen.getByRole("button", { name: "First page" });
    const prevBtn = () => screen.getByRole("button", { name: "Previous page" });
    expect(firstBtn()).toBeEnabled();
    expect(prevBtn()).toBeEnabled();

    vi.mocked(api.listAuditQueue).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page1); }),
    );
    act(() => {
      void queryClient.invalidateQueries({ queryKey: ["audit-queue"] });
    });
    await waitFor(() => expect(pendingResolve).not.toBeNull());
    expect(firstBtn()).toBeEnabled();
    expect(prevBtn()).toBeEnabled();
    pendingResolve!();
    pendingResolve = null;

    // Pause a page change to page 3 and verify First page and Previous page are disabled until it resolves.
    vi.mocked(api.listAuditQueue).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page2); }),
    );
    await user.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(firstBtn()).toBeDisabled());
    expect(prevBtn()).toBeDisabled();
    pendingResolve!();

    await screen.findByText("RAW_100.ARW");
    expect(firstBtn()).toBeEnabled();
    expect(prevBtn()).toBeEnabled();
  });
});
