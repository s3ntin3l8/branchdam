import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import FaceStatusCard from "./FaceStatusCard";
import { api } from "../../api/client";
import type { FaceStatus } from "../../api/types";

vi.mock("../../api/client", () => ({
  api: { me: vi.fn(), getFaceStatus: vi.fn(), rescanFaces: vi.fn(), rematchFaces: vi.fn(), wipeFaces: vi.fn() },
}));

const STATUS: FaceStatus = {
  enabled: true,
  configured: true,
  reachable: true,
  model: "buffalo_l",
  modelMismatch: false,
  scans: { DONE: 14, SKIPPED: 2, FAILED: 1 },
  backlog: 5,
  review: 3,
};

function renderCard(isAdmin: boolean, status: FaceStatus = STATUS) {
  vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin } as Awaited<ReturnType<typeof api.me>>);
  vi.mocked(api.getFaceStatus).mockResolvedValue(status);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <FaceStatusCard />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("FaceStatusCard", () => {
  beforeEach(() => vi.clearAllMocks());

  it("shows the engine, model, scan counts and review count", async () => {
    renderCard(false);
    expect(await screen.findByText("Reachable")).toBeInTheDocument();
    expect(screen.getByText("buffalo_l")).toBeInTheDocument();
    expect(screen.getByText("14 done · 5 to do · 2 skipped · 1 failed")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "3 faces" })).toHaveAttribute("href", "/audit?tab=faces");
  });

  it("reports an unreachable engine", async () => {
    renderCard(false, { ...STATUS, reachable: false });
    expect(await screen.findByText("Unreachable")).toBeInTheDocument();
  });

  it("reports face recognition switched off", async () => {
    renderCard(false, { ...STATUS, enabled: false, reachable: false });
    expect(await screen.findByText("Off")).toBeInTheDocument();
  });

  it("hides the admin buttons from non-admins", async () => {
    renderCard(false);
    await screen.findByText("Reachable");
    // Give /me time to resolve before asserting the absence.
    await waitFor(() => expect(api.me).toHaveBeenCalled());
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.queryByRole("button", { name: "Rescan all" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Re-match faces" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete all face data" })).not.toBeInTheDocument();
  });

  it("lets an admin rescan, re-match, and delete all face data after confirming", async () => {
    vi.mocked(api.rescanFaces).mockResolvedValue({ ok: true });
    vi.mocked(api.rematchFaces).mockResolvedValue({ assigned: 12, proposed: 3, removedClusters: 2 });
    vi.mocked(api.wipeFaces).mockResolvedValue({ ok: true });
    renderCard(true);
    await userEvent.click(await screen.findByRole("button", { name: "Rescan all" }));
    await waitFor(() => expect(api.rescanFaces).toHaveBeenCalled());
    expect(await screen.findByText("Rescan queued.")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Re-match faces" }));
    await waitFor(() => expect(api.rematchFaces).toHaveBeenCalled());
    expect(await screen.findByText("12 faces assigned, 3 proposed for review.")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Delete all face data" }));
    const dialog = await screen.findByRole("dialog");
    expect(api.wipeFaces).not.toHaveBeenCalled();
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete all face data" }));
    await waitFor(() => expect(api.wipeFaces).toHaveBeenCalled());
  });
});
