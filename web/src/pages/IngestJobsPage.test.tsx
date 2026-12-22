import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import IngestJobsPage from "./IngestJobsPage";
import { api } from "../api/client";
import type { AgentImport } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listJobs: vi.fn(),
    cancelJob: vi.fn(),
    listStorageLocations: vi.fn(() => Promise.resolve({ locations: [] })),
    listUploads: vi.fn(() => Promise.resolve({ uploads: [], total: 0, totalOffsetBytes: 0, totalSizeBytes: 0 })),
    listImports: vi.fn(() => Promise.resolve({ imports: [] })),
    deleteImport: vi.fn(),
  },
}));

function renderWithClient(ui: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>
  );
}

describe("IngestJobsPage", () => {
  it("renders historical scan jobs and filter controls", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({
      jobs: [
        {
          id: 101,
          kind: "FULL_SCAN",
          state: "COMPLETED",
          filesSeen: 1200,
          filesHashed: 1200,
          filesDuplicate: 3,
          filesFailed: 0,
          edgesCreated: 45,
        },
      ],
      total: 1,
    });

    renderWithClient(<IngestJobsPage />);

    await waitFor(() => {
      expect(screen.getByText("#101")).toBeInTheDocument();
    });

    expect(screen.getAllByText("FULL_SCAN").length).toBeGreaterThan(0);
    expect(screen.getAllByText("COMPLETED").length).toBeGreaterThan(0);
    expect(screen.getAllByText("1,200").length).toBeGreaterThan(0);
    expect(screen.getByRole("columnheader", { name: "Duplicates" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "3" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous page" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeInTheDocument();
  });

  it("renders WATCH jobs in CANCELLED state as STOPPED and RUNNING as ACTIVE", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({
      jobs: [
        {
          id: 17,
          kind: "WATCH",
          state: "RUNNING",
          filesSeen: 4,
          filesHashed: 4,
          filesDuplicate: 0,
          filesFailed: 0,
          edgesCreated: 2,
        },
        {
          id: 16,
          kind: "WATCH",
          state: "CANCELLED",
          filesSeen: 0,
          filesHashed: 0,
          filesDuplicate: 0,
          filesFailed: 0,
          edgesCreated: 0,
        },
      ],
      total: 2,
    });

    renderWithClient(<IngestJobsPage />);

    await waitFor(() => {
      expect(screen.getByText("#17")).toBeInTheDocument();
      expect(screen.getByText("#16")).toBeInTheDocument();
    });

    const table = screen.getByRole("table");
    expect(within(table).getByText("ACTIVE")).toBeInTheDocument();
    expect(within(table).getByText("STOPPED")).toBeInTheDocument();
    expect(within(table).queryByText("CANCELLED")).not.toBeInTheDocument();
  });

  it("updates filters when clicking quick preset buttons", async () => {
    vi.mocked(api.listJobs).mockResolvedValue({
      jobs: [],
      total: 0,
    });

    renderWithClient(<IngestJobsPage />);

    const user = (await import("@testing-library/user-event")).default.setup();

    // Click "Watchers" preset
    await user.click(screen.getByRole("button", { name: "Watchers" }));
    await waitFor(() => {
      expect(api.listJobs).toHaveBeenCalledWith(expect.objectContaining({ kind: "WATCH" }));
    });

    // Click "Full Scans" preset
    await user.click(screen.getByRole("button", { name: "Full Scans" }));
    await waitFor(() => {
      expect(api.listJobs).toHaveBeenCalledWith(expect.objectContaining({ kind: "FULL_SCAN" }));
    });

    // Click "Incremental" preset
    await user.click(screen.getByRole("button", { name: "Incremental" }));
    await waitFor(() => {
      expect(api.listJobs).toHaveBeenCalledWith(expect.objectContaining({ kind: "INCREMENTAL" }));
    });

    // Click "All Types" preset
    await user.click(screen.getByRole("button", { name: "All Types" }));
    await waitFor(() => {
      expect(api.listJobs).toHaveBeenCalledWith(expect.objectContaining({ kind: undefined }));
    });
  });

  it("cancels a running scan job when clicking Cancel", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({
      jobs: [
        {
          id: 42,
          kind: "FULL_SCAN",
          state: "RUNNING",
          filesSeen: 10,
          filesHashed: 5,
          filesDuplicate: 0,
          filesFailed: 0,
          edgesCreated: 0,
        },
      ],
      total: 1,
    });
    vi.mocked(api.cancelJob).mockResolvedValueOnce({ ok: true });

    renderWithClient(<IngestJobsPage />);

    await waitFor(() => {
      expect(screen.getByText("#42")).toBeInTheDocument();
    });

    const cancelButton = screen.getByRole("button", { name: "Cancel job #42" });
    const user = (await import("@testing-library/user-event")).default.setup();
    await user.click(cancelButton);

    // A confirmation dialog first; nothing is sent until it is confirmed.
    const dialog = await screen.findByRole("dialog", { name: "Cancel Scan Job" });
    expect(api.cancelJob).not.toHaveBeenCalled();

    await user.click(within(dialog).getByRole("button", { name: "Cancel Job" }));
    await waitFor(() => {
      expect(api.cancelJob).toHaveBeenCalledWith(42);
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("does not cancel the job when the confirmation is dismissed", async () => {
    vi.mocked(api.cancelJob).mockReset();
    vi.mocked(api.listJobs).mockResolvedValueOnce({
      jobs: [
        { id: 42, kind: "FULL_SCAN", state: "RUNNING", filesSeen: 10, filesHashed: 5, filesDuplicate: 0, filesFailed: 0, edgesCreated: 0 },
      ],
      total: 1,
    });

    renderWithClient(<IngestJobsPage />);
    await waitFor(() => expect(screen.getByText("#42")).toBeInTheDocument());

    const user = (await import("@testing-library/user-event")).default.setup();
    await user.click(screen.getByRole("button", { name: "Cancel job #42" }));
    const dialog = await screen.findByRole("dialog", { name: "Cancel Scan Job" });
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.cancelJob).not.toHaveBeenCalled();
  });
});

describe("IngestJobsPage: location and timestamps", () => {
  it("shows each job's storage location, start and finish time", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({
      locations: [{ id: 3, name: "NAS archive", rootPath: "/nas", tier: "TIER3_MASTER_ARCHIVE", readOnly: false, prunable: false }],
    });
    vi.mocked(api.listJobs).mockResolvedValueOnce({
      jobs: [
        {
          id: 21, kind: "FULL_SCAN", state: "COMPLETED", filesSeen: 1, filesHashed: 1, filesDuplicate: 0, filesFailed: 0, edgesCreated: 0,
          storageLocationId: 3, startedAt: 1700000000, updatedAt: 1700000200, finishedAt: 1700000200,
        },
        {
          id: 22, kind: "INCREMENTAL", state: "RUNNING", filesSeen: 1, filesHashed: 0, filesDuplicate: 0, filesFailed: 0, edgesCreated: 0,
          storageLocationId: 9, startedAt: 1700000300, updatedAt: 1700000400,
        },
      ],
      total: 2,
    });
    renderWithClient(<IngestJobsPage />);

    const done = (await screen.findByText("#21")).closest("tr")!;
    expect(await within(done).findByText("NAS archive")).toBeInTheDocument();
    expect(within(done).getByText(new Date(1700000000 * 1000).toLocaleString())).toBeInTheDocument();
    expect(within(done).getByText("(3m 20s)")).toBeInTheDocument();

    const running = screen.getByText("#22").closest("tr")!;
    // A location missing from the list falls back to its id.
    expect(within(running).getByText("#9")).toBeInTheDocument();
    expect(within(running).getByText("Running")).toBeInTheDocument();
  });
});

describe("IngestJobsPage: in-flight uploads", () => {
  it("renders an empty state when no uploads are in flight", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({ jobs: [], total: 0 });
    vi.mocked(api.listUploads).mockResolvedValueOnce({
      uploads: [],
      total: 0,
      totalOffsetBytes: 0,
      totalSizeBytes: 0,
    });

    renderWithClient(<IngestJobsPage />);

    expect(await screen.findByRole("heading", { name: "Uploads" })).toBeInTheDocument();
    expect(await screen.findByText("No uploads in progress.")).toBeInTheDocument();
  });

  it("renders in-flight upload rows with source, progress, count and byte totals", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({ jobs: [], total: 0 });
    vi.mocked(api.listUploads).mockResolvedValueOnce({
      uploads: [
        {
          id: "0123456789abcdef0123456789abcdef",
          filename: "DJI_0042.MP4",
          source: "agent",
          device: "Field Laptop",
          offset: 512 * 1024,
          size: 1024 * 1024,
          updatedAt: 1700000100,
          active: true,
        },
        {
          id: "fedcba9876543210fedcba9876543210",
          filename: "DSC0999.ARW",
          source: "browser",
          device: "",
          offset: 256 * 1024,
          size: 1024 * 1024,
          updatedAt: 1700000050,
          active: false,
        },
      ],
      total: 2,
      totalOffsetBytes: 768 * 1024,
      totalSizeBytes: 2 * 1024 * 1024,
    });

    renderWithClient(<IngestJobsPage />);

    const uploadsSection = (await screen.findByRole("heading", { name: "Uploads" })).closest("section")!;
    expect(await within(uploadsSection).findByText("DJI_0042.MP4")).toBeInTheDocument();
    expect(within(uploadsSection).getByText("Agent (Field Laptop)")).toBeInTheDocument();
    expect(within(uploadsSection).getByText("ACTIVE")).toBeInTheDocument();
    expect(within(uploadsSection).getByText("512 KB / 1 MB (50%)")).toBeInTheDocument();

    expect(within(uploadsSection).getByText("DSC0999.ARW")).toBeInTheDocument();
    expect(within(uploadsSection).getByText("Browser")).toBeInTheDocument();
    expect(within(uploadsSection).getByText("256 KB / 1 MB (25%)")).toBeInTheDocument();

    expect(within(uploadsSection).getByText(/2 files · 768 KB of 2 MB/)).toBeInTheDocument();
  });
});

describe("IngestJobsPage: agent imports", () => {
  it("hides the Agent imports section when the list is empty", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({ jobs: [], total: 0 });
    vi.mocked(api.listImports).mockResolvedValueOnce({ imports: [] });

    renderWithClient(<IngestJobsPage />);

    expect(await screen.findByRole("heading", { name: "Uploads" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Agent imports" })).not.toBeInTheDocument();
  });

  it("renders agent import progress and dismisses a stalled run after refetch", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({ jobs: [], total: 0 });
    vi.mocked(api.deleteImport).mockResolvedValueOnce(undefined);
    vi.mocked(api.listImports).mockResolvedValueOnce({
      imports: [
        {
          runId: "run-1",
          agentId: "workstation-01",
          device: "Field MacBook",
          source: "/Users/me/Videos/card-01",
          state: "running",
          startedAt: "2026-12-09T23:11:27Z",
          updatedAt: "2026-12-09T23:15:00Z",
          stalled: true,
          filesDone: 6,
          filesTotal: 68,
          filesFailed: 2,
          filesQueued: 60,
          bytesDone: 512 * 1024,
          bytesTotal: 1024 * 1024,
          currentFile: "DJI_20260808074156_0259_D.MP4",
          currentPhase: "uploading",
          currentBytesDone: 128 * 1024,
          currentBytesTotal: 256 * 1024,
        },
      ],
    }).mockResolvedValueOnce({ imports: [] });

    renderWithClient(<IngestJobsPage />);

    const importsHeading = await screen.findByRole("heading", { name: "Agent imports" });
    const section = importsHeading.closest("section")!;
    expect(within(section).getByText("Field MacBook")).toBeInTheDocument();
    expect(within(section).getByText("/Users/me/Videos/card-01")).toBeInTheDocument();
    expect(within(section).getByText("running")).toBeInTheDocument();
    expect(within(section).getByText("stalled")).toBeInTheDocument();
    expect(within(section).getByText(/6 \/ 68 files · 2 failed · 60 queued/)).toBeInTheDocument();
    expect(within(section).getByText(/512 KB \/ 1 MB \(50%\)/)).toBeInTheDocument();
    expect(within(section).getByText("uploading")).toBeInTheDocument();
    expect(within(section).getByText("DJI_20260808074156_0259_D.MP4")).toBeInTheDocument();
    expect(within(section).getByText("128 KB / 256 KB")).toBeInTheDocument();

    const user = (await import("@testing-library/user-event")).default.setup();
    await user.click(within(section).getByRole("button", { name: "Dismiss" }));
    expect(api.deleteImport).toHaveBeenCalledWith({ agentId: "workstation-01", runId: "run-1" });
    await waitFor(() => {
      expect(screen.queryByText("/Users/me/Videos/card-01")).not.toBeInTheDocument();
    });
  });

  it("clears a dismissal error when the refetched list no longer contains the run", async () => {
    const stalledRun: AgentImport = {
      runId: "run-1",
      agentId: "workstation-01",
      device: "",
      source: "/Videos/expired",
      state: "paused",
      startedAt: "2026-12-09T23:11:27Z",
      updatedAt: "2026-12-09T23:15:00Z",
      stalled: true,
      filesDone: 6,
      filesTotal: 68,
      filesFailed: 0,
      filesQueued: 0,
      bytesDone: 0,
      bytesTotal: 0,
    };
    const otherRun = { ...stalledRun, agentId: "workstation-02", source: "/Videos/other", stalled: false };
    vi.mocked(api.listJobs).mockResolvedValueOnce({ jobs: [], total: 0 });
    vi.mocked(api.deleteImport)
      .mockRejectedValueOnce(new Error("Service unavailable"))
      .mockRejectedValueOnce(new Error("import run not found"));
    vi.mocked(api.listImports)
      .mockResolvedValueOnce({ imports: [stalledRun, otherRun] })
      .mockResolvedValueOnce({ imports: [stalledRun, otherRun] })
      .mockResolvedValueOnce({ imports: [otherRun] });

    renderWithClient(<IngestJobsPage />);

    const user = (await import("@testing-library/user-event")).default.setup();
    const dismiss = await screen.findByRole("button", { name: "Dismiss" });
    await user.click(dismiss);
    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to dismiss import. Service unavailable");

    await user.click(dismiss);
    await waitFor(() => {
      expect(screen.queryByText(stalledRun.source)).not.toBeInTheDocument();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
    expect(screen.getByText(otherRun.source)).toBeInTheDocument();
  });

  it("uses the full available width without a max-w-6xl cap on its root", async () => {
    vi.mocked(api.listJobs).mockResolvedValueOnce({ jobs: [], total: 0 });
    const { container } = renderWithClient(<IngestJobsPage />);
    await waitFor(() => {
      expect(screen.getByRole("heading", { name: "Ingest Jobs History" })).toBeInTheDocument();
    });
    expect(container.firstElementChild).not.toHaveClass("max-w-6xl");
  });

  it("links each scan job and agent import to /assets filtered by its time window", async () => {
    const startedUnix = 1765663200; // 2025-12-13T22:00:00Z
    const finishedUnix = 1765666800; // 2025-12-13T23:00:00Z
    const updatedUnix = 1765665000; // 2025-12-13T22:30:00Z
    vi.mocked(api.listJobs).mockResolvedValueOnce({
      jobs: [
        {
          id: 201,
          kind: "FULL_SCAN",
          state: "COMPLETED",
          startedAt: startedUnix,
          finishedAt: finishedUnix,
          updatedAt: finishedUnix,
          filesSeen: 10,
          filesHashed: 10,
          filesDuplicate: 0,
          filesFailed: 0,
          edgesCreated: 1,
        },
        {
          id: 202,
          kind: "INCREMENTAL",
          state: "RUNNING",
          startedAt: startedUnix,
          updatedAt: updatedUnix,
          filesSeen: 5,
          filesHashed: 3,
          filesDuplicate: 0,
          filesFailed: 0,
          edgesCreated: 0,
        },
      ],
      total: 2,
    });
    vi.mocked(api.listImports).mockResolvedValueOnce({
      imports: [
        {
          runId: "run-link",
          agentId: "laptop-1",
          device: "Field Laptop",
          source: "/Volumes/CARD",
          state: "running",
          startedAt: "2026-12-13T22:00:00.000Z",
          updatedAt: "2026-12-13T22:30:00.000Z",
          stalled: false,
          filesDone: 3,
          filesTotal: 10,
          filesFailed: 0,
          filesQueued: 7,
          bytesDone: 1024,
          bytesTotal: 4096,
        },
      ],
    });

    renderWithClient(<IngestJobsPage />);

    const links = await screen.findAllByRole("link", { name: "Show assets" });
    expect(links).toHaveLength(3);
    expect(screen.queryByRole("button", { name: "Dismiss" })).not.toBeInTheDocument();

    const impParams = new URL(links[0].getAttribute("href")!, "http://test.local").searchParams;
    expect(impParams.get("addedFrom")).toBe("2026-12-13T22:00:00.000Z");
    expect(impParams.get("addedTo")).toBe("2026-12-13T22:30:01.000Z");

    const completedParams = new URL(links[1].getAttribute("href")!, "http://test.local").searchParams;
    expect(completedParams.get("addedFrom")).toBe(new Date(startedUnix * 1000).toISOString());
    expect(completedParams.get("addedTo")).toBe(new Date((finishedUnix + 1) * 1000).toISOString());

    const runningParams = new URL(links[2].getAttribute("href")!, "http://test.local").searchParams;
    expect(runningParams.get("addedFrom")).toBe(new Date(startedUnix * 1000).toISOString());
    expect(runningParams.get("addedTo")).toBe(new Date((updatedUnix + 1) * 1000).toISOString());
  });
});
