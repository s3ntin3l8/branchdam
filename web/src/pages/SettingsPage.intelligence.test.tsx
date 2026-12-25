import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { settingsRoute } from "../router";
import { ThemeProvider } from "../components/theme/ThemeProvider";
import { api } from "../api/client";
import type { FaceStatus, LLMStatus, OcrStatus, SmartSearchStatus, TranscribeStatus } from "../api/types";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      config: vi.fn().mockResolvedValue({ version: "v1" }),
      getSettings: vi.fn().mockResolvedValue({ fields: [], pendingRestart: [], secretsAvailable: true }),
      immichPeopleStatus: vi.fn().mockResolvedValue({ configured: false, running: false, lastStartedAt: 0, lastFinishedAt: 0, lastError: "", imported: 0, unmatched: 0 }),
      me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true }),
      getFaceStatus: vi.fn(),
      getSmartSearchStatus: vi.fn(),
      getTranscribeStatus: vi.fn(),
      getOcrStatus: vi.fn(),
      getLLMStatus: vi.fn(),
    },
  };
});

const faces: FaceStatus = {
  enabled: true, configured: true, reachable: true, model: "buffalo_l", modelMismatch: false,
  scans: { DONE: 40, FAILED: 2 }, backlog: 5, review: 0,
};
const smart: SmartSearchStatus = {
  enabled: true, configured: true, reachable: false, model: "clip", reindexing: false,
  indexed: 10, backlog: 3, failed: 0, skipped: 0,
};
const transcribe: TranscribeStatus = {
  enabled: false, configured: true, reachable: true, model: "whisper",
  transcribed: 0, backlog: 0, failed: 0, skipped: 0,
};
const ocr: OcrStatus = {
  enabled: true, configured: false, reachable: false, minConfidence: 60, maxFramesPerClip: 20,
  scanned: 0, backlog: 0, failed: 0, skipped: 0,
};
const llm: LLMStatus = {
  enabled: true, summariesEnabled: true, configured: true, reachable: true, model: "qwen", host: "llm:1234",
  privateEndpoint: true, summarized: 7, backlog: 1, failed: 0,
};

function renderRoutes(path: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter([settingsRoute], { initialEntries: [path] });
  render(
    <ThemeProvider>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </ThemeProvider>,
  );
  return router;
}

describe("Settings > Intelligence overview", () => {
  beforeEach(() => {
    vi.mocked(api.getFaceStatus).mockResolvedValue(faces);
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue(smart);
    vi.mocked(api.getTranscribeStatus).mockResolvedValue(transcribe);
    vi.mocked(api.getOcrStatus).mockResolvedValue(ocr);
    vi.mocked(api.getLLMStatus).mockResolvedValue(llm);
  });

  it("is the first page of the Intelligence sidebar group", async () => {
    renderRoutes("/settings/intelligence");
    const nav = await screen.findByRole("navigation", { name: "Settings" });
    const link = within(nav).getByRole("link", { name: "Overview" });
    expect(link).toHaveAttribute("aria-current", "page");
    const links = within(nav).getAllByRole("link").map((a) => a.textContent);
    expect(links.indexOf("Overview")).toBe(links.indexOf("Faces") - 1);
  });

  it("shows the on/off state and summary of each feature", async () => {
    renderRoutes("/settings/intelligence");
    const row = async (id: string) => within(await screen.findByTestId(`intelligence-row-${id}`));

    await waitFor(async () => expect((await row("faces")).getByText("40 scanned · 5 to do · 2 failed")).toBeInTheDocument());
    expect((await row("faces")).getByText("On")).toBeInTheDocument();
    expect((await row("smart-search")).getByText("Unreachable")).toBeInTheDocument();
    expect((await row("smart-search")).getByText("On")).toBeInTheDocument();
    expect((await row("ocr")).getByText("On")).toBeInTheDocument();
    expect((await row("llm")).getByText("On")).toBeInTheDocument();
    expect((await row("transcription")).getByText("Off")).toBeInTheDocument();
    expect((await row("transcription")).getByText("Not running")).toBeInTheDocument();
    expect((await row("ocr")).getByText("Not configured")).toBeInTheDocument();
    expect((await row("llm")).getByText("7 summarized · 1 to do · 0 failed")).toBeInTheDocument();
  });

  it("links each row to its page", async () => {
    const router = renderRoutes("/settings/intelligence");
    const list = await screen.findByRole("list", { name: "Intelligence features" });
    const expected: Record<string, string> = {
      "Open Faces settings": "/settings/faces",
      "Open Smart search settings": "/settings/smart-search",
      "Open Transcription settings": "/settings/transcription",
      "Open On-screen text settings": "/settings/ocr",
      "Open LLM & summaries settings": "/settings/llm",
    };
    for (const [name, href] of Object.entries(expected)) {
      expect(within(list).getByRole("link", { name })).toHaveAttribute("href", href);
    }
    expect(router.state.location.pathname).toBe("/settings/intelligence");
  });

  it("reports a feature whose status cannot be loaded", async () => {
    vi.mocked(api.getOcrStatus).mockRejectedValue(new Error("boom"));
    renderRoutes("/settings/intelligence");
    const ocrRow = within(await screen.findByTestId("intelligence-row-ocr"));
    expect(await ocrRow.findByText("Could not load the status")).toBeInTheDocument();
  });
});
