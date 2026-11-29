import type { CollectionQuery } from "../api/types";

// The asset list page keeps its filters in the URL as strings; a smart
// collection stores them typed (internal/httpapi validateListParams).
// These two functions convert between the shapes.

const STRING_KEYS = ["q", "tag", "person", "location", "cameraModel", "graphStatus", "lifecycleState"] as const;

function positiveInt(raw: string | null): number | undefined {
  if (!raw) return undefined;
  const n = Number(raw);
  return Number.isInteger(n) && n > 0 ? n : undefined;
}

// collectionQueryFromParams builds the query to save from the list page's
// URL. page, sort and collection are view state, not filters, and are left
// out. "My uploads" is stored as the caller's literal user id, so a shared
// collection means the same uploads for everyone who opens it.
export function collectionQueryFromParams(params: URLSearchParams, myUserId: number): CollectionQuery {
  const query: CollectionQuery = {};
  for (const key of STRING_KEYS) {
    const value = params.get(key)?.trim();
    if (value) query[key] = value;
  }
  const storageLocationId = positiveInt(params.get("storageLocationId"));
  if (storageLocationId) query.storageLocationId = storageLocationId;
  if (params.get("unlinkedOnly") === "true") query.unlinkedOnly = true;
  const uploadedBy = params.get("myUploads") === "true" && myUserId > 0 ? myUserId : positiveInt(params.get("uploadedByUserId"));
  if (uploadedBy) query.uploadedByUserId = uploadedBy;
  return query;
}

// collectionHref is the asset list URL that shows a collection: its stored
// filters plus collection=<id>, which names it in a removable chip.
export function collectionHref(id: number, query: CollectionQuery): string {
  const params = new URLSearchParams();
  for (const key of STRING_KEYS) {
    const value = query[key];
    if (value) params.set(key, value);
  }
  if (query.storageLocationId) params.set("storageLocationId", String(query.storageLocationId));
  if (query.unlinkedOnly) params.set("unlinkedOnly", "true");
  if (query.uploadedByUserId) params.set("uploadedByUserId", String(query.uploadedByUserId));
  params.set("collection", String(id));
  return `/assets?${params.toString()}`;
}
