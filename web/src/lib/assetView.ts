// The asset list's per-browser view choices (docs/asset-list.md, "Asset list
// views"). Storage can be unavailable or full; the page then uses defaults.
import type { Asset } from "../api/types";

export type AssetView = "table" | "grid";

const VIEW_KEY = "branchdam.assetList.view";
const ROW_HEIGHT_KEY = "branchdam.assetList.rowHeight";
const PREVIEW_ON_HOVER_KEY = "branchdam.assetList.previewOnHover";
const LIST_QUERY_KEY = "branchdam.assetList.query";

export const MIN_ROW_HEIGHT = 100;
export const MAX_ROW_HEIGHT = 400;
export const ROW_HEIGHT_STEP = 20;
export const DEFAULT_ROW_HEIGHT = 180;

export function assetViewFrom(value: string | null): AssetView | undefined {
  return value === "grid" || value === "table" ? value : undefined;
}

function read(key: string): string | null {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function write(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // The choice then lasts only for this page.
  }
}

export const storedAssetView = () => assetViewFrom(read(VIEW_KEY));
export const storeAssetView = (view: AssetView) => write(VIEW_KEY, view);

export function clampRowHeight(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return DEFAULT_ROW_HEIGHT;
  const stepped = Math.round(value / ROW_HEIGHT_STEP) * ROW_HEIGHT_STEP;
  return Math.min(MAX_ROW_HEIGHT, Math.max(MIN_ROW_HEIGHT, stepped));
}

// undefined when this browser hasn't chosen one, so the server's default applies.
export function storedRowHeight(): number | undefined {
  const stored = Number(read(ROW_HEIGHT_KEY));
  return stored > 0 ? clampRowHeight(stored) : undefined;
}
export const storeRowHeight = (height: number) => write(ROW_HEIGHT_KEY, String(height));

// "Preview on hover" (Settings -> Appearance) is on unless turned off.
export const storedPreviewOnHover = () => read(PREVIEW_ON_HOVER_KEY) !== "false";
export const storePreviewOnHover = (on: boolean) => write(PREVIEW_ON_HOVER_KEY, String(on));

export function storedAssetListQuery(): string {
  try {
    const raw = window.sessionStorage.getItem(LIST_QUERY_KEY) ?? "";
    return raw.startsWith("?") ? raw.slice(1) : raw;
  } catch {
    return "";
  }
}

export function storeAssetListQuery(query: string): void {
  const clean = query.startsWith("?") ? query.slice(1) : query;
  try {
    if (clean) {
      window.sessionStorage.setItem(LIST_QUERY_KEY, clean);
    } else {
      window.sessionStorage.removeItem(LIST_QUERY_KEY);
    }
  } catch {
    // Storage can be unavailable or full; filters then last only for this page.
  }
}

export function clearAssetListQuery(): void {
  try {
    window.sessionStorage.removeItem(LIST_QUERY_KEY);
  } catch {
    // Ignore storage errors on sign-out.
  }
}

export function storedAssetsPath(): string {
  const query = storedAssetListQuery();
  return query ? `/assets?${query}` : "/assets";
}

// The video extensions the smart search worker samples frames from
// (internal/db/queries/smart_search.sql). A still matches as a whole, so
// only a video's match carries a meaningful frame time.
const VIDEO_EXTENSIONS = new Set([
  "mp4", "mov", "m4v", "mkv", "avi", "webm", "wmv", "mts", "m2ts", "ts", "3gp", "flv", "mpg", "mpeg", "mxf",
]);

export function isVideo(a: Asset): boolean {
  return VIDEO_EXTENSIONS.has(a.fileExt.toLowerCase().replace(/^\./, ""));
}
