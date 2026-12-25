import { act, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import ProcessingPage from "./ProcessingPage";
import { api } from "../api/client";
import type { ProcessingFailure, ProcessingFailuresResponse } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn(),
    listProcessingFailures: vi.fn(),
    retryProcessing: vi.fn(),
    getTranscribeStatus: vi.fn(),
    getOcrStatus: vi.fn(),
    getSmartSearchStatus: vi.fn(),
    getLLMStatus: vi.fn(),
    getFaceStatus: vi.fn(),
    getThumbnailStatus: vi.fn(),
    getProcessingHashStatus: vi.fn(),
  },
}));

const counts: ProcessingFailuresResponse["counts"] = {
  transcription: 0,
  ocr: 2,
  smartSearch: 0,
  faces: 0,
  summaries: 0,
  thumbnails: 1,
  previewClips: 0,
  hashBackfill: 0,
  rehash: 0,
  reprobe: 0,
  agentEvents: 0,
};

const items: ProcessingFailure[] = [
  { worker: "ocr", assetId: 7, path: "/archive/a.arw", error: "engine said no", attempts: 3, lastAttemptAt: 1790000000 },
  { worker: "ocr", assetId: 8, path: "/archive/b.arw", error: "timeout", attempts: 0, lastAttemptAt: null },
];

const ocrStatus = {
  enabled: true, configured: true, reachable: true, minConfidence: 50, maxFramesPerClip: 10,
  scanned: 21, backlog: 22, failed: 2, skipped: 23,
};
const transcribeStatus = {
  enabled: true, configured: true, reachable: true, model: "m", transcribed: 11, backlog: 12, failed: 0, skipped: 13,
};
const smartSearchStatus = {
  enabled: true, configured: true, reachable: true, model: "m", reindexing: false,
  indexed: 31, backlog: 32, failed: 0, skipped: 33,
};
const llmStatus = {
  enabled: true, summariesEnabled: true, configured: true, reachable: true, model: "m", host: "h",
  privateEndpoint: true, summarized: 41, backlog: 42, failed: 0,
};
const faceStatus = {
  enabled: true, configured: true, reachable: true, model: "m", modelMismatch: false,
  scans: { DONE: 51, SKIPPED: 53 }, backlog: 0, review: 0,
};
const thumbnailStatus = {
  thumbnails: { pending: 62, ready: 61, unsupported: 63, failed: 1 },
  previewClips: { pending: 92, ready: 91, unsupported: 93, failed: 0 },
  previewClipsEnabled: true,
};
const hashStatus = { hashBackfill: { done: 71, backlog: 72 }, rehash: { done: 81, backlog: 82 } };
const enableWorkerHint = "Turn this worker on in Settings to process failed items.";

function renderPage() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <ProcessingPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return queryClient;
}

describe("ProcessingPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true });
    vi.mocked(api.listProcessingFailures).mockResolvedValue({ items, total: 2, counts });
    vi.mocked(api.retryProcessing).mockResolvedValue({ requeued: 1 });
    vi.mocked(api.getTranscribeStatus).mockResolvedValue(transcribeStatus);
    vi.mocked(api.getOcrStatus).mockResolvedValue(ocrStatus);
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue(smartSearchStatus);
    vi.mocked(api.getLLMStatus).mockResolvedValue(llmStatus);
    vi.mocked(api.getFaceStatus).mockResolvedValue(faceStatus);
    vi.mocked(api.getThumbnailStatus).mockResolvedValue(thumbnailStatus);
    vi.mocked(api.getProcessingHashStatus).mockResolvedValue(hashStatus);
  });

  it("lists failed items with their error, attempts and asset link", async () => {
    renderPage();
    const link = await screen.findByRole("link", { name: "/archive/a.arw" });
    expect(link).toHaveAttribute("href", "/assets/7");
    const row = link.closest("tr")!;
    expect(within(row).getByText("engine said no")).toBeInTheDocument();
    expect(within(row).getByText("3")).toBeInTheDocument();
    const queued = screen.getByRole("link", { name: "/archive/b.arw" }).closest("tr")!;
    expect(within(queued).getByText("Queued")).toBeInTheDocument();
    expect(api.listProcessingFailures).toHaveBeenCalledWith({ worker: undefined, limit: 50, offset: 0 });
  });

  it("lists failed agent events and retries one by its event id", async () => {
    const event: ProcessingFailure = {
      worker: "agentEvents", assetId: 0, path: "", error: "constraint failed", attempts: 1,
      lastAttemptAt: 1790000000, eventId: 42, agentId: "laptop", eventType: "EVENT_NODE_CREATED",
    };
    const stale: ProcessingFailure = { ...event, eventId: 43, eventType: "EVENT_NODE_MOVED", superseded: true };
    vi.mocked(api.listProcessingFailures).mockResolvedValue({
      items: [event, stale], total: 2, counts: { ...counts, agentEvents: 2 },
    });
    renderPage();
    const button = await screen.findByRole("button", {
      name: "Retry Agent events for EVENT_NODE_CREATED from laptop",
    });
    const row = button.closest("tr")!;
    expect(within(row).getByText("constraint failed")).toBeInTheDocument();
    expect(within(row).queryByRole("link")).not.toBeInTheDocument();
    const staleRow = screen.getByText("EVENT_NODE_MOVED from laptop").closest("tr")!;
    expect(within(staleRow).getByText("Superseded by a later event")).toBeInTheDocument();
    expect(within(staleRow).queryByRole("button")).not.toBeInTheDocument();
    await userEvent.click(button);
    await waitFor(() =>
      expect(api.retryProcessing).toHaveBeenCalledWith({ worker: "agentEvents", assetId: undefined, eventId: 42 }),
    );
  });

  it("shows only the figures the status routes return", async () => {
    renderPage();
    await screen.findByRole("link", { name: "/archive/a.arw" });
    const cells = (w: string) =>
      within(screen.getByTestId(`processing-worker-${w}`))
        .getAllByRole("cell")
        .slice(0, 4)
        .map((c) => c.textContent);
    await waitFor(() => expect(cells("faces")).toEqual(["51", "0", "53", "0"]));
    await waitFor(() => expect(cells("ocr")).toEqual(["21", "22", "23", "2"]));
    await waitFor(() => expect(cells("summaries")).toEqual(["41", "42", "—", "0"]));
    await waitFor(() => expect(cells("thumbnails")).toEqual(["61", "62", "63", "1"]));
    await waitFor(() => expect(cells("previewClips")).toEqual(["91", "92", "93", "0"]));
    await waitFor(() => expect(cells("hashBackfill")).toEqual(["71", "72", "—", "0"]));
    await waitFor(() => expect(cells("rehash")).toEqual(["81", "82", "—", "0"]));
  });

  it.each([true, false])("explains retry availability when OCR enabled is %s", async (enabled) => {
    vi.mocked(api.getOcrStatus).mockResolvedValue({ ...ocrStatus, enabled });
    renderPage();
    const ocrRow = within(screen.getByTestId("processing-worker-ocr"));
    await ocrRow.findByText("21");
    if (enabled) {
      expect(ocrRow.queryByText("Off")).not.toBeInTheDocument();
      expect(ocrRow.queryByText(enableWorkerHint)).not.toBeInTheDocument();
    } else {
      expect(ocrRow.getByText("Off")).toBeInTheDocument();
      expect(ocrRow.getByText(enableWorkerHint)).toBeInTheDocument();
      expect(ocrRow.getByRole("rowheader", { name: /^OCR Off\b/ })).toBeInTheDocument();
    }
    expect(await ocrRow.findByRole("button", { name: "Retry all failed: OCR" })).toBeEnabled();
    expect(await screen.findByRole("button", { name: "Retry OCR for /archive/a.arw" })).toBeEnabled();
  });

  it("marks preview clips off when their worker is disabled", async () => {
    vi.mocked(api.getThumbnailStatus).mockResolvedValue({ ...thumbnailStatus, previewClipsEnabled: false });
    vi.mocked(api.listProcessingFailures).mockResolvedValue({ items, total: 2, counts: { ...counts, previewClips: 1 } });
    renderPage();
    const row = within(screen.getByTestId("processing-worker-previewClips"));
    expect(await row.findByText("Off")).toBeInTheDocument();
    expect(await row.findByText(enableWorkerHint)).toBeInTheDocument();
  });

  it("does not mark OCR off while its status is loading", async () => {
    vi.mocked(api.getOcrStatus).mockReturnValue(new Promise(() => {}));
    renderPage();
    await screen.findByRole("link", { name: "/archive/a.arw" });
    expect(screen.getByRole("region", { name: "Worker status" })).toHaveAttribute("data-figures-loading");
    expect(within(screen.getByTestId("processing-worker-ocr")).queryByText("Off")).not.toBeInTheDocument();
  });

  it.each(["enabled", "summariesEnabled"] as const)("marks summaries off with %s disabled", async (flag) => {
    vi.mocked(api.getLLMStatus).mockResolvedValue({ ...llmStatus, [flag]: false });
    vi.mocked(api.listProcessingFailures).mockResolvedValue({ items, total: 2, counts: { ...counts, summaries: 1 } });
    renderPage();
    const row = within(screen.getByTestId("processing-worker-summaries"));
    expect(await row.findByText("Off")).toBeInTheDocument();
    expect(await row.findByText(enableWorkerHint)).toBeInTheDocument();
  });

  it("marks disabled transcription, smart search and faces off without a hint when they have no failures", async () => {
    vi.mocked(api.getTranscribeStatus).mockResolvedValue({ ...transcribeStatus, enabled: false });
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({ ...smartSearchStatus, enabled: false });
    vi.mocked(api.getFaceStatus).mockResolvedValue({ ...faceStatus, enabled: false });
    renderPage();
    await screen.findByRole("link", { name: "/archive/a.arw" });
    for (const worker of ["transcription", "smartSearch", "faces"]) {
      const row = within(screen.getByTestId(`processing-worker-${worker}`));
      expect(await row.findByText("Off")).toBeInTheDocument();
      expect(row.queryByText(enableWorkerHint)).not.toBeInTheDocument();
    }
  });

  it("does not mark OCR off when its status fails to load", async () => {
    vi.mocked(api.getOcrStatus).mockRejectedValue(new Error("status unavailable"));
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("Some worker status figures could not be loaded.");
    expect(within(screen.getByTestId("processing-worker-ocr")).queryByText("Off")).not.toBeInTheDocument();
  });

  it("keeps the last OCR status and hint when refreshing its status fails", async () => {
    vi.mocked(api.getOcrStatus).mockResolvedValue({ ...ocrStatus, enabled: false });
    const queryClient = renderPage();
    const row = within(screen.getByTestId("processing-worker-ocr"));
    expect(await row.findByText(enableWorkerHint)).toBeInTheDocument();

    vi.mocked(api.getOcrStatus).mockRejectedValue(new Error("status unavailable"));
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["ocr-status"] });
    });

    expect(await screen.findByRole("alert")).toHaveTextContent("Some worker status figures could not be loaded.");
    expect(row.getByText("21")).toBeInTheDocument();
    expect(row.getByText("Off")).toBeInTheDocument();
    expect(row.getByText(enableWorkerHint)).toBeInTheDocument();
  });

  it("filters by worker", async () => {
    const user = userEvent.setup();
    renderPage();
    await screen.findByRole("link", { name: "/archive/a.arw" });
    await user.selectOptions(screen.getByLabelText("Worker"), "thumbnails");
    await waitFor(() =>
      expect(api.listProcessingFailures).toHaveBeenLastCalledWith({ worker: "thumbnails", limit: 50, offset: 0 }),
    );
  });

  it("pages through the list", async () => {
    vi.mocked(api.listProcessingFailures).mockResolvedValue({ items, total: 120, counts });
    const user = userEvent.setup();
    renderPage();
    await screen.findByText("Page 1 of 3");
    await user.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() =>
      expect(api.listProcessingFailures).toHaveBeenLastCalledWith({ worker: undefined, limit: 50, offset: 50 }),
    );
  });

  it("retries one item", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Retry OCR for /archive/a.arw" }));
    await waitFor(() => expect(api.retryProcessing).toHaveBeenCalledWith({ worker: "ocr", assetId: 7 }));
    expect(await screen.findByText("Re-queued 1 item.")).toBeInTheDocument();
  });

  it("retries all failed items of a worker", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Retry all failed: OCR" }));
    await waitFor(() => expect(api.retryProcessing).toHaveBeenCalledWith({ worker: "ocr" }));
    expect(screen.queryByRole("button", { name: "Retry all failed: Faces" })).not.toBeInTheDocument();
  });

  it("shows an empty state", async () => {
    vi.mocked(api.listProcessingFailures).mockResolvedValue({ items: [], total: 0, counts: { ...counts, ocr: 0 } });
    renderPage();
    expect(await screen.findByText("No failed items.")).toBeInTheDocument();
  });

  it("shows a load error", async () => {
    vi.mocked(api.listProcessingFailures).mockRejectedValue(new Error("boom"));
    renderPage();
    expect(await screen.findByText(/Failed to load processing failures: boom/)).toBeInTheDocument();
    expect(screen.queryByText("Loading failed items…")).not.toBeInTheDocument();
  });

  it("requests nothing for a non-admin", async () => {
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false });
    renderPage();
    expect(await screen.findByText("Access Restricted")).toBeInTheDocument();
    expect(api.listProcessingFailures).not.toHaveBeenCalled();
    expect(api.getLLMStatus).not.toHaveBeenCalled();
  });
});
