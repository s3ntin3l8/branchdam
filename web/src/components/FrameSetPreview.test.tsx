import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import FrameSetPreview from "./FrameSetPreview";
import { api } from "../api/client";
import type { Asset } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listAssetFrames: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    streamUrl: vi.fn((id: number) => `/api/v1/assets/${id}/stream`),
  },
}));
vi.mock("./AssetTranscriptPanel", () => ({ default: () => null }));
vi.mock("./AssetOcrPanel", () => ({ default: () => null }));

const TOTAL = 90;
const name = (i: number) => `TIMELAPSE_${String(i + 1).padStart(4, "0")}.JPG`;

const asset: Asset = {
  id: 100,
  nodeUuid: "uuid-100",
  filePath: `/card/001_0189/${name(0)}`,
  fileName: name(0),
  fileExt: ".jpg",
  sizeBytes: 1,
  indexingStatus: "INDEXED_FULL",
  graphStatus: "LINKED",
  lifecycleState: "ACTIVE",
  storageLocationId: 1,
  thumbState: "READY",
  orphanedCompanion: false,
  frameSet: { kind: "timelapse", frameCount: TOTAL, foldedCount: TOTAL - 1 },
};

function stubReducedMotion(reduce: boolean) {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: reduce && query.includes("reduce"),
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
}

function renderPreview() {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <FrameSetPreview asset={asset} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const frameButton = (i: number) => screen.getByRole("button", { name: `Frame ${i + 1}: ${name(i)}` });
const preview = () => screen.getByTestId("asset-frame-preview").querySelector("img");

beforeEach(() => {
  stubReducedMotion(false);
  vi.mocked(api.listAssetFrames).mockImplementation(async (_id, { limit, offset }) => ({
    total: TOTAL,
    frames: Array.from({ length: Math.max(0, Math.min(limit, TOTAL - offset)) }, (_, i) => ({
      id: 100 + offset + i,
      fileName: name(offset + i),
      thumbnailUrl: `/thumb/${offset + i}`,
    })),
  }));
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("FrameSetPreview", () => {
  it("loads lazy thumbnails a page at a time", async () => {
    renderPreview();
    await waitFor(() => expect(frameButton(0)).toBeInTheDocument());
    expect(frameButton(59)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: `Frame 61: ${name(60)}` })).not.toBeInTheDocument();
    expect(frameButton(1).querySelector("img")).toHaveAttribute("loading", "lazy");

    await userEvent.click(screen.getByRole("button", { name: "Load more frames" }));
    await waitFor(() => expect(frameButton(89)).toBeInTheDocument());
    expect(api.listAssetFrames).toHaveBeenLastCalledWith(100, { limit: 60, offset: 60 });
    expect(screen.queryByRole("button", { name: "Load more frames" })).not.toBeInTheDocument();
  });

  it("shows a clicked frame in the preview and steps with the arrow keys", async () => {
    renderPreview();
    await waitFor(() => expect(frameButton(0)).toBeInTheDocument());
    expect(screen.queryByTestId("asset-frame-preview")).not.toBeInTheDocument();

    await userEvent.click(frameButton(2));
    expect(preview()).toHaveAttribute("src", "/thumb/2");

    await userEvent.keyboard("{ArrowRight}");
    expect(preview()).toHaveAttribute("src", "/thumb/3");
    expect(frameButton(3)).toHaveFocus();
    expect(frameButton(3)).toHaveAttribute("aria-current", "true");

    await userEvent.keyboard("{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowLeft}");
    expect(preview()).toHaveAttribute("src", "/thumb/0");
  });

  it("fetches the next page as arrow keys near the end of the loaded frames", async () => {
    renderPreview();
    await waitFor(() => expect(frameButton(59)).toBeInTheDocument());
    await userEvent.click(frameButton(55));
    await waitFor(() => expect(frameButton(60)).toBeInTheDocument());
  });

  it("plays at 10 frames per second", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderPreview();
    await waitFor(() => expect(frameButton(0)).toBeInTheDocument());
    const play = screen.getByRole("button", { name: "Play" });
    fireEvent.click(play);
    expect(play).toHaveAttribute("aria-pressed", "true");
    const at = () => Number(preview()?.getAttribute("src")?.split("/").pop());
    const before = at();
    await act(() => vi.advanceTimersByTimeAsync(1000));
    expect(at() - before).toBeGreaterThanOrEqual(9);
    expect(at() - before).toBeLessThanOrEqual(11);

    fireEvent.click(play);
    const paused = at();
    await act(() => vi.advanceTimersByTimeAsync(500));
    expect(at()).toBe(paused);
  });

  it("hides Play with reduced motion", async () => {
    stubReducedMotion(true);
    renderPreview();
    await waitFor(() => expect(frameButton(0)).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "Play" })).not.toBeInTheDocument();
  });
});
