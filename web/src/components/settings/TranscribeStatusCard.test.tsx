import { render, screen, waitForElementToBeRemoved } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { api } from "../../api/client";
import type { TranscribeStatus } from "../../api/types";
import TranscribeStatusCard from "./TranscribeStatusCard";

vi.mock("../../api/client", () => ({ api: { getTranscribeStatus: vi.fn() } }));

const status: TranscribeStatus = {
  enabled: true, configured: true, reachable: true, model: "whisper", transcribed: 12, backlog: 3, failed: 1, skipped: 2,
};

function renderCard() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <TranscribeStatusCard />
    </QueryClientProvider>,
  );
}

describe("TranscribeStatusCard", () => {
  it.each([
    [true, true, "Reachable"],
    [true, false, "Unreachable"],
    [false, false, "Not configured (no engine URL)"],
  ])("shows the engine state and progress when enabled", async (configured, reachable, engine) => {
    vi.mocked(api.getTranscribeStatus).mockResolvedValue({ ...status, configured, reachable });
    renderCard();

    expect(await screen.findByRole("region", { name: "Transcription status" })).toBeInTheDocument();
    expect(await screen.findByText(engine)).toBeInTheDocument();
    expect(screen.getByText("whisper")).toBeInTheDocument();
    expect(screen.getByText("12 transcribed · 3 to do · 1 failed · 2 skipped")).toBeInTheDocument();
  });

  it("hides the status card when disabled", async () => {
    vi.mocked(api.getTranscribeStatus).mockResolvedValue({ ...status, enabled: false });
    renderCard();

    await waitForElementToBeRemoved(screen.getByRole("region", { name: "Transcription status" }));
  });

  it("shows loading and reports a failed status request", async () => {
    vi.mocked(api.getTranscribeStatus).mockRejectedValue(new Error("Service unavailable"));
    renderCard();

    expect(screen.getByText("Loading…")).toBeInTheDocument();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load the transcription status.");
  });
});
