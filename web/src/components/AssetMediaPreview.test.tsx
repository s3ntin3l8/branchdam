import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetMediaPreview from "./AssetMediaPreview";
import { api } from "../api/client";
import type { Asset, AssetTranscript, Edge, AssetOcr, LineageResponse, OcrStatus, TranscribeStatus } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    streamUrl: vi.fn((id: number) => `/api/v1/assets/${id}/stream`),
    lutUrl: vi.fn((l: { profile: string; etag: string }) => `/api/v1/luts/${l.profile}?v=${l.etag}`),
    getTranscribeStatus: vi.fn(),
    getAssetTranscript: vi.fn(),
    getOcrStatus: vi.fn(),
    getAssetOcr: vi.fn(),
  },
}));

function asset(overrides: Partial<Asset> = {}): Asset {
  return {
    id: 7,
    nodeUuid: "uuid-7",
    filePath: "/archive/photo.jpg",
    fileName: "photo.jpg",
    fileExt: "jpg",
    sizeBytes: 40 * 1024 * 1024,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "LINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
    ...overrides,
  };
}

const status: TranscribeStatus = {
  enabled: true, configured: true, reachable: true, model: "whisper", transcribed: 2, backlog: 1, failed: 0, skipped: 0,
};
const transcript: AssetTranscript = {
  nodeId: 7,
  language: "German",
  model: "whisper",
  state: "DONE",
  segments: [
    { startMs: 0, endMs: 2100, text: "Wir fliegen." },
    { startMs: 2500, endMs: 4600, text: "Links ist die Gondel." },
  ],
};
const ocrStatus: OcrStatus = {
  enabled: true, configured: true, reachable: true, minConfidence: 60, maxFramesPerClip: 20,
  scanned: 4, backlog: 1, failed: 0, skipped: 0,
};
const assetOcr: AssetOcr = {
  nodeId: 7,
  state: "DONE",
  lines: [
    { frameMs: 1000, text: "SZENE 12 TAKE 3", confidence: 0.97 },
    { frameMs: 45000, text: "HARBOR STREET COFFEE", confidence: 0.91 },
  ],
};

function renderPreview(props: React.ComponentProps<typeof AssetMediaPreview>) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <AssetMediaPreview {...props} />
    </QueryClientProvider>,
  );
  return client;
}

describe("AssetMediaPreview", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getTranscribeStatus).mockResolvedValue({ ...status, enabled: false });
    vi.mocked(api.getAssetTranscript).mockResolvedValue(transcript);
    vi.mocked(api.getOcrStatus).mockResolvedValue({ ...ocrStatus, enabled: false });
    vi.mocked(api.getAssetOcr).mockResolvedValue(assetOcr);
  });

  it("previews an image from its thumbnail and streams the master only in the lightbox", async () => {
    renderPreview({ asset: asset() });

    const preview = screen.getByTestId("asset-image-preview");
    expect(within(preview).getByRole("img", { name: "photo.jpg" })).toHaveAttribute(
      "src",
      "/api/v1/assets/7/thumbnail",
    );
    expect(document.querySelector('img[src="/api/v1/assets/7/stream"]')).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: /view full resolution/i }));
    const lightbox = screen.getByRole("dialog", { name: "photo.jpg" });
    expect(within(lightbox).getByRole("img", { name: "photo.jpg" })).toHaveAttribute(
      "src",
      "/api/v1/assets/7/stream",
    );
    expect(screen.getByTestId("lightbox-close-button")).toHaveFocus();

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("shows the thumbnail placeholder, not the master, while an image thumbnail is pending", () => {
    renderPreview({ asset: asset({ thumbState: "PENDING" }) });
    expect(screen.getByRole("status", { name: "Thumbnail generating" })).toBeInTheDocument();
    expect(document.querySelector('img[src="/api/v1/assets/7/stream"]')).toBeNull();
  });

  it("plays video from the stream with the thumbnail as poster", () => {
    renderPreview({ asset: asset({ fileName: "clip.mp4", fileExt: "mp4", fastHash: "f00", thumbVersion: "1", thumbUpdatedAt: 100 }) });
    const video = screen.getByTestId("asset-video-player");
    expect(video).toHaveAttribute("poster", "/api/v1/assets/7/thumbnail");
    expect(api.thumbnailUrl).toHaveBeenCalledWith(7, "100");
    expect(video.querySelector("source")).toHaveAttribute("src", "/api/v1/assets/7/stream");
    expect(video.querySelector("source")).toHaveAttribute("type", "video/mp4");
  });

  it("plays audio from the stream", () => {
    renderPreview({ asset: asset({ fileName: "take.wav", fileExt: "wav" }) });
    expect(screen.getByTestId("asset-audio-player")).toHaveAttribute("src", "/api/v1/assets/7/stream");
  });

  it("falls back to the generated thumbnail for RAW and other formats", () => {
    renderPreview({ asset: asset({ fileName: "DSC0001.ARW", fileExt: "ARW" }) });
    expect(screen.getByRole("img", { name: "DSC0001.ARW" })).toHaveAttribute("src", "/api/v1/assets/7/thumbnail");
    expect(screen.getByText("Preview (Generated Thumbnail)")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /view full resolution/i })).not.toBeInTheDocument();
  });

  it("switches between an original and its proxy", async () => {
    const original = asset({ id: 1, fileName: "clip.mov", fileExt: "mov" });
    const proxy = asset({ id: 2, fileName: "clip_proxy.mp4", fileExt: "mp4" });
    const lineage: LineageResponse = {
      rootId: 1,
      nodes: [original, proxy],
      edges: [
        {
          id: 9,
          sourceNodeId: 1,
          targetNodeId: 2,
          relationshipType: "PROXY_OF",
          confidence: 1,
          reviewState: "CONFIRMED",
          resolver: "test",
        },
      ],
    };
    renderPreview({ asset: original, lineage });

    const source = () => screen.getByTestId("asset-video-player").querySelector("source");
    expect(source()).toHaveAttribute("src", "/api/v1/assets/1/stream");

    await userEvent.click(screen.getByRole("button", { name: /proxy \(mp4\)/i }));
    expect(source()).toHaveAttribute("src", "/api/v1/assets/2/stream");
    expect(screen.getByText(/viewing linked proxy: clip_proxy\.mp4/i)).toBeInTheDocument();
  });

  describe("DJI flight log", () => {
    const video = asset({ id: 1, fileName: "DJI_0001.MP4", fileExt: "mp4" });
    const srt = asset({ id: 2, fileName: "DJI_0001.SRT", fileExt: "srt" });
    const lrf = asset({ id: 3, fileName: "DJI_0001.LRF", fileExt: "lrf" });
    const edge = (id: number, target: number): Edge => ({
      id,
      sourceNodeId: 1,
      targetNodeId: target,
      relationshipType: "PROXY_OF",
      confidence: 0.9,
      reviewState: "AUTO_ACCEPTED",
      resolver: "test",
    });

    it("is not offered as a proxy source", () => {
      const lineage: LineageResponse = { rootId: 1, nodes: [video, srt], edges: [edge(9, 2)] };
      renderPreview({ asset: video, lineage });
      expect(screen.queryByRole("button", { name: /proxy/i })).not.toBeInTheDocument();
    });

    it("does not hide a real proxy when its edge comes last", () => {
      const lineage: LineageResponse = { rootId: 1, nodes: [video, lrf, srt], edges: [edge(8, 3), edge(9, 2)] };
      renderPreview({ asset: video, lineage });
      expect(screen.getByRole("button", { name: /proxy \(lrf\)/i })).toBeInTheDocument();
    });
  });

  it("lists the recognised on-screen text and seeks to its frame", async () => {
    vi.mocked(api.getOcrStatus).mockResolvedValue(ocrStatus);
    renderPreview({ asset: asset({ fileExt: "mp4" }) });
    const video = screen.getByTestId<HTMLVideoElement>("asset-video-player");

    const panel = await screen.findByRole("region", { name: "On-screen text" });
    expect(within(panel).getByText("SZENE 12 TAKE 3")).toBeInTheDocument();
    expect(within(panel).getByText("HARBOR STREET COFFEE")).toBeInTheDocument();
    expect(within(panel).getByText("97%")).toBeInTheDocument();

    await userEvent.click(within(panel).getByRole("button", { name: "Seek to 0:45 HARBOR STREET COFFEE" }));
    expect(video.currentTime).toBe(45);
  });

  it("shows, filters and seeks to transcript segments", async () => {
    vi.mocked(api.getTranscribeStatus).mockResolvedValue(status);
    renderPreview({ asset: asset({ fileExt: "mp4" }), startMs: 2500 });
    const video = screen.getByTestId<HTMLVideoElement>("asset-video-player");
    expect(video.querySelector("source")).toHaveAttribute("src", "/api/v1/assets/7/stream#t=2.5");

    const panel = await screen.findByRole("region", { name: "Transcript" });
    expect(within(panel).getByText("Language: German · Model: whisper")).toBeInTheDocument();
    expect(within(panel).getByText("Wir fliegen.")).toBeInTheDocument();
    await userEvent.type(within(panel).getByRole("searchbox"), "GONDEL");
    expect(within(panel).queryByText("Wir fliegen.")).not.toBeInTheDocument();

    await userEvent.click(within(panel).getByRole("button", { name: "Seek to 0:02 Links ist die Gondel." }));
    expect(video.currentTime).toBe(2.5);

    fireEvent.error(video.querySelector("source")!);
    expect(within(panel).getByText("0:02")).toBeInTheDocument();
    expect(within(panel).queryByRole("button")).not.toBeInTheDocument();

    fireEvent.loadedMetadata(video);
    expect(within(panel).getByRole("button", { name: /seek to 0:02/i })).toBeInTheDocument();
  });

  it("shows the timestamps for footage without a playable preview", async () => {
    vi.mocked(api.getTranscribeStatus).mockResolvedValue(status);
    renderPreview({ asset: asset({ fileName: "clip.braw", fileExt: "braw" }), startMs: 2500 });

    const panel = await screen.findByRole("region", { name: "Transcript" });
    expect(within(panel).getByText("0:02")).toBeInTheDocument();
    expect(within(panel).queryByRole("button")).not.toBeInTheDocument();
    expect(screen.getByText("Transcript match at 0:02")).toBeInTheDocument();
  });

  it("hides the panel and skips the transcript request when disabled", async () => {
    const client = renderPreview({ asset: asset({ fileExt: "mp4" }) });
    await waitFor(() => expect(client.getQueryState(["transcribe-status"])?.status).toBe("success"));

    expect(screen.queryByRole("region", { name: "Transcript" })).not.toBeInTheDocument();
    expect(api.getAssetTranscript).not.toHaveBeenCalled();
  });

  it("finds the inherited transcript on a telemetry proxy without a time link", async () => {
    vi.mocked(api.getTranscribeStatus).mockResolvedValue(status);
    vi.mocked(api.getAssetTranscript).mockResolvedValue({ ...transcript, sourceNodeId: 1 });
    const sidecar = asset({ fileName: "clip.srt", fileExt: "srt" });
    renderPreview({
      asset: sidecar,
      lineage: {
        rootId: sidecar.id,
        nodes: [asset({ id: 1, fileName: "clip.mp4", fileExt: "mp4" }), sidecar],
        edges: [{
          id: 9, sourceNodeId: 1, targetNodeId: sidecar.id, relationshipType: "PROXY_OF",
          confidence: 1, reviewState: "AUTO_ACCEPTED", resolver: "test",
        }],
      },
    });

    expect(await screen.findByRole("region", { name: "Transcript" })).toHaveTextContent("Links ist die Gondel.");
    expect(api.getAssetTranscript).toHaveBeenCalledWith(sidecar.id);
  });

  describe("display LUT", () => {
    const lut = { profile: "dlog_m", camera: "Osmo Pocket 3", etag: "preview-test" };
    const cube = "LUT_3D_SIZE 2\n0 0 0\n1 0 0\n0 1 0\n1 1 0\n0 0 1\n1 0 1\n0 1 1\n1 1 1\n";

    beforeEach(() => {
      localStorage.clear();
      const gl = new Proxy({} as Record<string, unknown>, {
        get: (_, prop: string) => (/^[A-Z0-9_]+$/.test(prop) ? prop : vi.fn(() => ({}))),
      });
      vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation((() => gl) as never);
      vi.stubGlobal("fetch", vi.fn(async () => new Response(cube)));
    });
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    it("grades a log video by default and toggles back to log", async () => {
      renderPreview({ asset: asset({ fileName: "clip.mp4", fileExt: "mp4", displayLut: lut }) });
      await waitFor(() => expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "true"));
      expect(screen.getByTestId("asset-video-player").querySelector("source")).toHaveAttribute("src", "/api/v1/assets/7/stream");

      await userEvent.click(screen.getByRole("button", { name: "Log" }));
      expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "false");
    });

    it("grades a DJI LRF proxy with its own LUT hint", async () => {
      const master = asset({ id: 1, fileName: "clip.mp4", fileExt: "mp4", displayLut: lut });
      const proxy = asset({ id: 2, fileName: "clip.lrf", fileExt: "lrf", displayLut: lut });
      const lineage: LineageResponse = {
        rootId: 1,
        nodes: [master, proxy],
        edges: [{
          id: 9, sourceNodeId: 1, targetNodeId: 2, relationshipType: "PROXY_OF", confidence: 1,
          reviewState: "CONFIRMED", resolver: "test",
        }],
      };
      renderPreview({ asset: master, lineage });
      await userEvent.click(screen.getByRole("button", { name: /proxy \(lrf\)/i }));
      await waitFor(() => expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "true"));
      expect(screen.getByTestId("asset-video-player").querySelector("source")).toHaveAttribute("src", "/api/v1/assets/2/stream");
    });

    it("keeps a proxy without its own LUT hint plain under a log master", async () => {
      const master = asset({ id: 1, fileName: "clip.mp4", fileExt: "mp4", displayLut: lut });
      const proxy = asset({ id: 2, fileName: "clip.lrf", fileExt: "lrf" });
      const lineage: LineageResponse = {
        rootId: 1,
        nodes: [master, proxy],
        edges: [{
          id: 9, sourceNodeId: 1, targetNodeId: 2, relationshipType: "PROXY_OF", confidence: 1,
          reviewState: "CONFIRMED", resolver: "test",
        }],
      };
      renderPreview({ asset: master, lineage });
      await userEvent.click(screen.getByRole("button", { name: /proxy \(lrf\)/i }));
      expect(screen.queryByTestId("graded-video")).not.toBeInTheDocument();
      expect(screen.getByTestId("asset-video-player")).toBeInTheDocument();
    });

    it("plays a video with no LUT as the plain video", () => {
      renderPreview({ asset: asset({ fileName: "clip.mp4", fileExt: "mp4" }) });
      expect(screen.queryByTestId("graded-video")).not.toBeInTheDocument();
      expect(screen.getByTestId("asset-video-player")).toBeInTheDocument();
    });
  });
});
