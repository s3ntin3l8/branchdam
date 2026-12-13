// The asset peek's preview source, size and placement (docs/asset-list.md,
// "Peek").
import { api } from "../api/client";
import type { Asset } from "../api/types";
import { isVideo, storedPreviewOnHover } from "./assetView";
import { thumbnailVersion } from "./thumbnailVersion";
import { isPreviewableVideo } from "./videoMetadata";

// clip marks the server's preview clip, which has its own timeline.
export type PreviewSource = { kind: "video"; url: string; clip?: boolean } | { kind: "thumbnail" };

// previewSource is what the peek shows: the video proxy, else the server's
// preview clip, else an original the browser can play, else the thumbnail.
export function previewSource(a: Asset): PreviewSource {
  if (a.previewNodeId) return { kind: "video", url: api.streamUrl(a.previewNodeId) };
  if (a.previewClip) return { kind: "video", url: api.previewClipUrl(a.id), clip: true };
  // /stream refuses these two.
  const served = a.lifecycleState !== "MISSING" && a.lifecycleState !== "ARCHIVED";
  if (served && isPreviewableVideo(a.fileExt.replace(/^\./, ""))) {
    return { kind: "video", url: api.streamUrl(a.id, thumbnailVersion(a)) };
  }
  return { kind: "thumbnail" };
}

// Where a video starts: at the search match, else undefined (10 % in).
export function matchStartMs(a: Asset): number | undefined {
  if (a.smartMatch && isVideo(a)) return a.smartMatch.frameMs;
  return a.transcriptMatch?.startMs;
}

export const MEDIA_HEIGHT = 540;
export const MAX_MEDIA_WIDTH = 960;
// The details block is a fixed height, so the peek keeps its place when the
// asset's details arrive.
export const DETAILS_HEIGHT = 92;
const MIN_WIDTH = 320;
const BORDER = 2;

export interface PeekSize {
  width: number;
  height: number;
  mediaWidth: number;
  mediaHeight: number;
}

// peekSize sizes the media area by the asset's aspect ratio (3:2 when
// unknown) and scales it until the whole peek fits 90 % of the viewport's
// width and 70 % of its height.
export function peekSize(a: Asset, viewportWidth: number, viewportHeight: number): PeekSize {
  const aspect = a.displayWidth && a.displayHeight ? a.displayWidth / a.displayHeight : 3 / 2;
  const natural = Math.min(MAX_MEDIA_WIDTH, MEDIA_HEIGHT * aspect);
  const maxWidth = viewportWidth * 0.9 - BORDER;
  const maxHeight = viewportHeight * 0.7 - DETAILS_HEIGHT - BORDER;
  const scale = Math.max(0, Math.min(1, maxWidth / natural, maxHeight / MEDIA_HEIGHT));
  const mediaWidth = Math.round(natural * scale);
  const mediaHeight = Math.round(MEDIA_HEIGHT * scale);
  return {
    mediaWidth,
    mediaHeight,
    width: Math.max(mediaWidth, Math.min(MIN_WIDTH, Math.floor(maxWidth))) + BORDER,
    height: mediaHeight + DETAILS_HEIGHT + BORDER,
  };
}

export interface Box {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

const GAP = 8;

const clamp = (value: number, min: number, max: number) => Math.max(min, Math.min(value, max));

// placePeek puts the peek beside its trigger (right, left, below or above,
// whichever holds it completely), else centred over the visible part of the
// list.
export function placePeek(
  anchor: Box,
  size: { width: number; height: number },
  viewport: { width: number; height: number },
  list: Box,
): { left: number; top: number } {
  const maxLeft = viewport.width - size.width - GAP;
  const maxTop = viewport.height - size.height - GAP;
  const besideTop = clamp((anchor.top + anchor.bottom - size.height) / 2, GAP, maxTop);
  const stackedLeft = clamp((anchor.left + anchor.right - size.width) / 2, GAP, maxLeft);
  const places = [
    { left: anchor.right + GAP, top: besideTop },
    { left: anchor.left - GAP - size.width, top: besideTop },
    { left: stackedLeft, top: anchor.bottom + GAP },
    { left: stackedLeft, top: anchor.top - GAP - size.height },
  ];
  const fits = places.find((p) => p.left >= GAP && p.left <= maxLeft && p.top >= GAP && p.top <= maxTop);
  if (fits) return fits;
  const middle = (from: number, to: number, limit: number) => (Math.max(from, 0) + Math.min(to, limit)) / 2;
  return {
    left: clamp(middle(list.left, list.right, viewport.width) - size.width / 2, 0, Math.max(0, viewport.width - size.width)),
    top: clamp(middle(list.top, list.bottom, viewport.height) - size.height / 2, 0, Math.max(0, viewport.height - size.height)),
  };
}

// Hover opens nothing when turned off, on a touch device, or with data saver.
export function hoverPreviewAllowed(): boolean {
  if (!storedPreviewOnHover()) return false;
  if ((navigator as Navigator & { connection?: { saveData?: boolean } }).connection?.saveData) return false;
  return !window.matchMedia?.("(hover: none)")?.matches;
}
