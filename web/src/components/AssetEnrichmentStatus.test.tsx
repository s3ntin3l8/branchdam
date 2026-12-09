import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import type { AssetEnrichment, EnrichmentEntry, EnrichmentState } from "../api/types";
import AssetEnrichmentStatus from "./AssetEnrichmentStatus";

vi.mock("../api/client", () => ({
  api: { getAssetEnrichment: vi.fn() },
}));

function entry(state: EnrichmentState, reason = ""): EnrichmentEntry {
  return { state, reason };
}

function renderRow() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <AssetEnrichmentStatus assetId={7} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function mockAll(state: EnrichmentState): AssetEnrichment {
  const e = entry(state);
  return { nodeId: 7, faces: e, smartSearch: e, transcript: e, ocr: e, summary: e };
}

describe("AssetEnrichmentStatus", () => {
  it.each([
    ["done", "done"],
    ["skipped", "skipped"],
    ["pending", "pending"],
    ["notApplicable", "n/a"],
    ["disabled", "off"],
  ] as const)("renders every enrichment as %s", async (state, label) => {
    vi.mocked(api.getAssetEnrichment).mockResolvedValue(mockAll(state));
    renderRow();
    expect(await screen.findByRole("heading", { name: "Processing" })).toBeInTheDocument();
    expect(screen.getAllByText(label)).toHaveLength(5);
    for (const name of ["Faces", "Search", "Transcript", "OCR", "Summary"]) {
      expect(screen.getByText(name)).toBeInTheDocument();
    }
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("links a failed chip to /processing and nothing else", async () => {
    vi.mocked(api.getAssetEnrichment).mockResolvedValue({
      ...mockAll("done"),
      transcript: entry("failed", "whisper down"),
    });
    renderRow();
    const link = await screen.findByRole("link", { name: /Transcript\s*failed/ });
    expect(link).toHaveAttribute("href", "/processing");
    expect(link).toHaveAttribute("title", expect.stringContaining("whisper down"));
    expect(screen.getAllByRole("link")).toHaveLength(1);
  });

  it("renders nothing until the status loads", () => {
    vi.mocked(api.getAssetEnrichment).mockReturnValue(new Promise(() => {}));
    renderRow();
    expect(screen.queryByRole("heading", { name: "Processing" })).not.toBeInTheDocument();
  });
});
