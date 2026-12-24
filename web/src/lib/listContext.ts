import type { AssetListParams } from "../api/types";

// The list context is what an asset opened from the asset list needs to step
// through that list: the list page's own query string (for "Back to list"),
// the API params the list was read with, and the asset's position in it. The
// params are carried resolved rather than re-derived from the query string, so
// the detail page asks for exactly the list the user saw.
export interface ListContext {
  search: string;
  params: AssetListParams;
  // Zero-based position in the whole list, not on one page.
  pos: number;
}

// The asset table's page size. Stepping reads the same pages, so it shares the
// table's query cache.
export const LIST_PAGE_SIZE = 50;

export const LIST_CONTEXT_PARAM = "ctx";

// The params assetFilterQuery calls string methods on.
const STRING_PARAMS = ["q", "tag", "person", "location", "label", "device", "fps", "smart"];

export function encodeListContext({ search, params, pos }: ListContext): string {
  return JSON.stringify({ search, params, pos });
}

// parseListContext returns null for anything that isn't a whole context: the
// ?ctx= param can be typed by anyone.
export function parseListContext(raw: unknown): ListContext | null {
  if (typeof raw !== "string") return null;
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return null;
  }
  const { search, params, pos } = (value ?? {}) as Partial<Record<keyof ListContext, unknown>>;
  if (typeof search !== "string" || !Number.isSafeInteger(pos) || (pos as number) < 0) return null;
  if (typeof params !== "object" || params === null || Array.isArray(params)) return null;
  const entries = Object.entries(params);
  const valid = entries.every(([key, v]) =>
    STRING_PARAMS.includes(key) ? typeof v === "string" : ["string", "number", "boolean"].includes(typeof v),
  );
  if (!valid) return null;
  const filters = Object.fromEntries(entries.filter(([key]) => key !== "limit" && key !== "offset"));
  return { search, params: filters as AssetListParams, pos: pos as number };
}
