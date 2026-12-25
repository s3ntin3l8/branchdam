import type { Asset, AssetQueryParams, LocationPointFilters } from "../api/types";
import {
  altitudeFromParams,
  durationFromParams,
  fpsFromParams,
  colorProfileFromParams,
  orientationFromParams,
  hdrFromParams,
  mediaTypeFromParams,
  minQualityFromParams,
  originValuesFromParams,
  publishedValuesFromParams,
  pickValuesFromParams,
  positiveInt,
} from "./collectionParams";
import { localDayStart } from "./fileMetadata";

// assetFilterQuery encodes the asset list's filters (the server's
// ListAssetsInput) as query params. The asset list sends these plus paging;
// the metadata export sends exactly the same params without paging, so the
// two can never drift apart.
function appendStringParam(qs: URLSearchParams, key: string, value?: string | string[], trim = false): void {
  if (value === undefined) return;
  const list = Array.isArray(value) ? value : [value];
  for (const item of list) {
    const v = trim ? item.trim() : item;
    if (v) qs.append(key, v);
  }
}

function appendNumberParam(qs: URLSearchParams, key: string, value?: number | number[]): void {
  if (value === undefined) return;
  const list = Array.isArray(value) ? value : [value];
  for (const item of list) {
    if (item) qs.append(key, String(item));
  }
}

export function assetFilterQuery(params: AssetQueryParams): URLSearchParams {
  const qs = new URLSearchParams();
  if (params.collection) qs.set("collection", String(params.collection));
  if (params.collection && params.collectionPreview) qs.set("collectionPreview", "true");
  appendStringParam(qs, "cameraMake", params.cameraMake);
  appendStringParam(qs, "cameraModel", params.cameraModel);
  appendStringParam(qs, "mediaType", params.mediaType);
  if (params.minDuration !== undefined) qs.set("minDuration", String(params.minDuration));
  if (params.maxDuration !== undefined) qs.set("maxDuration", String(params.maxDuration));
  appendStringParam(qs, "graphStatus", params.graphStatus);
  appendNumberParam(qs, "storageLocationId", params.storageLocationId);
  appendStringParam(qs, "lifecycleState", params.lifecycleState);
  if (params.unlinkedOnly) qs.set("unlinkedOnly", "true");
  if (params.includeCompanions) qs.set("includeCompanions", "true");
  if (params.stack === false) qs.set("stack", "false");
  if (params.uploadedByUserId) qs.set("uploadedByUserId", String(params.uploadedByUserId));
  if (params.q?.trim()) qs.set("q", params.q.trim());
  if (params.tag?.trim()) qs.set("tag", params.tag.trim());
  appendStringParam(qs, "person", params.person, true);
  if (params.personId) qs.set("personId", params.personId);
  appendStringParam(qs, "location", params.location, true);
  if (params.capturedFrom) qs.set("capturedFrom", params.capturedFrom);
  if (params.capturedTo) qs.set("capturedTo", params.capturedTo);
  if (params.addedFrom) qs.set("addedFrom", params.addedFrom);
  if (params.addedTo) qs.set("addedTo", params.addedTo);
  if (params.minRating) qs.set("minRating", String(params.minRating));
  appendStringParam(qs, "label", params.label, true);
  if (params.undescribed) qs.set("undescribed", "true");
  if (params.hasMetadataConflicts) qs.set("hasMetadataConflicts", "true");
  if (params.editedNotExported) qs.set("editedNotExported", "true");
  if (params.final) qs.set("final", "true");
  if (params.editOutdated) qs.set("editOutdated", "true");
  appendStringParam(qs, "pick", params.pick);
  appendStringParam(qs, "origin", params.origin);
  appendStringParam(qs, "published", params.published);
  appendStringParam(qs, "device", params.device, true);
  if (params.minQuality) qs.set("minQuality", String(params.minQuality));
  if (params.minAltitude !== undefined && Number.isFinite(params.minAltitude)) {
    qs.set("minAltitude", String(params.minAltitude));
  }
  if (params.maxAltitude !== undefined && Number.isFinite(params.maxAltitude)) {
    qs.set("maxAltitude", String(params.maxAltitude));
  }
  appendStringParam(qs, "hdr", params.hdr);
  appendStringParam(qs, "colorProfile", params.colorProfile);
  if (params.orientation) qs.set("orientation", params.orientation);
  appendStringParam(qs, "fps", params.fps, true);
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
  "addedFrom",
  "addedTo",
  "minRating",
  "label",
  "undescribed",
  "hasMetadataConflicts",
  "editedNotExported",
  "final",
  "editOutdated",
  "pick",
  "origin",
  "published",
  "device",
  "minQuality",
  "minAltitude",
  "maxAltitude",
  "hdr",
  "colorProfile",
  "orientation",
  "fps",
  "smart",
] as const;

function parseStringListParam(searchParams: URLSearchParams, key: string): string | string[] | undefined {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of searchParams.getAll(key)) {
    const v = raw.trim();
    if (v && !seen.has(v)) {
      seen.add(v);
      out.push(v);
    }
  }
  if (out.length === 0) return undefined;
  return out.length === 1 ? out[0] : out;
}

export function parseAssetFilterParams(searchParams: URLSearchParams): LocationPointFilters {
  const filters: LocationPointFilters = {};
  const collection = positiveInt(searchParams.get("collection"));
  if (collection !== undefined) filters.collection = collection;
  const cameraMake = parseStringListParam(searchParams, "cameraMake");
  if (cameraMake !== undefined) filters.cameraMake = cameraMake;
  const cameraModel = parseStringListParam(searchParams, "cameraModel");
  if (cameraModel !== undefined) filters.cameraModel = cameraModel;
  const mediaType = mediaTypeFromParams(searchParams);
  if (mediaType) filters.mediaType = mediaType;
  const { minDuration, maxDuration, invalidRange } = durationFromParams(searchParams);
  if (!invalidRange) {
    if (minDuration !== undefined) filters.minDuration = minDuration;
    if (maxDuration !== undefined) filters.maxDuration = maxDuration;
  }
  const graphStatus = parseStringListParam(searchParams, "graphStatus");
  if (graphStatus !== undefined) filters.graphStatus = graphStatus as Asset["graphStatus"] | Asset["graphStatus"][];
  const storageLocationIds = searchParams
    .getAll("storageLocationId")
    .map(positiveInt)
    .filter((v): v is number => v !== undefined);
  if (storageLocationIds.length === 1) filters.storageLocationId = storageLocationIds[0];
  else if (storageLocationIds.length > 1) filters.storageLocationId = storageLocationIds;
  const lifecycleState = parseStringListParam(searchParams, "lifecycleState");
  if (lifecycleState !== undefined) {
    filters.lifecycleState = lifecycleState as Asset["lifecycleState"] | Asset["lifecycleState"][];
  }
  if (searchParams.get("unlinkedOnly") === "true") filters.unlinkedOnly = true;
  if (searchParams.get("includeCompanions") === "true") filters.includeCompanions = true;
  const uploadedByUserId = positiveInt(searchParams.get("uploadedByUserId"));
  if (uploadedByUserId !== undefined) filters.uploadedByUserId = uploadedByUserId;
  const q = searchParams.get("q")?.trim();
  if (q) filters.q = q;
  const tag = searchParams.get("tag")?.trim();
  if (tag) filters.tag = tag;
  const person = parseStringListParam(searchParams, "person");
  if (person !== undefined) filters.person = person;
  const location = parseStringListParam(searchParams, "location");
  if (location !== undefined) filters.location = location;
  const rawCapturedFrom = searchParams.get("capturedFrom")?.trim();
  if (rawCapturedFrom) filters.capturedFrom = localDayStart(rawCapturedFrom) ?? rawCapturedFrom;
  const rawCapturedTo = searchParams.get("capturedTo")?.trim();
  if (rawCapturedTo) filters.capturedTo = localDayStart(rawCapturedTo, 1) ?? rawCapturedTo;
  const rawAddedFrom = searchParams.get("addedFrom")?.trim();
  if (rawAddedFrom) filters.addedFrom = localDayStart(rawAddedFrom) ?? rawAddedFrom;
  const rawAddedTo = searchParams.get("addedTo")?.trim();
  if (rawAddedTo) filters.addedTo = localDayStart(rawAddedTo, 1) ?? rawAddedTo;
  const minRating = positiveInt(searchParams.get("minRating"));
  if (minRating !== undefined && minRating <= 5) filters.minRating = minRating;
  const label = parseStringListParam(searchParams, "label");
  if (label !== undefined) filters.label = label;
  if (searchParams.get("undescribed") === "true") filters.undescribed = true;
  if (searchParams.get("hasMetadataConflicts") === "true") filters.hasMetadataConflicts = true;
  if (searchParams.get("editedNotExported") === "true") filters.editedNotExported = true;
  if (searchParams.get("final") === "true") filters.final = true;
  if (searchParams.get("editOutdated") === "true") filters.editOutdated = true;
  const pick = pickValuesFromParams(searchParams);
  if (pick.length === 1) filters.pick = pick[0];
  else if (pick.length > 1) filters.pick = pick;
  const origin = originValuesFromParams(searchParams);
  if (origin.length === 1) filters.origin = origin[0];
  else if (origin.length > 1) filters.origin = origin;
  const published = publishedValuesFromParams(searchParams);
  if (published.length === 1) filters.published = published[0];
  else if (published.length > 1) filters.published = published;
  const device = parseStringListParam(searchParams, "device");
  if (device !== undefined) filters.device = device;
  const minQuality = minQualityFromParams(searchParams);
  if (minQuality !== undefined) filters.minQuality = minQuality;
  const minAltitude = altitudeFromParams(searchParams, "minAltitude");
  if (minAltitude !== undefined) filters.minAltitude = Number(minAltitude);
  const maxAltitude = altitudeFromParams(searchParams, "maxAltitude");
  if (maxAltitude !== undefined) filters.maxAltitude = Number(maxAltitude);
  const hdrVals = parseStringListParam(searchParams, "hdr");
  if (hdrVals !== undefined) {
    const valid = (Array.isArray(hdrVals) ? hdrVals : [hdrVals]).filter(
      (v): v is NonNullable<ReturnType<typeof hdrFromParams>> => v === "pq" || v === "hlg" || v === "none",
    );
    if (valid.length === 1) filters.hdr = valid[0];
    else if (valid.length > 1) filters.hdr = valid;
  }
  const colorProfileVals = parseStringListParam(searchParams, "colorProfile");
  if (colorProfileVals !== undefined) {
    const valid = (Array.isArray(colorProfileVals) ? colorProfileVals : [colorProfileVals]).filter(
      (v): v is NonNullable<ReturnType<typeof colorProfileFromParams>> => v === "log" || v === "hlg" || v === "normal",
    );
    if (valid.length === 1) filters.colorProfile = valid[0];
    else if (valid.length > 1) filters.colorProfile = valid;
  }
  const orientation = orientationFromParams(searchParams);
  if (orientation) filters.orientation = orientation;
  const fpsVals = searchParams.getAll("fps").filter(Boolean);
  if (fpsVals.length > 0) {
    const valid: string[] = [];
    for (const raw of fpsVals) {
      const parsed = fpsFromParams(new URLSearchParams([["fps", raw]]));
      if (parsed && !valid.includes(parsed)) valid.push(parsed);
    }
    if (valid.length === 1) filters.fps = valid[0];
    else if (valid.length > 1) filters.fps = valid;
  }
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
  if (filters.addedFrom || filters.addedTo) count++;
  if (filters.minRating !== undefined) count++;
  if (filters.label) count++;
  if (filters.undescribed) count++;
  if (filters.hasMetadataConflicts) count++;
  if (filters.editedNotExported) count++;
  if (filters.final) count++;
  if (filters.editOutdated) count++;
  if (filters.pick) count++;
  if (filters.origin) count++;
  if (filters.published) count++;
  if (filters.device) count++;
  if (filters.minQuality !== undefined) count++;
  if (filters.minAltitude !== undefined) count++;
  if (filters.maxAltitude !== undefined) count++;
  if (filters.hdr) count++;
  if (filters.colorProfile) count++;
  if (filters.orientation) count++;
  if (filters.fps) count++;
  if (filters.smart) count++;
  return count;
}
