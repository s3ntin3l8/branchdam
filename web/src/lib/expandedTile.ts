// Where an expanded tile is, and how far to scroll to show it
// (docs/asset-list.md, "Expanded tile").

import type { Asset } from "../api/types";
import { formatCamera } from "./assetColumns";
import { formatCaptureTime } from "./captureTime";

export const REVEAL_MARGIN = 8;

// The capture time and camera, as the strip shows them.
export function stripDetails(a: Asset): string[] {
  const capturedAt = a.capturedAtUnix === undefined ? undefined : formatCaptureTime(a.capturedAtUnix, a.captureUtcOffsetMin);
  const camera = a.cameraMake || a.cameraModel ? formatCamera(a.cameraMake, a.cameraModel) : undefined;
  return [capturedAt, camera].filter((part): part is string => Boolean(part));
}

// A tile's place in the grid, from the inline styles that position it and its
// row and section. Unlike its box on screen, a running animation doesn't move
// it.
export function placeInGrid(grid: Element, tile: HTMLElement): { x: number; y: number } {
  let x = 0;
  let y = 0;
  for (let el: HTMLElement | null = tile; el && el !== grid; el = el.parentElement) {
    x += parseFloat(el.style.left) || 0;
    y += parseFloat(el.style.top) || 0;
  }
  return { x, y };
}

// revealDelta is how far to scroll down (up when negative) to show a tile
// between viewTop, the lower edge of the sticky bars, and viewBottom.
export function revealDelta(tile: { top: number; height: number }, viewTop: number, viewBottom: number): number {
  const toTop = tile.top - viewTop;
  // Under the bars, or too tall to fit below them: line its top up there.
  if (toTop < 0 || tile.height > viewBottom - viewTop) return toTop;
  const bottom = tile.top + tile.height;
  return bottom > viewBottom ? Math.min(bottom + REVEAL_MARGIN - viewBottom, toTop) : 0;
}
