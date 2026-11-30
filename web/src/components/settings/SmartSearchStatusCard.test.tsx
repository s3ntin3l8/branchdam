import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import SmartSearchStatusCard from "./SmartSearchStatusCard";
import { api } from "../../api/client";
import type { SmartSearchStatus } from "../../api/types";

vi.mock("../../api/client", () => ({
  api: { getSmartSearchStatus: vi.fn() },
}));

const STATUS: SmartSearchStatus = {
  enabled: true,
  configured: true,
  reachable: true,
  model: "ViT-B-32__openai",
  reindexing: false,
  indexed: 42,
  backlog: 3,
  failed: 1,
  skipped: 2,
};

function renderCard(status: SmartSearchStatus | Error = STATUS) {
  if (status instanceof Error) vi.mocked(api.getSmartSearchStatus).mockRejectedValue(status);
  else vi.mocked(api.getSmartSearchStatus).mockResolvedValue(status);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <SmartSearchStatusCard />
    </QueryClientProvider>,
  );
}

describe("SmartSearchStatusCard", () => {
  beforeEach(() => vi.clearAllMocks());

  it("shows enabled, the engine, the model and the index counts", async () => {
    renderCard();
    expect(await screen.findByText("Reachable")).toBeInTheDocument();
    expect(screen.getByText("Yes")).toBeInTheDocument();
    expect(screen.getByText("ViT-B-32__openai")).toBeInTheDocument();
    expect(screen.getByText("42 indexed · 3 to do · 1 failed · 2 skipped")).toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("reports an unreachable engine", async () => {
    renderCard({ ...STATUS, reachable: false });
    expect(await screen.findByText("Unreachable")).toBeInTheDocument();
  });

  it("reports a missing ML service URL", async () => {
    renderCard({ ...STATUS, configured: false, reachable: false });
    expect(await screen.findByText("Not configured (no ML service URL)")).toBeInTheDocument();
  });

  it("reports smart search switched off", async () => {
    renderCard({ ...STATUS, enabled: false, reachable: false });
    expect(await screen.findByText("Off")).toBeInTheDocument();
    expect(screen.getByText("No")).toBeInTheDocument();
  });

  it("says when the index is still loading", async () => {
    renderCard({ ...STATUS, reindexing: true });
    expect(await screen.findByRole("status")).toHaveTextContent("Loading the index for this model");
  });

  it("polls the status, since the worker sends no SSE while indexing", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      renderCard();
      await screen.findByText("Reachable");
      expect(api.getSmartSearchStatus).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(5_000);
      await waitFor(() => expect(api.getSmartSearchStatus).toHaveBeenCalledTimes(2));
    } finally {
      vi.useRealTimers();
    }
  });

  it("reports a failed status request", async () => {
    renderCard(new Error("boom"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load the smart search status.");
  });
});
