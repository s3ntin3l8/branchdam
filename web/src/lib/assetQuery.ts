import type { Asset, AssetMediaType, AssetQueryParams, LocationPointFilters, VideoHDR } from "../api/types";

// assetFilterQuery encodes the asset list's filters (the server's
// ListAssetsInput) as query params. The asset list sends these plus paging;
// the metadata export sends exactly the same params without paging, so the
// two can never drift apart.
export function assetFilterQuery(params: AssetQueryParams): URLSearchParams {
  const qs = new URLSearchParams();
  if (params.collection) qs.set("collection", String(params.collection));
  if (params.cameraMake) qs.set("cameraMake", params.cameraMake);
  if (params.cameraModel) qs.set("cameraModel", params.cameraModel);
  if (params.mediaType) qs.set("mediaType", params.mediaType);
  if (params.minDuration !== undefined) qs.set("minDuration", String(params.minDuration));
  if (params.maxDuration !== undefined) qs.set("maxDuration", String(params.maxDuration));
  if (params.graphStatus) qs.set("graphStatus", params.graphStatus);
  if (params.storageLocationId) qs.set("storageLocationId", String(params.storageLocationId));
  if (params.lifecycleState) qs.set("lifecycleState", params.lifecycleState);
  if (params.unlinkedOnly) qs.set("unlinkedOnly", "true");
  if (params.includeCompanions) qs.set("includeCompanions", "true");
  if (params.stack === false) qs.set("stack", "false");
  if (params.uploadedByUserId) qs.set("uploadedByUserId", String(params.uploadedByUserId));
  if (params.q?.trim()) qs.set("q", params.q.trim());
  if (params.tag?.trim()) qs.set("tag", params.tag.trim());
  if (params.person?.trim()) qs.set("person", params.person.trim());
  if (params.location?.trim()) qs.set("location", params.location.trim());
  if (params.capturedFrom) qs.set("capturedFrom", params.capturedFrom);
  if (params.capturedTo) qs.set("capturedTo", params.capturedTo);
  if (params.minRating) qs.set("minRating", String(params.minRating));
  if (params.label?.trim()) qs.set("label", params.label.trim());
  if (params.undescribed) qs.set("undescribed", "true");
  if (params.hasMetadataConflicts) qs.set("hasMetadataConflicts", "true");
  if (params.minQuality) qs.set("minQuality", String(params.minQuality));
  if (params.minAltitude !== undefined && Number.isFinite(params.minAltitude)) {
    qs.set("minAltitude", String(params.minAltitude));
  }
  if (params.maxAltitude !== undefined && Number.isFinite(params.maxAltitude)) {
    qs.set("maxAltitude", String(params.maxAltitude));
  }
  if (params.hdr) qs.set("hdr", params.hdr);
  if (params.fps?.trim()) qs.set("fps", params.fps.trim());
  if (params.smart?.trim()) qs.set("smart", params.smart.trim());
  // With smart the server defaults to relevance, so an explicit "newest"
  // must be sent; without it "newest" is the default and stays implicit.
  if (params.sort && (params.sort !== "newest" || params.smart?.trim())) qs.set("sort", params.sort);
  return qs;
}

const ASSET_FILTER_KEYS = [
  "collection",
  "cameraMake",
  "cameraModel",
  "mediaType",
  "minDuration",
  "maxDuration",
  "graphStatus",
  "storageLocationId",
  "lifecycleState",
  "unlinkedOnly",
  "includeCompanions",
  "uploadedByUserId",
  "q",
  "tag",
  "person",
  "location",
  "capturedFrom",
  "capturedTo",
  "minRating",
  "label",
  "undescribed",
  "hasMetadataConflicts",
  "minQuality",
  "minAltitude",
  "maxAltitude",
  "hdr",
  "fps",
  "smart",
] as const;

function parsePositiveInt(raw: string | null): number | undefined {
  if (!raw) return undefined;
  const n = Number(raw);
  return Number.isInteger(n) && n > 0 ? n : undefined;
}

function parseNonNegInt(raw: string | null): number | undefined {
  if (!raw) return undefined;
  const n = Number(raw);
  return Number.isInteger(n) && n >= 0 ? n : undefined;
}

function parseFiniteNum(raw: string | null): number | undefined {
  if (!raw) return undefined;
  const n = Number(raw);
  return Number.isFinite(n) ? n : undefined;
}

export function parseAssetFilterParams(searchParams: URLSearchParams): LocationPointFilters {
  const filters: LocationPointFilters = {};
  const collection = parsePositiveInt(searchParams.get("collection"));
  if (collection !== undefined) filters.collection = collection;
  const cameraMake = searchParams.get("cameraMake");
  if (cameraMake) filters.cameraMake = cameraMake;
  const cameraModel = searchParams.get("cameraModel");
  if (cameraModel) filters.cameraModel = cameraModel;
  const mediaType = searchParams.get("mediaType");
  if (mediaType) filters.mediaType = mediaType as AssetMediaType;
  const minDuration = parseNonNegInt(searchParams.get("minDuration"));
  if (minDuration !== undefined) filters.minDuration = minDuration;
  const maxDuration = parseNonNegInt(searchParams.get("maxDuration"));
  if (maxDuration !== undefined) filters.maxDuration = maxDuration;
  const graphStatus = searchParams.get("graphStatus");
  if (graphStatus) filters.graphStatus = graphStatus as Asset["graphStatus"];
  const storageLocationId = parsePositiveInt(searchParams.get("storageLocationId"));
  if (storageLocationId !== undefined) filters.storageLocationId = storageLocationId;
  const lifecycleState = searchParams.get("lifecycleState");
  if (lifecycleState) filters.lifecycleState = lifecycleState as Asset["lifecycleState"];
  if (searchParams.get("unlinkedOnly") === "true") filters.unlinkedOnly = true;
  if (searchParams.get("includeCompanions") === "true") filters.includeCompanions = true;
  const uploadedByUserId = parsePositiveInt(searchParams.get("uploadedByUserId"));
  if (uploadedByUserId !== undefined) filters.uploadedByUserId = uploadedByUserId;
  const q = searchParams.get("q")?.trim();
  if (q) filters.q = q;
  const tag = searchParams.get("tag")?.trim();
  if (tag) filters.tag = tag;
  const person = searchParams.get("person")?.trim();
  if (person) filters.person = person;
  const location = searchParams.get("location")?.trim();
  if (location) filters.location = location;
  const capturedFrom = searchParams.get("capturedFrom");
  if (capturedFrom) filters.capturedFrom = capturedFrom;
  const capturedTo = searchParams.get("capturedTo");
  if (capturedTo) filters.capturedTo = capturedTo;
  const minRating = parsePositiveInt(searchParams.get("minRating"));
  if (minRating !== undefined) filters.minRating = minRating;
  const label = searchParams.get("label")?.trim();
  if (label) filters.label = label;
  if (searchParams.get("undescribed") === "true") filters.undescribed = true;
  if (searchParams.get("hasMetadataConflicts") === "true") filters.hasMetadataConflicts = true;
  const minQuality = parsePositiveInt(searchParams.get("minQuality"));
  if (minQuality !== undefined) filters.minQuality = minQuality;
  const minAltitude = parseFiniteNum(searchParams.get("minAltitude"));
  if (minAltitude !== undefined) filters.minAltitude = minAltitude;
  const maxAltitude = parseFiniteNum(searchParams.get("maxAltitude"));
  if (maxAltitude !== undefined) filters.maxAltitude = maxAltitude;
  const hdr = searchParams.get("hdr");
  if (hdr) filters.hdr = hdr as VideoHDR;
  const fps = searchParams.get("fps")?.trim();
  if (fps) filters.fps = fps;
  const smart = searchParams.get("smart")?.trim();
  if (smart) filters.smart = smart;
  return filters;
}

export function clearAssetFilterParams(searchParams: URLSearchParams): URLSearchParams {
  const next = new URLSearchParams(searchParams);
  for (const key of ASSET_FILTER_KEYS) {
    next.delete(key);
  }
  return next;
}

// Counts active filters excluding collection (which is shown by name) and
// grouping capturedFrom/capturedTo as one capture-date filter.
export function countAssetFilters(filters: LocationPointFilters): number {
  let count = 0;
  if (filters.cameraMake) count++;
  if (filters.cameraModel) count++;
  if (filters.mediaType) count++;
  if (filters.minDuration !== undefined) count++;
  if (filters.maxDuration !== undefined) count++;
  if (filters.graphStatus) count++;
  if (filters.storageLocationId !== undefined) count++;
  if (filters.lifecycleState) count++;
  if (filters.unlinkedOnly) count++;
  if (filters.includeCompanions) count++;
  if (filters.uploadedByUserId !== undefined) count++;
  if (filters.q) count++;
  if (filters.tag) count++;
  if (filters.person) count++;
  if (filters.location) count++;
  if (filters.capturedFrom || filters.capturedTo) count++;
  if (filters.minRating !== undefined) count++;
  if (filters.label) count++;
  if (filters.undescribed) count++;
  if (filters.hasMetadataConflicts) count++;
  if (filters.minQuality !== undefined) count++;
  if (filters.minAltitude !== undefined) count++;
  if (filters.maxAltitude !== undefined) count++;
  if (filters.hdr) count++;
  if (filters.fps) count++;
  if (filters.smart) count++;
  return count;
}
