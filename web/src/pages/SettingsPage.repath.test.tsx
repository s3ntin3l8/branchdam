import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { settingsRoute } from "../router";
import { ThemeProvider } from "../components/theme/ThemeProvider";
import { api, ApiError } from "../api/client";
import type { RepathPlanResponse, RepathStatus, SettingsResponse, StorageLocation } from "../api/types";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      config: vi.fn().mockResolvedValue({ version: "v1" }),
      getSettings: vi.fn(),
      immichPeopleStatus: vi.fn().mockResolvedValue({ configured: false, running: false, lastStartedAt: 0, lastFinishedAt: 0, lastError: "", imported: 0, unmatched: 0 }),
      putSettings: vi.fn(),
      postRestart: vi.fn(),
      retryFailedThumbnails: vi.fn(),
      runCaptureTimezoneBackfill: vi.fn(),
      me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true }),
      revertAssistantTags: vi.fn(),
      listPlaces: vi.fn().mockResolvedValue({ places: [] }),
      getCameras: vi.fn().mockResolvedValue({ cameras: [] }),
      listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
      listTagRules: vi.fn().mockResolvedValue({ rules: [] }),
      listStorageLocations: vi.fn(),
      planRepath: vi.fn(),
      applyRepath: vi.fn(),
      getRepathStatus: vi.fn(),
    },
  };
});

const emptySettings: SettingsResponse = {
  fields: [],
  pendingRestart: [],
  secretsAvailable: true,
};

const idleStatus: RepathStatus = {
  running: false,
  total: 0,
  moved: 0,
  skipped: 0,
  skippedItems: [],
};

const writableArchive: StorageLocation = {
  id: 3,
  name: "Main Archive",
  rootPath: "/archive/main",
  tier: "TIER3_MASTER_ARCHIVE",
  readOnly: false,
  prunable: false,
};

const readOnlyArchive: StorageLocation = {
  id: 4,
  name: "Cold Archive",
  rootPath: "/archive/cold",
  tier: "TIER3_MASTER_ARCHIVE",
  readOnly: true,
  prunable: false,
};

const scratchTier1: StorageLocation = {
  id: 1,
  name: "Scratch",
  rootPath: "/scratch",
  tier: "TIER1_LOCAL_SCRATCH",
  readOnly: false,
  prunable: true,
};

function renderSettings() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter([settingsRoute], {
    initialEntries: ["/settings/ingest"],
  });
  return render(
    <ThemeProvider>
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </ThemeProvider>,
  );
}

describe("SettingsPage: Re-organise archive", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getSettings).mockResolvedValue(emptySettings);
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [scratchTier1, writableArchive, readOnlyArchive] });
    vi.mocked(api.getRepathStatus).mockResolvedValue(idleStatus);
  });

  it("renders preview rows, counts, conflicts and reasons", async () => {
    const plan: RepathPlanResponse = {
      items: [
        { nodeId: 10, from: "old/a.arw", to: "2025/2025-08-10/a.arw", status: "move" },
        {
          nodeId: 11,
          from: "old/b.arw",
          to: "2025/2025-08-10/b.arw",
          status: "collision",
          reason: "destination already exists on disk",
        },
        {
          nodeId: 12,
          from: "old/c.arw",
          to: "2025/2025-08-10/c.arw",
          status: "skipped",
          reason: "missing capture date",
        },
      ],
      counts: { move: 1, collision: 1, read_only: 0, skipped: 1 },
      fingerprint: "preview",
    };
    vi.mocked(api.planRepath).mockResolvedValue(plan);

    const user = userEvent.setup();
    renderSettings();

    const card = await screen.findByTestId("repath-card");
    const select = await within(card).findByLabelText("Archive location");
    // Only physical TIER3_MASTER_ARCHIVE locations are offered
    expect(within(select).queryByText(/Scratch/)).toBeNull();
    expect(within(select).getByText(/Main Archive/)).toBeInTheDocument();

    await user.click(within(card).getByRole("button", { name: "Preview" }));

    await waitFor(() => {
      expect(within(card).getByTestId("repath-counts")).toHaveTextContent("Move: 1");
    });
    expect(within(card).getByTestId("repath-counts")).toHaveTextContent("Collision: 1");
    expect(within(card).getByTestId("repath-counts")).toHaveTextContent("Skipped: 1");

    expect(within(card).getByText("old/a.arw")).toBeInTheDocument();
    expect(within(card).getByText("2025/2025-08-10/a.arw")).toBeInTheDocument();
    expect(within(card).getByText("destination already exists on disk")).toBeInTheDocument();
    expect(within(card).getByText("missing capture date")).toBeInTheDocument();
  });

  it("requires ConfirmDialog with location name, count and relinking warning before calling apply", async () => {
    const plan: RepathPlanResponse = {
      items: [
        { nodeId: 10, from: "old/a.arw", to: "2025/a.arw", status: "move", sourceFingerprint: "source-a" },
        { nodeId: 11, from: "old/b.arw", to: "2025/b.arw", status: "move", sourceFingerprint: "source-b" },
      ],
      counts: { move: 2, collision: 0, read_only: 0, skipped: 0 },
      fingerprint: "preview",
    };
    vi.mocked(api.planRepath).mockResolvedValue(plan);
    vi.mocked(api.applyRepath).mockResolvedValue({
      running: true,
      storageLocationId: 3,
      total: 2,
      moved: 0,
      skipped: 0,
      skippedItems: [],
    });

    const user = userEvent.setup();
    renderSettings();

    const card = await screen.findByTestId("repath-card");
    const applyBtn = await within(card).findByRole("button", { name: "Apply re-path" });
    expect(applyBtn).toBeDisabled();

    await user.click(within(card).getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(applyBtn).toBeEnabled());

    await user.click(applyBtn);

    // No apply request before confirmation
    expect(api.applyRepath).not.toHaveBeenCalled();

    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText(/Main Archive/)).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Move 2 files" })).toBeInTheDocument();
    expect(within(dialog).getByText(/need relinking/i)).toBeInTheDocument();
    expect(within(dialog).getByText(/does not update them/i)).toBeInTheDocument();
    expect(within(dialog).getByText(/no undo/i)).toBeInTheDocument();

    // Cancel does not call apply
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(api.applyRepath).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog")).toBeNull();

    // Re-open and confirm
    await user.click(applyBtn);
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Move 2 files" }));

    await waitFor(() => {
      expect(api.applyRepath).toHaveBeenCalledWith({
        storageLocationId: 3,
        pathPrefix: undefined,
        items: plan.items,
      });
    });
  });

  it("fetches every page of move items before applying and discards preview on scope change", async () => {
    const page1: RepathPlanResponse = {
      items: [
        { nodeId: 1, from: "a.arw", to: "new/a.arw", status: "move", sourceFingerprint: "source-a" },
        { nodeId: 2, from: "b.arw", to: "new/b.arw", status: "skipped", reason: "already at target" },
      ],
      counts: { move: 2, collision: 0, read_only: 0, skipped: 1 },
      fingerprint: "preview",
    };
    const page2: RepathPlanResponse = {
      items: [{ nodeId: 3, from: "c.arw", to: "new/c.arw", status: "move", sourceFingerprint: "source-c" }],
      counts: { move: 2, collision: 0, read_only: 0, skipped: 1 },
      fingerprint: "preview",
    };
    vi.mocked(api.planRepath).mockImplementation(async (req) => {
      if ((req.offset ?? 0) === 0) return page1;
      return page2;
    });
    vi.mocked(api.applyRepath).mockResolvedValue({
      running: true,
      storageLocationId: 3,
      total: 2,
      moved: 0,
      skipped: 0,
      skippedItems: [],
    });

    const user = userEvent.setup();
    renderSettings();

    const card = await screen.findByTestId("repath-card");
    await user.click(await within(card).findByRole("button", { name: "Preview" }));
    await waitFor(() => expect(within(card).getByText("a.arw")).toBeInTheDocument());

    // Changing pathPrefix discards the preview
    const prefixInput = within(card).getByLabelText("Path prefix (optional)");
    await user.type(prefixInput, "2025");
    expect(within(card).queryByText("a.arw")).toBeNull();
    expect(within(card).getByRole("button", { name: "Apply re-path" })).toBeDisabled();

    // Re-preview with the new prefix, then confirm apply
    await user.click(within(card).getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(within(card).getByText("a.arw")).toBeInTheDocument());

    await user.click(within(card).getByRole("button", { name: "Apply re-path" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Move 2 files" }));

    await waitFor(() => {
      expect(api.applyRepath).toHaveBeenCalledWith({
        storageLocationId: 3,
        pathPrefix: "2025",
        items: [
          { nodeId: 1, from: "a.arw", to: "new/a.arw", status: "move", sourceFingerprint: "source-a" },
          { nodeId: 3, from: "c.arw", to: "new/c.arw", status: "move", sourceFingerprint: "source-c" },
        ],
      });
    });
  });

  it("requires a fresh preview if the plan changes while fetching pages for apply", async () => {
    const preview: RepathPlanResponse = {
      items: [{ nodeId: 1, from: "X.JPG", to: "photo/X.JPG", status: "move" }],
      counts: { move: 2, collision: 0, read_only: 0, skipped: 0 },
      fingerprint: "preview",
    };
    vi.mocked(api.planRepath)
      .mockResolvedValueOnce(preview)
      .mockResolvedValueOnce(preview)
      .mockResolvedValueOnce({
        ...preview,
        items: [{ nodeId: 2, from: "X.MP4", to: "video/X.MP4", status: "move" }],
        fingerprint: "changed",
      });

    const user = userEvent.setup();
    renderSettings();

    const card = await screen.findByTestId("repath-card");
    await user.click(await within(card).findByRole("button", { name: "Preview" }));
    await user.click(await within(card).findByRole("button", { name: "Apply re-path" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Move 2 files" }));

    expect(await within(card).findByRole("alert")).toHaveTextContent("The re-path plan changed. Preview again before applying.");
    expect(api.applyRepath).not.toHaveBeenCalled();
  });

  it("disables location and prefix inputs while preview is in flight", async () => {
    let resolvePlan!: (value: RepathPlanResponse) => void;
    vi.mocked(api.planRepath).mockImplementation(
      () =>
        new Promise<RepathPlanResponse>((resolve) => {
          resolvePlan = resolve;
        }),
    );

    const user = userEvent.setup();
    renderSettings();

    const card = await screen.findByTestId("repath-card");
    const select = await within(card).findByLabelText("Archive location");
    const prefixInput = within(card).getByLabelText("Path prefix (optional)");
    const previewBtn = within(card).getByRole("button", { name: "Preview" });

    await user.click(previewBtn);

    expect(select).toBeDisabled();
    expect(prefixInput).toBeDisabled();
    expect(within(card).getByRole("button", { name: "Previewing…" })).toBeDisabled();

    // Force a scope change past the disabled attribute to prove the generation guard drops the stale response.
    fireEvent.change(select, { target: { value: String(readOnlyArchive.id) } });

    await act(async () => {
      resolvePlan({
        items: [{ nodeId: 1, from: "old/a.arw", to: "new/a.arw", status: "move" }],
        counts: { move: 1, collision: 0, read_only: 0, skipped: 0 },
        fingerprint: "preview",
      });
      await Promise.resolve();
    });

    await waitFor(() => expect(select).toBeEnabled());
    expect(prefixInput).toBeEnabled();
    expect(within(card).queryByText("old/a.arw")).not.toBeInTheDocument();
    expect(within(card).getByRole("button", { name: "Apply re-path" })).toBeDisabled();
  });

  it("disables apply for read-only locations", async () => {
    vi.mocked(api.planRepath).mockResolvedValue({
      items: [{ nodeId: 1, from: "a.arw", to: "new/a.arw", status: "read_only", reason: "location is read-only" }],
      counts: { move: 0, collision: 0, read_only: 1, skipped: 0 },
      fingerprint: "preview",
    });

    const user = userEvent.setup();
    renderSettings();

    const card = await screen.findByTestId("repath-card");
    await user.selectOptions(await within(card).findByLabelText("Archive location"), String(readOnlyArchive.id));
    await user.click(within(card).getByRole("button", { name: "Preview" }));

    await waitFor(() => {
      expect(within(card).getByTestId("repath-counts")).toHaveTextContent("Read-only: 1");
    });
    expect(within(card).getByRole("button", { name: "Apply re-path" })).toBeDisabled();
    expect(within(card).getByText(/Location is read-only/)).toBeInTheDocument();
  });

  it("shows running progress on load, final result with skipped items, and 409 error", async () => {
    vi.mocked(api.getRepathStatus).mockResolvedValueOnce({
      running: true,
      storageLocationId: 3,
      total: 10,
      moved: 4,
      skipped: 1,
      skippedItems: [],
    });

    const first = renderSettings();

    const card = await screen.findByTestId("repath-card");
    await waitFor(() => {
      expect(within(card).getByTestId("repath-status")).toHaveTextContent("Moved 4 of 10 (1 skipped)");
    });
    expect(within(card).getByRole("progressbar")).toHaveAttribute("aria-valuenow", "50");

    // Next test: finished result with skipped items + 409 conflict on apply
    vi.clearAllMocks();
    vi.mocked(api.getSettings).mockResolvedValue(emptySettings);
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [writableArchive] });
    vi.mocked(api.getRepathStatus).mockResolvedValue({
      running: false,
      storageLocationId: 3,
      total: 3,
      moved: 2,
      skipped: 1,
      skippedItems: [{ nodeId: 9, from: "x.arw", to: "y.arw", reason: "destination exists" }],
    });
    vi.mocked(api.planRepath).mockResolvedValue({
      items: [{ nodeId: 1, from: "a.arw", to: "new/a.arw", status: "move" }],
      counts: { move: 1, collision: 0, read_only: 0, skipped: 0 },
      fingerprint: "preview",
    });
    vi.mocked(api.applyRepath).mockRejectedValue(
      new ApiError(409, "storage location is being watched; disable its watcher to re-path it"),
    );

    const user = userEvent.setup();
    first.unmount();
    renderSettings();

    const secondCard = await screen.findByTestId("repath-card");
    await waitFor(() => {
      expect(within(secondCard).getByTestId("repath-status")).toHaveTextContent("Last run: moved 2 of 3, skipped 1");
    });
    expect(within(secondCard).getByText(/destination exists/)).toBeInTheDocument();

    await user.click(await within(secondCard).findByRole("button", { name: "Preview" }));
    await waitFor(() => expect(within(secondCard).getByRole("button", { name: "Apply re-path" })).toBeEnabled());
    await user.click(within(secondCard).getByRole("button", { name: "Apply re-path" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Move 1 file" }));

    await waitFor(() => {
      expect(within(secondCard).getByRole("alert")).toHaveTextContent(
        "storage location is being watched; disable its watcher to re-path it",
      );
    });
  });
});
