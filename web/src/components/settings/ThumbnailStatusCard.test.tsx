import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { api } from "../../api/client";
import ThumbnailStatusCard from "./ThumbnailStatusCard";

vi.mock("../../api/client", () => ({ api: { getThumbnailStatus: vi.fn() } }));

describe("ThumbnailStatusCard", () => {
  it("shows the thumbnail and preview clip counts", async () => {
    vi.mocked(api.getThumbnailStatus).mockResolvedValue({
      thumbnails: { pending: 1, ready: 2, unsupported: 3, failed: 4 },
      previewClips: { pending: 5, ready: 6, unsupported: 7, failed: 8 },
      previewClipsEnabled: true,
    });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ThumbnailStatusCard />
      </QueryClientProvider>,
    );
    expect(await screen.findByText("1 pending · 2 ready · 3 unsupported · 4 failed")).toBeInTheDocument();
    expect(screen.getByText("5 pending · 6 ready · 7 unsupported · 8 failed")).toBeInTheDocument();
  });
});
