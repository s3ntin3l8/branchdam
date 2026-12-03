import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { api } from "../../api/client";
import type { TranscribeStatus } from "../../api/types";
import TranscribeStatusCard from "./TranscribeStatusCard";

vi.mock("../../api/client", () => ({ api: { getTranscribeStatus: vi.fn() } }));

const status: TranscribeStatus = {
  enabled: true, configured: true, reachable: true, model: "whisper", transcribed: 12, backlog: 3, failed: 1, skipped: 2,
};

function renderCard(result: TranscribeStatus) {
  vi.mocked(api.getTranscribeStatus).mockResolvedValue(result);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <TranscribeStatusCard />
    </QueryClientProvider>,
  );
  return client;
}

describe("TranscribeStatusCard", () => {
  it.each([
    [true, true, "Reachable"],
    [true, false, "Unreachable"],
    [false, false, "Not configured (no engine URL)"],
  ])("shows the engine state and progress when enabled", async (configured, reachable, engine) => {
    renderCard({ ...status, configured, reachable });

    expect(await screen.findByRole("region", { name: "Transcription status" })).toBeInTheDocument();
    expect(screen.getByText(engine)).toBeInTheDocument();
    expect(screen.getByText("whisper")).toBeInTheDocument();
    expect(screen.getByText("12 transcribed · 3 to do · 1 failed · 2 skipped")).toBeInTheDocument();
  });

  it("hides the status card when disabled", async () => {
    const client = renderCard({ ...status, enabled: false });
    await waitFor(() => expect(client.getQueryState(["transcribe-status"])?.status).toBe("success"));

    expect(screen.queryByRole("region", { name: "Transcription status" })).not.toBeInTheDocument();
  });
});
