import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { api } from "../../api/client";
import type { LLMStatus } from "../../api/types";
import LLMStatusCard from "./LLMStatusCard";

vi.mock("../../api/client", () => ({ api: { getLLMStatus: vi.fn(), testLLMConnection: vi.fn() } }));

const status: LLMStatus = {
  enabled: true, summariesEnabled: true, configured: true, reachable: true, model: "qwen2.5:7b",
  host: "ollama:11434", privateEndpoint: true, summarized: 4, backlog: 2, failed: 1,
};

function renderCard() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <LLMStatusCard />
    </QueryClientProvider>,
  );
}

describe("LLMStatusCard", () => {
  it.each([
    [true, true, true, "Reachable"],
    [true, true, false, "Unreachable"],
    [true, false, false, "Not configured (no endpoint URL or model)"],
    [false, true, false, "Not checked (LLM is off)"],
  ])("shows the endpoint state (enabled=%s configured=%s reachable=%s)", async (enabled, configured, reachable, text) => {
    vi.mocked(api.getLLMStatus).mockResolvedValue({ ...status, enabled, configured, reachable });
    renderCard();
    expect(await screen.findByText(text)).toBeInTheDocument();
    expect(screen.getByText("4 summarized · 2 to do · 1 failed")).toBeInTheDocument();
  });

  it("reports a failed status request", async () => {
    vi.mocked(api.getLLMStatus).mockRejectedValue(new Error("down"));
    renderCard();
    expect(screen.getByText("Loading…")).toBeInTheDocument();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load the LLM status.");
  });
});
