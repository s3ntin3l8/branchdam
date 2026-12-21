import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetPeek from "./AssetPeek";
import PeekButton from "./PeekButton";
import PeekProvider from "./PeekProvider";
import { usePeek } from "../hooks/usePeek";
import { api } from "../api/client";
import type { Asset, AssetDetail, DisplayLut, FrameSet } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    getAsset: vi.fn(),
    getAssetPeople: vi.fn(),
    listAssetFrames: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    streamUrl: vi.fn((id: number) => `/api/v1/assets/${id}/stream`),
    lutUrl: vi.fn((lut: DisplayLut) => `/api/v1/luts/${lut.profile}?v=${lut.etag}`),
  },
}));

const START = 1_700_000_000;

function setAsset(kind: FrameSet["kind"], frameCount: number): Asset {
  return {
    id: 100,
    nodeUuid: "uuid-100",
    filePath: "/card/TIMELAPSE_0001.JPG",
    fileName: "TIMELAPSE_0001.JPG",
    fileExt: ".jpg",
    sizeBytes: 1,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "LINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
    companionCount: frameCount - 1,
    frameSet: { kind, frameCount, foldedCount: frameCount - 1 },
  };
}

// The endpoint serves total frames, captured 5 seconds apart.
function serveFrames(total: number) {
  vi.mocked(api.listAssetFrames).mockImplementation(async (_id, { limit, offset }) => ({
    total,
    frames: Array.from({ length: Math.max(0, Math.min(limit, total - offset)) }, (_, i) => ({
      id: 100 + offset + i,
      fileName: `frame-${offset + i}.jpg`,
      thumbnailUrl: `/thumb/${offset + i}`,
      capturedAtUnix: START + (offset + i) * 5,
    })),
  }));
}

function stubReducedMotion(reduce: boolean) {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: reduce && query.includes("reduce"),
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
}

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

async function openPeek(kind: FrameSet["kind"], total: number) {
  serveFrames(total);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const utils = render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <AssetPeek
          ref={createRef<HTMLDivElement>()}
          asset={setAsset(kind, total)}
          anchor={document.body}
          onClose={() => {}}
        />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  await advance(10);
  return { ...utils, client };
}

const images = () => screen.queryAllByTestId<HTMLImageElement>("asset-peek-frame");
const loadAll = () => act(() => images().forEach((img) => fireEvent.load(img)));
const shown = () => {
  const src = images().find((img) => img.dataset.current)?.getAttribute("src");
  return src === undefined || src === null ? undefined : Number(src.split("/").pop());
};

// The frame shown after each interval.
async function watch(intervalMs: number, steps: number) {
  const seen = [shown()];
  for (let i = 0; i < steps; i++) {
    await advance(intervalMs);
    seen.push(shown());
  }
  return seen;
}

beforeEach(() => {
  vi.useFakeTimers();
  stubReducedMotion(false);
  vi.mocked(api.getAsset).mockReset().mockResolvedValue({} as AssetDetail);
  vi.mocked(api.getAssetPeople).mockReset().mockResolvedValue({ people: [] });
  vi.mocked(api.listAssetFrames).mockReset();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("AssetPeek on a frame set", () => {
  it("has the play button", () => {
    render(<PeekButton asset={setAsset("timelapse", 12)} onClick={() => {}} className="" />);
    expect(screen.getByRole("button")).toHaveTextContent("▶");
  });

  it("cycles 60 evenly spaced frames of 240 at 10 fps", async () => {
    await openPeek("timelapse", 240);
    const sample = images().map((img) => Number(img.getAttribute("src")!.split("/").pop()));
    expect(sample).toHaveLength(60);
    expect(sample[0]).toBe(0);
    expect(sample.at(-1)).toBe(239);
    const gaps = sample.slice(1).map((n, i) => n - sample[i]);
    expect(Math.min(...gaps)).toBeGreaterThanOrEqual(4);
    expect(Math.max(...gaps)).toBeLessThanOrEqual(5);

    await loadAll();
    expect(await watch(100, 60)).toEqual([...sample, 0]);
  });

  it("cycles all frames of a small set", async () => {
    await openPeek("timelapse", 12);
    await loadAll();
    expect(await watch(100, 12)).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 0]);
  });

  it("samples a set that spans more than one page", async () => {
    await openPeek("timelapse", 1200);
    expect(api.listAssetFrames).toHaveBeenCalledTimes(3);
    expect(images()).toHaveLength(60);
    expect(images().at(-1)).toHaveAttribute("src", "/thumb/1199");
  });

  it("waits for every image, showing the first frame and a progress ring", async () => {
    await openPeek("timelapse", 3);
    const [first, second, third] = images();
    act(() => {
      fireEvent.load(first);
      fireEvent.load(second);
    });
    await advance(500);
    expect(shown()).toBe(0);
    expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "2");

    act(() => void fireEvent.error(third));
    expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
    // The first frame's thumbnail gives way to the frames.
    expect(screen.getAllByRole("img").filter((img) => !img.dataset.testid)).toHaveLength(0);
    // The failed frame is left out.
    expect(await watch(100, 3)).toEqual([0, 1, 0, 1]);
  });

  it("pans a panorama at 4 fps", async () => {
    await openPeek("panorama", 12);
    await loadAll();
    await advance(249);
    expect(shown()).toBe(0);
    await advance(1);
    expect(shown()).toBe(1);
    expect(await watch(250, 2)).toEqual([1, 2, 3]);
  });

  it("stops flipping and releases the images on close", async () => {
    const { unmount } = await openPeek("timelapse", 12);
    await loadAll();
    const held = images();
    const clear = vi.spyOn(window, "clearInterval");
    const set = vi.spyOn(window, "setInterval");
    await advance(300);
    unmount();
    expect(clear).toHaveBeenCalled();
    set.mockClear();
    await advance(1000);
    expect(set).not.toHaveBeenCalled();
    expect(held).toHaveLength(12);
    held.forEach((img) => expect(img).not.toHaveAttribute("src"));
    clear.mockRestore();
    set.mockRestore();
  });

  it("steps by button and arrow key with reduced motion", async () => {
    stubReducedMotion(true);
    await openPeek("timelapse", 12);
    await loadAll();
    await advance(1000);
    expect(shown()).toBe(0);

    fireEvent.click(screen.getByRole("button", { name: "Next frame" }));
    expect(shown()).toBe(1);
    fireEvent.keyDown(screen.getByTestId("asset-peek"), { key: "ArrowRight" });
    expect(shown()).toBe(2);
    fireEvent.keyDown(screen.getByTestId("asset-peek"), { key: "ArrowLeft" });
    fireEvent.click(screen.getByRole("button", { name: "Previous frame" }));
    expect(shown()).toBe(0);
    fireEvent.click(screen.getByRole("button", { name: "Previous frame" }));
    expect(shown()).toBe(11);
  });

  it("keeps its frames through a live update", async () => {
    const { client } = await openPeek("timelapse", 12);
    await loadAll();
    await advance(200);
    serveFrames(20);
    await act(() => client.invalidateQueries({ queryKey: ["asset-frames"] }));
    expect(images()).toHaveLength(12);
    expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
    expect(await watch(100, 2)).toEqual([2, 3, 4]);
  });

  it("can't step before the images have loaded", async () => {
    stubReducedMotion(true);
    await openPeek("timelapse", 3);
    expect(screen.getByRole("button", { name: "Next frame" })).toBeDisabled();
    fireEvent.keyDown(screen.getByTestId("asset-peek"), { key: "ArrowRight" });
    await loadAll();
    expect(shown()).toBe(0);
  });

  it("shows the frame count and span in the details", async () => {
    await openPeek("timelapse", 240);
    // 239 frames of 5 seconds.
    expect(screen.getByText(/Timelapse · 240 frames · spanning 19:55/)).toBeInTheDocument();
    expect(screen.queryByText(/companion/)).not.toBeInTheDocument();
  });

  it("names a panorama in the details", async () => {
    await openPeek("panorama", 12);
    expect(screen.getByText(/Panorama · 12 frames · spanning 0:55/)).toBeInTheDocument();
  });
});

describe("AssetPeek Log/Graded toggle", () => {
  const cube = [
    "LUT_3D_SIZE 2",
    "0 0 0", "1 0 0", "0 1 0", "1 1 0", "0 0 1", "1 0 1", "0 1 1", "1 1 1",
  ].join("\n");

  beforeEach(() => {
    vi.useRealTimers();
    localStorage.clear();
    const gl = new Proxy({} as Record<string, unknown>, {
      get(target, prop: string) {
        if (prop in target) return target[prop];
        if (/^[A-Z0-9_]+$/.test(prop)) return prop;
        return vi.fn(() => {
          if (prop === "getError") return "NO_ERROR";
          if (prop === "getShaderParameter" || prop === "getProgramParameter") return true;
          if (prop.startsWith("create")) return {};
          return undefined;
        });
      },
    });
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
      (() => gl) as unknown as HTMLCanvasElement["getContext"],
    );
    vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
    vi.spyOn(console, "debug").mockImplementation(() => {});
    vi.stubGlobal("requestAnimationFrame", vi.fn(() => 1));
    vi.stubGlobal("cancelAnimationFrame", vi.fn());
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(cube, { status: 200 })),
    );
  });

  afterEach(() => {
    vi.restoreAllMocks();
    localStorage.clear();
  });

  it("switches colour and leaves the peek open", async () => {
    const video: Asset = {
      id: 200,
      nodeUuid: "uuid-200",
      filePath: "/card/CLIP_0001.MP4",
      fileName: "CLIP_0001.MP4",
      fileExt: ".mp4",
      sizeBytes: 1024,
      indexingStatus: "INDEXED_FULL",
      graphStatus: "UNLINKED",
      lifecycleState: "ACTIVE",
      storageLocationId: 1,
      thumbState: "READY",
      orphanedCompanion: false,
      displayWidth: 1920,
      displayHeight: 1080,
      displayLut: { profile: "dlog_m", camera: "Osmo Pocket 3", etag: "peek-etag-1" },
    };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    function Trigger() {
      const peek = usePeek();
      return (
        <PeekButton
          asset={video}
          className=""
          onClick={(e) => peek?.toggle({ asset: video, anchor: e.currentTarget, returnTo: e.currentTarget })}
        />
      );
    }
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <PeekProvider>
            <Trigger />
          </PeekProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /Preview CLIP_0001\.MP4/i }));
    const dialog = await screen.findByRole("dialog", { name: /Preview of CLIP_0001\.MP4/i });
    const log = await screen.findByRole("button", { name: "Log" });
    const graded = screen.getByRole("button", { name: "Graded" });
    expect(graded).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(log);
    expect(log).toHaveAttribute("aria-pressed", "true");
    expect(graded).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "false");
    expect(dialog).toBeInTheDocument();

    fireEvent.click(graded);
    expect(graded).toHaveAttribute("aria-pressed", "true");
    expect(log).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "true");
    expect(dialog).toBeInTheDocument();
  });
});
