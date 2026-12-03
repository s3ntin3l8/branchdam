import { render, screen, waitForElementToBeRemoved } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { api } from "../../api/client";
import type { OcrStatus } from "../../api/types";
import OcrStatusCard from "./OcrStatusCard";

vi.mock("../../api/client", () => ({ api: { getOcrStatus: vi.fn() } }));

const status: OcrStatus = {
  enabled: true, configured: true, reachable: true, minConfidence: 60, maxFramesPerClip: 20,
  scanned: 9, backlog: 2, failed: 1, skipped: 3,
};

function renderCard() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <OcrStatusCard />
    </QueryClientProvider>,
  );
}

describe("OcrStatusCard", () => {
  it.each([
    [true, true, "Reachable"],
    [true, false, "Unreachable"],
    [false, false, "Not configured (no engine URL)"],
  ])("shows the engine state and progress when enabled", async (configured, reachable, engine) => {
    vi.mocked(api.getOcrStatus).mockResolvedValue({ ...status, configured, reachable });
    renderCard();

    expect(await screen.findByRole("region", { name: "OCR status" })).toBeInTheDocument();
    expect(await screen.findByText(engine)).toBeInTheDocument();
    expect(screen.getByText("60%")).toBeInTheDocument();
    expect(screen.getByText("9 scanned · 2 to do · 1 failed · 3 skipped")).toBeInTheDocument();
  });

  it("hides the status card when disabled", async () => {
    vi.mocked(api.getOcrStatus).mockResolvedValue({ ...status, enabled: false });
    renderCard();

    await waitForElementToBeRemoved(screen.getByRole("region", { name: "OCR status" }));
  });

  it("shows loading and reports a failed status request", async () => {
    vi.mocked(api.getOcrStatus).mockRejectedValue(new Error("Service unavailable"));
    renderCard();

    expect(screen.getByText("Loading…")).toBeInTheDocument();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load the OCR status.");
  });
});
