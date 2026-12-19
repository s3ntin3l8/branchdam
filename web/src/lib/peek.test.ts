import { afterEach, describe, expect, it } from "vitest";
import type { Asset } from "../api/types";
import { matchStartMs, peekSize, placePeek, previewSource } from "./peek";

const asset = (overrides: Partial<Asset> = {}) =>
  ({ id: 1, fileName: "a.mp4", fileExt: "mp4", lifecycleState: "ACTIVE", thumbState: "READY", ...overrides }) as Asset;

afterEach(() => window.localStorage.clear());

describe("previewSource", () => {
  it("plays the proxy first", () => {
    expect(previewSource(asset({ previewNodeId: 7 }))).toEqual({ kind: "video", url: "/api/v1/assets/7/stream" });
    expect(previewSource(asset({ fileExt: "braw", previewNodeId: 7 })).kind).toBe("video");
  });
  it("plays the preview clip before the original", () => {
    const clip = { kind: "video", url: "/api/v1/assets/1/preview-clip", clip: true };
    expect(previewSource(asset({ previewClip: true }))).toEqual(clip);
    expect(previewSource(asset({ fileExt: "mts", previewClip: true }))).toEqual(clip);
    expect(previewSource(asset({ previewClip: true, previewNodeId: 7 }))).toEqual({ kind: "video", url: "/api/v1/assets/7/stream" });
  });
  it("plays a previewable original without a proxy", () => {
    expect(previewSource(asset({ fileExt: ".MOV" }))).toEqual({ kind: "video", url: "/api/v1/assets/1/stream" });
  });
  it("carries the display LUT of a log proxy or original, never of the clip", () => {
    const displayLut = { profile: "dlog_m", etag: "e" };
    expect(previewSource(asset({ previewNodeId: 7, displayLut }))).toEqual({ kind: "video", url: "/api/v1/assets/7/stream", lut: displayLut });
    expect(previewSource(asset({ displayLut }))).toMatchObject({ lut: displayLut });
    expect(previewSource(asset({ previewClip: true, displayLut }))).not.toHaveProperty("lut");
  });
  it("falls back to the thumbnail", () => {
    expect(previewSource(asset({ fileExt: "mts" })).kind).toBe("thumbnail");
    expect(previewSource(asset({ fileExt: "jpg" })).kind).toBe("thumbnail");
    expect(previewSource(asset({ lifecycleState: "MISSING" })).kind).toBe("thumbnail");
  });
});

describe("matchStartMs", () => {
  it("takes the smart match, then the transcript match", () => {
    const transcriptMatch = { startMs: 9000, text: "hi" };
    expect(matchStartMs(asset({ smartMatch: { score: 1, frameMs: 0 }, transcriptMatch }))).toBe(0);
    expect(matchStartMs(asset({ transcriptMatch }))).toBe(9000);
    expect(matchStartMs(asset())).toBeUndefined();
  });
});

describe("peekSize", () => {
  it("is 540 px tall with the asset's aspect, up to 960 px wide", () => {
    const size = (displayWidth?: number, displayHeight?: number) => peekSize(asset({ displayWidth, displayHeight }), 1920, 1080);
    expect(size(3840, 2160)).toMatchObject({ mediaWidth: 960, mediaHeight: 540 });
    expect(size(2160, 3840)).toMatchObject({ mediaWidth: 304, mediaHeight: 540 });
    expect(size(6000, 1000)).toMatchObject({ mediaWidth: 960, mediaHeight: 540 });
    expect(size()).toMatchObject({ mediaWidth: 810, mediaHeight: 540 });
  });
  it("fits the whole peek in 90 % of the width and 70 % of the height", () => {
    for (const [width, height] of [[800, 600], [500, 1200], [360, 640]]) {
      const size = peekSize(asset({ displayWidth: 1920, displayHeight: 1080 }), width, height);
      expect(size.width).toBeLessThanOrEqual(width * 0.9);
      expect(size.height).toBeLessThanOrEqual(height * 0.7);
      expect(size.mediaHeight).toBeLessThan(540);
      expect(size.mediaWidth / size.mediaHeight).toBeCloseTo(16 / 9, 1);
    }
  });
});

describe("placePeek", () => {
  const viewport = { width: 1600, height: 900 };
  const size = { width: 400, height: 300 };
  const list = { left: 0, top: 100, right: 1600, bottom: 2000 };
  const at = (left: number, top: number, right: number, bottom: number) => placePeek({ left, top, right, bottom }, size, viewport, list);

  it("goes right, left, below or above, whichever fits", () => {
    expect(at(100, 400, 200, 500)).toEqual({ left: 208, top: 300 });
    expect(at(1400, 400, 1500, 500)).toEqual({ left: 992, top: 300 });
    expect(at(100, 100, 1500, 200)).toEqual({ left: 600, top: 208 });
    expect(at(100, 700, 1500, 800)).toEqual({ left: 600, top: 392 });
  });
  it("otherwise centres over the visible list", () => {
    expect(at(100, 200, 1500, 800)).toEqual({ left: 600, top: 350 });
  });
});
