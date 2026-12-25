import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { describe, expect, it, vi } from "vitest";
import StorageHealthPage from "./StorageHealthPage";
import { api } from "../api/client";

vi.mock("../api/client", () => ({
  api: {
    getStorageHealth: vi.fn(),
    getStorageLocationStats: vi.fn(),
    deleteAgentTelemetry: vi.fn(),
    pruneCache: vi.fn(),
    putStorageLocation: vi.fn(),
    postRestart: vi.fn(),
  },
}));

function baseAgent(overrides: Partial<import("../api/types").AgentScratchHealth> = {}): import("../api/types").AgentScratchHealth {
  return {
    agentId: "workstation-macbook",
    label: "",
    clientVersion: "1.2.0",
    timestampUnix: Math.floor(Date.now() / 1000) - 120,
    mountPath: "/Volumes/ResolveScratch",
    totalBytes: 2000000000000,
    usedBytes: 1200000000000,
    freeBytes: 800000000000,
    mirrorsSizeBytes: 200000000000,
    renderCacheSizeBytes: 600000000000,
    proxiesSizeBytes: 300000000000,
    prunableBytes: 400000000000,
    lastPruneTimestampUnix: Math.floor(Date.now() / 1000) - 3600,
    lastReclaimedBytes: 150000000000,
    lastPruneDurationMs: 2400,
    prunedItemCounts: { mirrors: 12, renderCacheProjects: 4, proxies: 6 },
    isLowSpace: false,
    isCriticalSpace: false,
    isStale: false,
    ...overrides,
  };
}

function basePhone(overrides: Partial<import("../api/types").PhoneHealth> = {}): import("../api/types").PhoneHealth {
  const now = Math.floor(Date.now() / 1000);
  return {
    agentId: "pixel-9-anna",
    label: "Anna's Pixel",
    pairedAtUnix: now - 86400 * 30,
    lastSeenUnix: now - 120,
    lastUploadUnix: now - 3600,
    uploadCount: 42,
    isStale: false,
    telemetry: {
      timestampUnix: now - 120,
      reportedAtUnix: now - 120,
      totalBytes: 128 * 1024 ** 3,
      freeBytes: 20 * 1024 ** 3,
      usedBytes: 108 * 1024 ** 3,
      pendingQueueCount: 12,
      failedQueueCount: 2,
      backedUpBytes: 8 * 1024 ** 3,
      backedUpCount: 640,
      safeToFreeBytes: 6 * 1024 ** 3,
      safeToFreeCount: 500,
      batteryLevel: 80,
      isCharging: false,
      networkType: "wifi",
    },
    ...overrides,
  };
}

function baseLocation(overrides: Partial<import("../api/types").StorageLocationHealth> = {}) {
  return {
    id: 1,
    name: "Scratch Mount",
    rootPath: "/mnt/scratch",
    tier: "TIER1_LOCAL_SCRATCH" as const,
    readOnly: false,
    prunable: true,
    isActive: true,
    watch: true,
    sweep: false,
    sweepIntervalSecs: 300,
    cacheTtlHours: 24,
    writeSidecars: "off" as const,
    disabled: false,
    overriddenFields: [],
    nodeCount: 1500,
    totalBytes: 1000000000000,
    usedBytes: 400000000000,
    freeBytes: 600000000000,
    isDegraded: false,
    ...overrides,
  };
}

function baseStats(overrides: Partial<import("../api/types").StorageLocationStats> = {}): import("../api/types").StorageLocationStats {
  return {
    kinds: [
      { kind: "video", count: 2, bytes: 1024 },
      { kind: "photo", count: 10, bytes: 1024 },
      { kind: "raw", count: 4, bytes: 2048 },
    ],
    missing: { count: 0, bytes: 0 },
    trashed: { count: 0, bytes: 0 },
    largestFiles: [
      { nodeId: 7, fileName: "big.mov", bytes: 4000 },
      { nodeId: 8, fileName: "still.jpg", bytes: 800 },
    ],
    serverData: {
      databaseBytes: 2048,
      thumbnailBytes: 4096,
      thumbnailBytesAt: Math.floor(Date.now() / 1000) - 120,
    },
    ...overrides,
  };
}

// emptyQueues is the zeroed per-stage ingest shape, shared by the fixtures
// that do not exercise the queue cards.
function emptyQueues() {
  return {
    hash: { queued: 0, inFlight: 0, capacity: 0, workers: 0 },
    probe: { queued: 0, inFlight: 0, capacity: 0, workers: 0 },
    runningScanJobs: 0,
  };
}

function renderWithClient(ui: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const router = createMemoryRouter(
    [{ path: "*", element: ui }],
    { initialEntries: ["/storage-health"] },
  );
  const result = render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
  return { ...result, queryClient, router };
}

describe("StorageHealthPage", () => {
  it("renders storage location gauges and queue depth metrics", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [
        {
          id: 1,
          name: "Scratch Mount",
          rootPath: "/mnt/scratch",
          tier: "TIER1_LOCAL_SCRATCH",
          readOnly: false,
          prunable: true,
          isActive: true,
          watch: true,
          sweep: false,
          sweepIntervalSecs: 300,
          cacheTtlHours: 24,
          disabled: false,
          overriddenFields: [],
          nodeCount: 1500,
          totalBytes: 1000000000000,
          usedBytes: 400000000000,
          freeBytes: 600000000000,
          isDegraded: false,
          maxConcurrentReads: 2,
        },
        {
          id: 2,
          name: "Master Archive",
          rootPath: "/mnt/archive",
          tier: "TIER3_MASTER_ARCHIVE",
          readOnly: true,
          prunable: false,
          isActive: true,
          watch: false,
          sweep: false,
          sweepIntervalSecs: 0,
          cacheTtlHours: 0,
          disabled: false,
          overriddenFields: [],
          nodeCount: 0,
          totalBytes: 0,
          usedBytes: 0,
          freeBytes: 0,
          isDegraded: true,
          degradedMessage: "permission denied",
        },
      ],
      queues: {
        hash: { queued: 12, inFlight: 3, capacity: 64, workers: 4 },
        probe: { queued: 5, inFlight: 7, capacity: 32, workers: 6 },
        runningScanJobs: 1,
        hashBackfillBacklog: 8,
      },
    });

    renderWithClient(<StorageHealthPage />);

    await waitFor(() => {
      expect(screen.getByText("Storage Health")).toBeInTheDocument();
    });

    expect(screen.getByText("Scratch Mount")).toBeInTheDocument();
    expect(screen.getByText("TIER1_LOCAL_SCRATCH")).toBeInTheDocument();
    expect(screen.getByText("HEALTHY")).toBeInTheDocument();
    expect(screen.getByText("1,500")).toBeInTheDocument();

    expect(screen.getByText("Master Archive")).toBeInTheDocument();
    expect(screen.getByText("DEGRADED")).toBeInTheDocument();
    expect(screen.getByText("permission denied")).toBeInTheDocument();

    expect(screen.getByText("3")).toBeInTheDocument();
    expect(screen.getByText("12 / 64")).toBeInTheDocument();
    expect(screen.getByText("4")).toBeInTheDocument();
    expect(screen.getByText("1")).toBeInTheDocument();
    expect(screen.getByText("Hash Backfill Backlog")).toBeInTheDocument();
    expect(screen.getByText("8")).toBeInTheDocument();

    // The probe stage has its own pool depth after the hash/probe split --
    // a probe-bound scan must be visible here, not hidden behind an idle
    // hash pool.
    expect(screen.getByText("7")).toBeInTheDocument();
    expect(screen.getByText("5 / 32")).toBeInTheDocument();
    expect(screen.getByText("6")).toBeInTheDocument();

    // maxConcurrentReads: 2 is the cap the scan producer enforces for this
    // location.
    expect(screen.getByText("Max Concurrent Reads")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
  });

  it("shows watcher metrics and warnings for a watched location with an access failure", async () => {
    const watcherLastError = "watch /mnt/scratch/nested: too many open files";
    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [baseLocation({
        isDegraded: true,
        watcherBacklog: 12,
        watcherDroppedEvents: 4,
        watcherRestartCount: 2,
        watcherLastError,
        unwatchedDirectories: 3,
      })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);

    const accessWarning = (await screen.findByText("Location Access Failed")).parentElement;
    const statsRow = screen.getByText("Max Concurrent Reads").parentElement!.parentElement!;
    const backlog = within(statsRow).getByText("Watcher Backlog").parentElement!;
    const dropped = within(statsRow).getByText("Dropped Events").parentElement!;
    const restarts = within(statsRow).getByText("Watcher Restarts").parentElement!;
    expect(backlog).toHaveTextContent("12");
    expect(dropped).toHaveTextContent("4");
    expect(restarts).toHaveTextContent("2");
    const errorWarning = screen.getByText("Last Watcher Error").parentElement!;
    expect(within(errorWarning).getByText(watcherLastError)).toBeVisible();
    expect(screen.getByText("3 directories not watched (raise fs.inotify.max_user_watches)")).toBeVisible();
    expect(accessWarning).toHaveClass("bg-red-950/50");
    expect(errorWarning).toHaveClass("bg-red-950/50");
    expect(dropped).toHaveClass("bg-red-950/50");
  });

  it("renders zero counts without warnings when a watched location omits telemetry", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);

    const backlog = (await screen.findByText("Watcher Backlog")).parentElement!;
    const dropped = screen.getByText("Dropped Events").parentElement!;
    const restarts = screen.getByText("Watcher Restarts").parentElement!;
    expect(backlog).toHaveTextContent("0");
    expect(dropped).toHaveTextContent("0");
    expect(restarts).toHaveTextContent("0");
    expect(dropped).not.toHaveClass("bg-red-950/50");
    expect(screen.queryByText("Last Watcher Error")).not.toBeInTheDocument();
    expect(screen.queryByText(/not watched/)).not.toBeInTheDocument();
  });

  it("hides watcher metrics and warnings when watch is disabled", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [baseLocation({
        watch: false,
        watcherBacklog: 12,
        watcherDroppedEvents: 4,
        watcherRestartCount: 2,
        watcherLastError: "too many open files",
      })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);

    expect(await screen.findByText("Max Concurrent Reads")).toBeVisible();
    expect(screen.queryByText("Watcher Backlog")).not.toBeInTheDocument();
    expect(screen.queryByText("Dropped Events")).not.toBeInTheDocument();
    expect(screen.queryByText("Watcher Restarts")).not.toBeInTheDocument();
    expect(screen.queryByText("Last Watcher Error")).not.toBeInTheDocument();
    expect(screen.queryByText("too many open files")).not.toBeInTheDocument();
  });

  it("only shows the purge control on prunable locations", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [
        {
          id: 1, name: "Scratch Mount", rootPath: "/mnt/scratch", tier: "TIER1_LOCAL_SCRATCH",
          readOnly: false, prunable: true, isActive: true, watch: true, sweep: false, sweepIntervalSecs: 300,
          cacheTtlHours: 24, disabled: false, overriddenFields: [], nodeCount: 1, totalBytes: 100, usedBytes: 50,
          freeBytes: 50, isDegraded: false,
        },
        {
          id: 2, name: "Master Archive", rootPath: "/mnt/archive", tier: "TIER3_MASTER_ARCHIVE",
          readOnly: true, prunable: false, isActive: true, watch: false, sweep: false, sweepIntervalSecs: 0,
          cacheTtlHours: 0, disabled: false, overriddenFields: [], nodeCount: 0, totalBytes: 0, usedBytes: 0,
          freeBytes: 0, isDegraded: false,
        },
      ],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());

    expect(screen.getAllByRole("button", { name: /purge cache/i })).toHaveLength(1);
    // Locations without maxConcurrentReads are uncapped, and say so rather
    // than showing a bare 0 (both healthy locations here).
    expect(screen.getAllByText("Unlimited")).toHaveLength(2);
  });

  it("runs a dry-run plan then executes on confirm", async () => {
    // mockResolvedValue (not -Once): the purge mutation's onSuccess
    // invalidates ["storage-health"], triggering a refetch this test must
    // also satisfy, or TanStack Query surfaces "Query data cannot be
    // undefined" and the page renders its error state instead.
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [
        {
          id: 1, name: "Scratch Mount", rootPath: "/mnt/scratch", tier: "TIER1_LOCAL_SCRATCH",
          readOnly: false, prunable: true, isActive: true, watch: true, sweep: false, sweepIntervalSecs: 300,
          cacheTtlHours: 24, disabled: false, overriddenFields: [], nodeCount: 1, totalBytes: 100, usedBytes: 50,
          freeBytes: 50, isDegraded: false,
        },
      ],
      queues: emptyQueues(),
    });
    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: false,
      candidates: [
        { nodeId: 42, filePath: "/mnt/scratch/proxy.jpg", sizeBytes: 12345, purged: false },
        { nodeId: 43, filePath: "/mnt/scratch/proxy2.mov", sizeBytes: 2 * 1024 * 1024, purged: false },
      ],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: /purge cache/i }));
    await waitFor(() => expect(api.pruneCache).toHaveBeenCalledWith({ storageLocationId: 1 }));
    await waitFor(() => expect(screen.getByText(/2 files eligible/)).toBeInTheDocument());

    // The preview lists the actual files, not just a count.
    const fileList = screen.getByRole("list", { name: "Files to be purged" });
    expect(within(fileList).getByText("/mnt/scratch/proxy.jpg")).toBeInTheDocument();
    expect(within(fileList).getByText("12.1 KB")).toBeInTheDocument();
    expect(within(fileList).getByText("/mnt/scratch/proxy2.mov")).toBeInTheDocument();
    expect(within(fileList).getByText("2 MB")).toBeInTheDocument();

    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: true,
      candidates: [
        { nodeId: 42, filePath: "/mnt/scratch/proxy.jpg", sizeBytes: 12345, purged: true },
        { nodeId: 43, filePath: "/mnt/scratch/proxy2.mov", sizeBytes: 2 * 1024 * 1024, purged: true },
      ],
    });
    expect(screen.getByRole("button", { name: /confirm purge/i })).toHaveTextContent("Confirm Purge (2 files)");
    await userEvent.click(screen.getByRole("button", { name: /confirm purge/i }));
    // Execute is narrowed to exactly the previewed files.
    await waitFor(() =>
      expect(api.pruneCache).toHaveBeenCalledWith({ storageLocationId: 1, nodeIds: [42, 43], execute: true }),
    );
    await waitFor(() => expect(screen.getByText("Purged 2 files.")).toBeInTheDocument());
  });

  it("caps the purge preview list and says how many more there are", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ tier: "TIER1_LOCAL_SCRATCH", prunable: true })],
      queues: emptyQueues(),
    });
    const candidates = Array.from({ length: 205 }, (_, i) => ({
      nodeId: i + 1,
      filePath: `/mnt/scratch/proxy-${i + 1}.jpg`,
      sizeBytes: 10,
      purged: false,
    }));
    vi.mocked(api.pruneCache).mockResolvedValueOnce({ executed: false, candidates });

    renderWithClient(<StorageHealthPage />);
    await userEvent.click(await screen.findByRole("button", { name: /purge cache/i }));
    await waitFor(() => expect(screen.getByText(/205 files eligible/)).toBeInTheDocument());

    const fileList = screen.getByRole("list", { name: "Files to be purged" });
    expect(within(fileList).getByText("/mnt/scratch/proxy-200.jpg")).toBeInTheDocument();
    expect(within(fileList).queryByText("/mnt/scratch/proxy-201.jpg")).not.toBeInTheDocument();
    expect(within(fileList).getAllByRole("listitem")).toHaveLength(200);
    // Outside the scroll box, so it is visible without scrolling.
    expect(within(fileList).queryByText(/and 5 more/)).not.toBeInTheDocument();
    expect(screen.getByText(/and 5 more/)).toBeInTheDocument();
    // The confirm button counts the whole plan, not just the rows shown.
    expect(screen.getByRole("button", { name: /confirm purge/i })).toHaveTextContent("205 files");
  });

  it("labels the confirm button with a singular count for a one-file plan", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ tier: "TIER1_LOCAL_SCRATCH", prunable: true })],
      queues: emptyQueues(),
    });
    vi.mocked(api.pruneCache).mockResolvedValueOnce({
      executed: false,
      candidates: [{ nodeId: 7, filePath: "/mnt/scratch/one.jpg", sizeBytes: 10, purged: false }],
    });

    renderWithClient(<StorageHealthPage />);
    await userEvent.click(await screen.findByRole("button", { name: /purge cache/i }));
    expect(await screen.findByRole("button", { name: /confirm purge/i })).toHaveTextContent("Confirm Purge (1 file)");
  });

  it("shows a DISABLED badge independently of INACTIVE", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ disabled: true, isActive: true })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());

    expect(screen.getByText("DISABLED")).toBeInTheDocument();
    expect(screen.queryByText("INACTIVE")).not.toBeInTheDocument();
  });

  it("opens an inline edit form and saves only the fields that changed", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });
    vi.mocked(api.putStorageLocation).mockResolvedValueOnce({ ok: true });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    const nameInput = screen.getByDisplayValue("Scratch Mount");
    await userEvent.clear(nameInput);
    await userEvent.type(nameInput, "Renamed");

    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(api.putStorageLocation).toHaveBeenCalledWith(1, { set: { name: "Renamed" } }),
    );
  });

  it("asks for confirmation before switching a location to merge", async () => {
    const user = userEvent.setup();
    vi.mocked(api.putStorageLocation).mockClear();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ writeSidecars: "create" })],
      queues: emptyQueues(),
    });
    vi.mocked(api.putStorageLocation).mockResolvedValueOnce({ ok: true });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Edit" }));

    const select = screen.getByLabelText("Sidecar write-back");
    await user.selectOptions(select, "merge");

    // The choice is staged, not applied: the dialog explains what merge
    // does to another tool's sidecar.
    expect(await screen.findByRole("dialog", { name: "Use merge mode?" })).toBeInTheDocument();
    expect((select as HTMLSelectElement).value).toBe("create");

    await user.click(screen.getByRole("button", { name: "Use merge" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect((select as HTMLSelectElement).value).toBe("merge");

    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.putStorageLocation).toHaveBeenCalledWith(1, { set: { writeSidecars: "merge" } }),
    );
  });

  it("leaves the sidecar mode unchanged when the merge confirmation is cancelled", async () => {
    const user = userEvent.setup();
    vi.mocked(api.putStorageLocation).mockClear();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ writeSidecars: "off" })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Edit" }));

    const select = screen.getByLabelText("Sidecar write-back");
    await user.selectOptions(select, "merge");
    await screen.findByRole("dialog", { name: "Use merge mode?" });
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    expect((select as HTMLSelectElement).value).toBe("off");
    // Nothing was staged, so saving would not send a writeSidecars change.
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(api.putStorageLocation).not.toHaveBeenCalled();
  });

  it("disables the sidecar mode on a read-only location and says why", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ readOnly: true, tier: "TIER3_MASTER_ARCHIVE", prunable: false })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Edit" }));

    expect(screen.getByLabelText("Sidecar write-back")).toBeDisabled();
    expect(screen.getByText("Read-only locations never write sidecars.")).toBeInTheDocument();
  });

  it("disables the sidecar mode on a virtual location and says why", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ readOnly: true, isVirtual: true, tier: "TIER0_LOCAL_STAGING", prunable: false })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Edit" }));

    expect(screen.getByLabelText("Sidecar write-back")).toBeDisabled();
    expect(screen.getByText("Virtual locations never write sidecars.")).toBeInTheDocument();
  });

  it("describes the watch, sweep and interval controls", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ tier: "TIER2_EXPORTS", prunable: false })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await user.click(await screen.findByRole("button", { name: "Edit" }));

    expect(screen.getByRole("switch", { name: "Watch for changes" })).toHaveAccessibleDescription(
      "Picks up new and changed files within seconds, as they happen. Use it for local disks; it misses changes on network shares (SMB/NFS).",
    );
    expect(screen.getByRole("switch", { name: "Periodic sweep" })).toHaveAccessibleDescription(
      "Checks the whole location for changes every sweep interval. Use it for network shares, where watching doesn't work. Turn on one of the two, not both.",
    );
    expect(screen.getByLabelText("Sweep interval (seconds)")).toHaveAccessibleDescription(
      "How often a periodic sweep runs. 0 uses the default of 600 (10 minutes).",
    );
  });

  it.each([
    ["Tier 3", { tier: "TIER3_MASTER_ARCHIVE" as const }],
    ["virtual", { tier: "TIER0_LOCAL_STAGING" as const, isVirtual: true }],
  ])("disables watch and sweep on a %s location and says why", async (_, overrides) => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ ...overrides, prunable: false, sweep: true, overriddenFields: ["sweep"] })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await user.click(await screen.findByRole("button", { name: "Edit" }));

    const reason = "Not used on the archive: it is never watched or swept. Run a scan to pick up changes.";
    for (const name of ["Watch for changes", "Periodic sweep"]) {
      const toggle = screen.getByRole("switch", { name });
      expect(toggle).toBeDisabled();
      expect(toggle).toHaveAccessibleDescription(reason);
    }
    const interval = screen.getByLabelText("Sweep interval (seconds)");
    expect(interval).toBeDisabled();
    expect(interval).toHaveAccessibleDescription(reason);
    // The override stays visible and clearable; no work is done twice here.
    expect(screen.getByRole("switch", { name: "Periodic sweep" })).toBeChecked();
    expect(screen.getByRole("button", { name: "Reset to config" })).toBeEnabled();
    expect(screen.queryByText("Watching and sweeping the same location does the work twice.")).not.toBeInTheDocument();
  });

  it("still saves an archive location whose configured sweep interval is negative", async () => {
    const user = userEvent.setup();
    vi.mocked(api.putStorageLocation).mockClear();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ tier: "TIER3_MASTER_ARCHIVE", prunable: false, sweepIntervalSecs: -1 })],
      queues: emptyQueues(),
    });
    vi.mocked(api.putStorageLocation).mockResolvedValueOnce({ ok: true });

    renderWithClient(<StorageHealthPage />);
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByLabelText("Name"), " 2");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(api.putStorageLocation).toHaveBeenCalledWith(1, { set: { name: "Scratch Mount 2" } }),
    );
  });

  it("notes that watching and sweeping together does the work twice", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ watch: true, sweep: false })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const note = "Watching and sweeping the same location does the work twice.";
    expect(screen.queryByText(note)).not.toBeInTheDocument();

    await user.click(screen.getByRole("switch", { name: "Periodic sweep" }));
    expect(screen.getByText(note)).toBeInTheDocument();

    await user.click(screen.getByRole("switch", { name: "Watch for changes" }));
    expect(screen.queryByText(note)).not.toBeInTheDocument();
  });

  it("only offers Reset to config when the location has a live override", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ overriddenFields: ["sweep"] })],
      queues: emptyQueues(),
    });
    vi.mocked(api.putStorageLocation).mockResolvedValueOnce({ ok: true });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));

    await userEvent.click(screen.getByRole("button", { name: "Reset to config" }));
    await waitFor(() =>
      expect(api.putStorageLocation).toHaveBeenCalledWith(1, { unset: ["sweep"] }),
    );
  });

  it("does not show Reset to config on a location with no override", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));

    expect(screen.queryByRole("button", { name: "Reset to config" })).not.toBeInTheDocument();
  });

  it("disabling a location is a separate, immediate action from Save", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ disabled: false })],
      queues: emptyQueues(),
    });
    vi.mocked(api.putStorageLocation).mockResolvedValueOnce({ ok: true });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));

    await userEvent.click(screen.getByRole("button", { name: "Disable location" }));
    await waitFor(() =>
      expect(api.putStorageLocation).toHaveBeenCalledWith(1, { set: { enabled: false } }),
    );
  });

  // Hermes review finding on PR #282: Enable/Disable fires its own PUT with
  // only {enabled}, which would silently drop an unsaved edit to one of the
  // other five fields sitting in the same form.
  it("disables the Enable/Disable action while the batched form has unsaved edits", async () => {
    // No clearMocks/resetMocks config for this suite; putStorageLocation's
    // call count otherwise accumulates across every test in this file.
    vi.mocked(api.putStorageLocation).mockClear();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ disabled: false })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));

    const nameInput = screen.getByDisplayValue("Scratch Mount");
    await userEvent.type(nameInput, " Renamed");

    expect(screen.getByRole("button", { name: "Disable location" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Disable location" }));
    expect(api.putStorageLocation).not.toHaveBeenCalled();
  });

  // useStorageHealth polls every 10s and useEventStream invalidates it on
  // every SSE nudge, so a background refetch landing while the edit form is
  // open must not clobber an in-progress edit -- the same
  // baseline-resync-during-render hazard Hermes filed CHANGES_REQUESTED on
  // for SettingsFieldEditor in PR3, pinned here for StorageLocationEditForm.
  it("keeps an in-progress draft when a background refetch returns unchanged data", async () => {
    // No clearMocks/resetMocks config for this suite, so call counts
    // otherwise accumulate across every test in this file.
    vi.mocked(api.getStorageHealth).mockClear();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });

    const { queryClient } = renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    const nameInput = screen.getByDisplayValue("Scratch Mount");
    await userEvent.clear(nameInput);
    await userEvent.type(nameInput, "Draft In Progress");

    // Simulate the 10s poll / SSE-nudge refetch landing mid-edit with
    // identical server data -- invalidateQueries awaits the refetch of any
    // active query by default, so no extra waitFor is needed here.
    await queryClient.invalidateQueries({ queryKey: ["storage-health"] });
    expect(api.getStorageHealth).toHaveBeenCalledTimes(2);

    expect(screen.getByDisplayValue("Draft In Progress")).toBeInTheDocument();
  });

  // Store.PendingRestart() (SettingsPage's banner) never sees
  // storage-location overrides -- see AGENTS.md's storageLocation.<rootPath>.*
  // invariant -- so this page's own restart button is the only affordance
  // an operator gets after a location-only edit. It must therefore be
  // gated on the server's pendingRestart, not always shown.
  it("shows a restart-to-apply button only when a location has a pending override", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ overriddenFields: [] })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());

    expect(screen.queryByRole("button", { name: "Restart to apply" })).not.toBeInTheDocument();
  });

  it("fires the restart request after confirming the restart-to-apply button", async () => {
    const user = userEvent.setup();
    vi.mocked(api.postRestart).mockClear();
    vi.mocked(api.postRestart).mockResolvedValue({ ok: true });
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ overriddenFields: ["watch"], pendingRestart: true })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);

    const restartButton = await screen.findByRole("button", { name: "Restart to apply" });
    await user.click(restartButton);
    await user.click(await screen.findByRole("button", { name: "Restart" }));

    await waitFor(() => {
      expect(api.postRestart).toHaveBeenCalledTimes(1);
    });
  });

  it("renders empty state when no workstation agents are reporting", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Workstation Scratch Storage (Tier 1)")).toBeInTheDocument());

    expect(screen.getByText("No workstation agents reporting scratch telemetry yet.")).toBeInTheDocument();
  });

  it("renders connected workstation scratch storage card with capacity, breakdown, and prune statistics", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [baseAgent()],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("workstation-macbook")).toBeInTheDocument());

    expect(screen.getByText("v1.2.0")).toBeInTheDocument();
    expect(screen.getByText("TIER1_SCRATCH")).toBeInTheDocument();
    expect(screen.getByText("/Volumes/ResolveScratch")).toBeInTheDocument();
    expect(screen.getAllByText("HEALTHY").length).toBe(2);

    // Storage breakdown
    expect(screen.getByText("Render Cache")).toBeInTheDocument();
    expect(screen.getByText("Ingest Mirrors")).toBeInTheDocument();
    expect(screen.getByText("Proxies")).toBeInTheDocument();
    expect(screen.getByText("Prunable")).toBeInTheDocument();

    // Prune statistics
    expect(screen.getByText("Pruning Run Statistics")).toBeInTheDocument();
    expect(screen.getByText("12 mirrors")).toBeInTheDocument();
    expect(screen.getByText("4 renderCacheProjects")).toBeInTheDocument();
    expect(screen.getByText("6 proxies")).toBeInTheDocument();
  });

  it("renders low space and critical space warnings on workstation cards", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [
        baseAgent({ agentId: "agent-low", isLowSpace: true, isCriticalSpace: false }),
        baseAgent({ agentId: "agent-critical", isLowSpace: true, isCriticalSpace: true }),
      ],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("agent-low")).toBeInTheDocument());

    expect(screen.getByText("LOW SPACE")).toBeInTheDocument();
    expect(screen.getByText("CRITICAL SPACE")).toBeInTheDocument();
    expect(screen.getByText(/Critical low scratch storage space/)).toBeInTheDocument();
  });

  it("renders every field of a reporting phone, keyed by its pairing label", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
      phones: [basePhone()],
    });

    renderWithClient(<StorageHealthPage />);
    const card = await screen.findByTestId("phone-card");
    expect(screen.getByRole("heading", { name: "Phones" })).toBeInTheDocument();
    expect(within(card).getByRole("heading", { name: "Anna's Pixel" })).toBeInTheDocument();
    expect(within(card).getByText("pixel-9-anna")).toBeInTheDocument();
    expect(within(card).getByText("2m ago")).toBeInTheDocument(); // last seen
    expect(within(card).getByText("1h ago")).toBeInTheDocument(); // last upload
    expect(within(card).getByText(/42 uploads/)).toBeInTheDocument();
    expect(within(card).getByText(/12 pending/)).toBeInTheDocument();
    expect(within(card).getByText(/2 failed/)).toBeInTheDocument();
    expect(within(card).getByText(/20 GB free/)).toBeInTheDocument();
    expect(within(card).getByText(/of 128 GB/)).toBeInTheDocument();
    expect(card).toHaveTextContent("8 GB in 640 items backed up, 6 GB in 500 items safe to free");
    expect(card).toHaveTextContent("Battery 80% · Wi-Fi");
    expect(within(card).queryByTestId("phone-waiting")).not.toBeInTheDocument();
    expect(within(card).queryByText("STALE")).not.toBeInTheDocument();
    expect(within(card).queryByText("NOT REPORTED")).not.toBeInTheDocument();
  });

  it("shows only last seen and last upload for a phone that never reported", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
      phones: [basePhone({ telemetry: undefined, lastSeenUnix: 0, lastUploadUnix: 0, uploadCount: 0 })],
    });

    renderWithClient(<StorageHealthPage />);
    const card = await screen.findByTestId("phone-card");
    expect(within(card).getByText("NOT REPORTED")).toBeInTheDocument();
    expect(within(card).getByText("Last seen")).toBeInTheDocument();
    expect(within(card).getByText("Last upload")).toBeInTheDocument();
    expect(within(card).getAllByText("never")).toHaveLength(2);
    expect(within(card).queryByText("Queue")).not.toBeInTheDocument();
    expect(within(card).queryByText("Space")).not.toBeInTheDocument();
    expect(card).not.toHaveTextContent("backed up");
  });

  it("flags a phone with no report for 24 hours as stale", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
      phones: [basePhone({ isStale: true })],
    });

    renderWithClient(<StorageHealthPage />);
    const card = await screen.findByTestId("phone-card");
    expect(within(card).getByText("STALE")).toBeInTheDocument();
  });

  it.each([
    ["cellular, battery fine", { networkType: "cellular" as const }, "Waiting for Wi-Fi"],
    ["offline, battery fine", { networkType: "none" as const }, "Waiting for Wi-Fi"],
    ["Wi-Fi, low battery, unplugged", { batteryLevel: 10 }, "Waiting for charger"],
    ["cellular and low battery", { networkType: "cellular" as const, batteryLevel: 10 }, "Waiting for Wi-Fi / charger"],
  ])("derives the waiting line from battery and network: %s", async (_name, patch, expected) => {
    const base = basePhone();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
      phones: [basePhone({ telemetry: { ...base.telemetry!, ...patch } })],
    });

    renderWithClient(<StorageHealthPage />);
    expect(await screen.findByTestId("phone-waiting")).toHaveTextContent(expected);
  });

  it("does not claim the phone is waiting when it is charging or its queue is empty", async () => {
    const base = basePhone();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
      phones: [
        basePhone({ agentId: "a", telemetry: { ...base.telemetry!, batteryLevel: 5, isCharging: true } }),
        basePhone({ agentId: "b", telemetry: { ...base.telemetry!, networkType: "none", pendingQueueCount: 0 } }),
      ],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getAllByTestId("phone-card")).toHaveLength(2));
    expect(screen.queryByTestId("phone-waiting")).not.toBeInTheDocument();
  });

  it("omits the Phones section when no phone is paired", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
      phones: [],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("No workstation agents reporting scratch telemetry yet.")).toBeInTheDocument());
    expect(screen.queryByRole("heading", { name: "Phones" })).not.toBeInTheDocument();
  });

  it("renders stale badge on offline workstation agents", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [baseAgent({ agentId: "agent-stale", isStale: true })],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("agent-stale")).toBeInTheDocument());

    expect(screen.getByText("STALE")).toBeInTheDocument();
  });

  async function openDismissDialog() {
    const user = userEvent.setup();
    vi.mocked(api.deleteAgentTelemetry).mockReset();
    vi.mocked(api.deleteAgentTelemetry).mockResolvedValue({ ok: true });
    // The agent stays in the response after the DELETE, so a closed dialog
    // is the component's doing and not the card unmounting.
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [baseAgent({ agentId: "agent-to-dismiss" })],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("agent-to-dismiss")).toBeInTheDocument());

    const dismissBtn = screen.getByRole("button", { name: "Dismiss" });
    await user.click(dismissBtn);
    const dialog = screen.getByRole("dialog", { name: "Dismiss agent-to-dismiss?" });
    return { user, dismissBtn, dialog };
  }

  it("asks in a dialog before dismissing a workstation", async () => {
    const { dialog } = await openDismissDialog();

    expect(
      within(dialog).getByText(
        "Removes this workstation's scratch storage report from this page. Nothing on the workstation is deleted, and it isn't unpaired. If it's still running, it reappears the next time it reports.",
      ),
    ).toBeInTheDocument();
    expect(api.deleteAgentTelemetry).not.toHaveBeenCalled();
  });

  it("dismisses the workstation on confirm and closes the dialog", async () => {
    const { user, dialog } = await openDismissDialog();

    await user.click(within(dialog).getByRole("button", { name: "Dismiss" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(api.deleteAgentTelemetry).toHaveBeenCalledTimes(1);
    expect(api.deleteAgentTelemetry).toHaveBeenCalledWith("agent-to-dismiss");
  });

  it("shows the pending label while the dismiss request runs", async () => {
    const { user, dialog } = await openDismissDialog();
    vi.mocked(api.deleteAgentTelemetry).mockReturnValue(new Promise(() => {}));

    await user.click(within(dialog).getByRole("button", { name: "Dismiss" }));

    expect(await within(dialog).findByRole("button", { name: "Dismissing…" })).toBeDisabled();
  });

  it.each([
    ["Cancel", (user: ReturnType<typeof userEvent.setup>) => user.click(screen.getByRole("button", { name: "Cancel" }))],
    ["Escape", (user: ReturnType<typeof userEvent.setup>) => user.keyboard("{Escape}")],
    [
      "a click outside",
      (user: ReturnType<typeof userEvent.setup>) => user.click(screen.getByRole("dialog").parentElement!),
    ],
  ])("closes the dismiss dialog on %s without a request", async (_name, close) => {
    const { user, dismissBtn } = await openDismissDialog();

    await close(user);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(dismissBtn).toHaveFocus();
    expect(api.deleteAgentTelemetry).not.toHaveBeenCalled();
  });

  it("keeps the dismiss dialog open with the error when the request fails", async () => {
    const { user, dismissBtn, dialog } = await openDismissDialog();
    vi.mocked(api.deleteAgentTelemetry).mockRejectedValue(new Error("database is locked"));

    await user.click(within(dialog).getByRole("button", { name: "Dismiss" }));

    expect(await within(dialog).findByText("Failed to dismiss: database is locked")).toBeInTheDocument();
    expect(dialog).toBeInTheDocument();

    // Reopening starts clean.
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await user.click(dismissBtn);
    expect(screen.queryByText(/Failed to dismiss/)).not.toBeInTheDocument();
  });

  it("renders every scratch card with TIER1_SCRATCH badge regardless of agent id", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [baseAgent({ agentId: "pixel-9-pro", clientVersion: "2.0.0" })],
    });

    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("pixel-9-pro")).toBeInTheDocument());

    expect(screen.getByText("TIER1_SCRATCH")).toBeInTheDocument();
    expect(screen.getByText("v2.0.0")).toBeInTheDocument();
  });

  it("shows the pairing label as the heading and the agent id below it", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [baseAgent({ agentId: "dev-7e991d55", label: "macbook" })],
    });

    renderWithClient(<StorageHealthPage />);
    const heading = await screen.findByRole("heading", { name: "macbook" });
    expect(heading).toBeInTheDocument();
    expect(screen.getByText("dev-7e991d55")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(await screen.findByRole("dialog", { name: "Dismiss macbook?" })).toBeInTheDocument();
  });

  it("shows 'No local edit drive set' and no capacity badge when mountPath is empty and totalBytes is 0", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [
        baseAgent({
          agentId: "dev-nolocal",
          label: "windows-pc",
          mountPath: "",
          totalBytes: 0,
          usedBytes: 0,
          freeBytes: 0,
        }),
      ],
    });

    renderWithClient(<StorageHealthPage />);
    const heading = await screen.findByRole("heading", { name: "windows-pc" });
    const card = heading.closest("div.rounded-lg") as HTMLElement;
    expect(within(card).getByText("No local edit drive set")).toBeInTheDocument();
    expect(within(card).queryByText(/Capacity Used:/)).not.toBeInTheDocument();
    expect(within(card).queryByText("HEALTHY")).not.toBeInTheDocument();
    expect(within(card).queryByText("LOW SPACE")).not.toBeInTheDocument();
    expect(within(card).queryByText("CRITICAL SPACE")).not.toBeInTheDocument();
  });

  it("renders unreported pairings under 'Paired, not reported yet'", async () => {
    const now = Math.floor(Date.now() / 1000);
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
      agents: [],
      phones: [],
      unreported: [
        {
          agentId: "dev-desk1234",
          label: "desktop",
          pairedAtUnix: now - 3600,
          lastSeenUnix: now - 30,
          lastUploadUnix: now - 60,
          uploadCount: 3,
        },
      ],
    });

    renderWithClient(<StorageHealthPage />);
    const section = await screen.findByRole("region", { name: "Paired, not reported yet" });
    expect(within(section).getByText("desktop")).toBeInTheDocument();
    expect(within(section).getByText("dev-desk1234")).toBeInTheDocument();
    expect(within(section).getByText("NOT REPORTED")).toBeInTheDocument();
    expect(within(section).getByText(/appears under workstations or phones once it sends its first status report/i)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Phones" })).not.toBeInTheDocument();
  });

  it("guards against accidental navigation when a storage location has unsaved edits", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [baseLocation({ id: 1, name: "Scratch Mount" })],
      queues: emptyQueues(),
      agents: [],
    });

    const { router } = renderWithClient(<StorageHealthPage />);
    expect(await screen.findByText("Scratch Mount")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Edit" }));
    const nameInput = screen.getByDisplayValue("Scratch Mount");
    await user.type(nameInput, " Modified");

    await router.navigate("/other-page");

    expect(await screen.findByText("Unsaved Changes")).toBeInTheDocument();
    expect(screen.getByText("You have unsaved changes. Leave without saving?")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Stay" }));
    await waitFor(() => {
      expect(screen.queryByText("Unsaved Changes")).not.toBeInTheDocument();
    });
  });

  it("renders virtual storage location with VIRTUAL badge and namespace description", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [
        baseLocation({
          id: 2,
          name: "Staging Namespace",
          rootPath: "/storage/staging",
          tier: "TIER0_LOCAL_STAGING",
          readOnly: true,
          isVirtual: true,
          nodeCount: 42,
        }),
      ],
      queues: emptyQueues(),
      agents: [],
    });

    renderWithClient(<StorageHealthPage />);
    expect(await screen.findByText("Staging Namespace")).toBeInTheDocument();

    expect(screen.getByText("VIRTUAL")).toBeInTheDocument();
    expect(screen.getByText("READ-ONLY")).toBeInTheDocument();
    expect(screen.getByText(/Virtual staging namespace for offline agent ingest/)).toBeInTheDocument();
    expect(screen.getByText("42")).toBeInTheDocument();
    expect(screen.getByText("branchDAM Files")).toBeInTheDocument();
  });
});

describe("StorageHealthPage: location share and details", () => {
  it("splits the capacity bar into branchDAM, other files and free space", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ totalBytes: 1000, usedBytes: 400, freeBytes: 500, indexedBytes: 100 })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);

    const legend = "branchDAM files on disk 100 B · Other files 300 B · Free 600 B";
    const bar = await screen.findByRole("img", { name: legend });
    expect(screen.getByText(legend)).toBeInTheDocument();
    const [branch, other] = bar.querySelectorAll("div");
    expect(branch).toHaveClass("bg-indigo-500");
    expect(branch).toHaveStyle({ width: "10%" });
    expect(other).toHaveClass("bg-neutral-500");
    expect(other).toHaveStyle({ width: "30%" });
    expect(screen.getByText("branchDAM Files").parentElement).toHaveTextContent("100 B");
    // freeBytes is st_bavail; the legend's Free is the empty track (total − used).
    expect(screen.getByText("Free Space").parentElement).toHaveTextContent("500 B");
    expect(screen.getByText("Indexed Nodes").parentElement!.parentElement).toHaveClass("sm:grid-cols-4");
  });

  it("caps the branchDAM segment at used space when indexed bytes are larger", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ totalBytes: 1000, usedBytes: 400, freeBytes: 600, indexedBytes: 900 })],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);

    const legend = "branchDAM files on disk 400 B · Other files 0 B · Free 600 B";
    const bar = await screen.findByRole("img", { name: legend });
    const [branch, other] = bar.querySelectorAll("div");
    expect(branch).toHaveStyle({ width: "40%" });
    expect(other).toHaveStyle({ width: "0%" });
  });

  it("colours the capacity line amber above 75% and red above 90%", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [
        baseLocation({ id: 1, name: "Amber Mount", totalBytes: 1000, usedBytes: 800, freeBytes: 200 }),
        baseLocation({ id: 2, name: "Red Mount", rootPath: "/mnt/red", totalBytes: 1000, usedBytes: 950, freeBytes: 50 }),
      ],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);

    expect(await screen.findByText("Capacity Used: 80%")).toHaveClass("text-amber-400");
    expect(screen.getByText("Capacity Used: 95%")).toHaveClass("text-red-400");
    expect(screen.getByText("Capacity Used: 80%")).not.toHaveClass("text-red-400");
  });

  it("shows In Trash only when trashed bytes are above zero", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [baseLocation({ trashedBytes: 0 })],
      queues: emptyQueues(),
    });
    const { unmount } = renderWithClient(<StorageHealthPage />);
    expect(await screen.findByText("branchDAM Files")).toBeInTheDocument();
    expect(screen.queryByText("In Trash")).not.toBeInTheDocument();
    unmount();

    vi.mocked(api.getStorageHealth).mockResolvedValueOnce({
      locations: [baseLocation({ trashedBytes: 2048 })],
      queues: emptyQueues(),
    });
    renderWithClient(<StorageHealthPage />);
    expect((await screen.findByText("In Trash")).parentElement).toHaveTextContent("2 KB");
  });

  it("fetches location stats once, only after Details is opened", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageLocationStats).mockClear();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });
    vi.mocked(api.getStorageLocationStats).mockResolvedValue(baseStats());

    renderWithClient(<StorageHealthPage />);
    expect(await screen.findByRole("button", { name: "Details" })).toBeInTheDocument();
    expect(api.getStorageLocationStats).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Details" }));

    const dialog = await screen.findByRole("dialog", { name: "Scratch Mount details" });
    await waitFor(() => expect(api.getStorageLocationStats).toHaveBeenCalledTimes(1));
    expect(api.getStorageLocationStats).toHaveBeenCalledWith(1);

    expect(within(dialog).getByRole("row", { name: /Photos/ })).toHaveTextContent("10");
    expect(within(dialog).getByRole("row", { name: /Photos/ })).toHaveTextContent("1 KB");
    expect(within(dialog).getByRole("row", { name: /RAW photos/ })).toHaveTextContent("4");
    expect(within(dialog).getByRole("row", { name: /Videos/ })).toHaveTextContent("2");
    expect(within(dialog).getByRole("row", { name: /Total/ })).toHaveTextContent("16");
    expect(within(dialog).getByRole("row", { name: /Total/ })).toHaveTextContent("4 KB");
    expect(within(dialog).getByRole("link", { name: "big.mov" })).toHaveAttribute("href", "/assets/7");
    expect(within(dialog).getByRole("link", { name: "still.jpg" })).toHaveAttribute("href", "/assets/8");
    expect(within(dialog).getByText("branchDAM data on this server")).toBeInTheDocument();
    expect(within(dialog).getByText("Shared by all locations")).toBeInTheDocument();
    expect(within(dialog).getByText("Database").parentElement).toHaveTextContent("2 KB");
    expect(within(dialog).getByText("Thumbnails").parentElement).toHaveTextContent("4 KB");
    expect(within(dialog).getByText(/measured 2m ago/)).toBeInTheDocument();
    expect(within(dialog).queryByText(/Indexed but not found on disk/)).not.toBeInTheDocument();
    expect(within(dialog).queryByText(/^Trashed:/)).not.toBeInTheDocument();
  });

  it("retries a failed stats fetch", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageLocationStats).mockClear();
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });
    vi.mocked(api.getStorageLocationStats).mockRejectedValueOnce(new Error("stats down"));

    renderWithClient(<StorageHealthPage />);
    await user.click(await screen.findByRole("button", { name: "Details" }));

    const dialog = await screen.findByRole("dialog", { name: "Scratch Mount details" });
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Couldn't load library stats.");
    vi.mocked(api.getStorageLocationStats).mockResolvedValueOnce(baseStats({
      missing: { count: 2, bytes: 512 },
      trashed: { count: 1, bytes: 256 },
    }));
    await user.click(within(dialog).getByRole("button", { name: "Retry" }));

    expect(await within(dialog).findByRole("row", { name: /Photos/ })).toBeInTheDocument();
    expect(api.getStorageLocationStats).toHaveBeenCalledTimes(2);
    expect(within(dialog).getByText(/Indexed but not found on disk/)).toHaveTextContent("2 files");
    expect(within(dialog).getByText(/^Trashed:/)).toHaveTextContent("1 file");
  });

  it("keeps a dirty edit draft open when Details is opened", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getStorageLocationStats).mockResolvedValue(baseStats());
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });

    renderWithClient(<StorageHealthPage />);
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const nameInput = screen.getByLabelText("Name");
    await user.clear(nameInput);
    await user.type(nameInput, "Draft In Progress");

    await user.click(screen.getByRole("button", { name: "Details" }));

    expect(await screen.findByRole("dialog", { name: "Scratch Mount details" })).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("Draft In Progress");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });
});

describe("StorageHealthPage: pending restart", () => {
  it("clears the PENDING RESTART chip once the restart has applied the override", async () => {
    // After a restart the override is still there (overriddenFields), but
    // nothing is pending any more: no chip, no restart button.
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ overriddenFields: ["sweep"], pendingRestart: false })],
      queues: emptyQueues(),
    });
    renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByText("Scratch Mount")).toBeInTheDocument());

    expect(screen.queryByText("PENDING RESTART")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restart to apply" })).not.toBeInTheDocument();
  });

  it("shows the chip and restart button while an edit awaits a restart", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation({ overriddenFields: ["sweep"], pendingRestart: true })],
      queues: emptyQueues(),
    });
    renderWithClient(<StorageHealthPage />);

    expect(await screen.findByText("PENDING RESTART")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Restart to apply" })).toBeInTheDocument();
  });

  it("uses the full available width without a max-w-6xl cap on its root", async () => {
    vi.mocked(api.getStorageHealth).mockResolvedValue({
      locations: [baseLocation()],
      queues: emptyQueues(),
    });
    const { container } = renderWithClient(<StorageHealthPage />);
    await waitFor(() => expect(screen.getByRole("heading", { name: "Storage Health" })).toBeInTheDocument());
    expect(container.firstElementChild).not.toHaveClass("max-w-6xl");
  });
});
