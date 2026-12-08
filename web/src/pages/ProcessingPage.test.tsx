import { render, screen, waitFor, within } from "@testing-library/react";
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
  },
}));

const counts: ProcessingFailuresResponse["counts"] = {
  transcription: 0,
  ocr: 2,
  smartSearch: 0,
  faces: 0,
  summaries: 0,
  thumbnails: 1,
  hashBackfill: 0,
  rehash: 0,
};

const items: ProcessingFailure[] = [
  { worker: "ocr", assetId: 7, path: "/archive/a.arw", error: "engine said no", attempts: 3, lastAttemptAt: 1790000000 },
  { worker: "ocr", assetId: 8, path: "/archive/b.arw", error: "timeout", attempts: 0, lastAttemptAt: null },
];

const ocrStatus = {
  enabled: true, configured: true, reachable: true, minConfidence: 50, maxFramesPerClip: 10,
  scanned: 21, backlog: 22, failed: 2, skipped: 23,
};
const enableWorkerHint = "Turn this worker on in Settings to process failed items.";

function renderPage() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <ProcessingPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("ProcessingPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true });
    vi.mocked(api.listProcessingFailures).mockResolvedValue({ items, total: 2, counts });
    vi.mocked(api.retryProcessing).mockResolvedValue({ requeued: 1 });
    vi.mocked(api.getTranscribeStatus).mockResolvedValue({
      enabled: true, configured: true, reachable: true, model: "m", transcribed: 11, backlog: 12, failed: 0, skipped: 13,
    });
    vi.mocked(api.getOcrStatus).mockResolvedValue(ocrStatus);
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({
      enabled: true, configured: true, reachable: true, model: "m", reindexing: false,
      indexed: 31, backlog: 32, failed: 0, skipped: 33,
    });
    vi.mocked(api.getLLMStatus).mockResolvedValue({
      enabled: true, summariesEnabled: true, configured: true, reachable: true, model: "m", host: "h",
      privateEndpoint: true, summarized: 41, backlog: 42, failed: 0,
    });
    vi.mocked(api.getFaceStatus).mockResolvedValue({
      enabled: true, configured: true, reachable: true, model: "m", modelMismatch: false,
      scans: { DONE: 51, SKIPPED: 53 }, review: 0,
    });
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

  it("shows only the figures the status routes return", async () => {
    renderPage();
    await screen.findByRole("link", { name: "/archive/a.arw" });
    const cells = (w: string) =>
      within(screen.getByTestId(`processing-worker-${w}`))
        .getAllByRole("cell")
        .slice(0, 4)
        .map((c) => c.textContent);
    await waitFor(() => expect(cells("faces")).toEqual(["51", "—", "53", "0"]));
    await waitFor(() => expect(cells("ocr")).toEqual(["21", "22", "23", "2"]));
    await waitFor(() => expect(cells("summaries")).toEqual(["41", "42", "—", "0"]));
    expect(cells("thumbnails")).toEqual(["—", "—", "—", "1"]);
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

  it("does not mark OCR off while its status is loading", async () => {
    vi.mocked(api.getOcrStatus).mockReturnValue(new Promise(() => {}));
    renderPage();
    await screen.findByRole("link", { name: "/archive/a.arw" });
    expect(screen.getByRole("region", { name: "Worker status" })).toHaveAttribute("data-figures-loading");
    expect(within(screen.getByTestId("processing-worker-ocr")).queryByText("Off")).not.toBeInTheDocument();
  });

  it("does not mark OCR off when its status fails to load", async () => {
    vi.mocked(api.getOcrStatus).mockRejectedValue(new Error("status unavailable"));
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("Some worker status figures could not be loaded.");
    expect(within(screen.getByTestId("processing-worker-ocr")).queryByText("Off")).not.toBeInTheDocument();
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
    expect(await screen.findByText(/Failed to load processing failures: Error: boom/)).toBeInTheDocument();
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
