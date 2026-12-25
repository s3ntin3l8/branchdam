import type { AssetMediaType, AssetOrientation, AssetPublished, AssetOrigin, AssetPick, CollectionQuery, VideoColorProfile, VideoHDR } from "../api/types";
import { localDayStart } from "./fileMetadata";

// The asset list page keeps its filters in the URL as strings; a smart
// collection stores them typed (internal/httpapi validateListParams).
// These two functions convert between the shapes.

const SINGLE_STRING_KEYS = ["q", "smart", "tag"] as const;
const MULTI_STRING_KEYS = ["person", "location", "label", "device", "cameraMake", "cameraModel", "graphStatus", "lifecycleState"] as const;
const STRING_KEYS = [...SINGLE_STRING_KEYS, ...MULTI_STRING_KEYS] as const;

function collapseValues<T>(values: T[]): T | T[] | undefined {
  if (values.length === 0) return undefined;
  return values.length === 1 ? values[0] : values;
}

function parseMediaType(value: string | null): AssetMediaType | undefined {
  if (value === "photo" || value === "video" || value === "audio" || value === "timelapse" || value === "panorama") return value;
}

function parseFps(raw: string | null): string | undefined {
  const value = raw?.trim();
  if (!value || value.length > 16 || !/^\d+(\.\d+)?$/.test(value)) return undefined;
  const n = Number(value);
  return n > 0 && n <= 1000 ? value : undefined;
}

export function positiveInt(raw: string | null): number | undefined {
  if (!raw) return undefined;
  const n = Number(raw);
  return Number.isInteger(n) && n > 0 ? n : undefined;
}

export function minQualityFromParams(params: URLSearchParams): number | undefined {
  const value = positiveInt(params.get("minQuality"));
  return value !== undefined && value <= 100 ? value : undefined;
}

export function altitudeFromParams(params: URLSearchParams, key: "minAltitude" | "maxAltitude"): string | undefined {
  const raw = params.get(key)?.trim();
  if (!raw) return undefined;
  const n = Number(raw);
  return Number.isFinite(n) ? raw : undefined;
}

export function mediaTypeFromParams(params: URLSearchParams): AssetMediaType | undefined {
  return parseMediaType(params.get("mediaType"));
}

function parseDuration(raw: string): number | undefined {
  const value = raw.trim();
  const clock = /^(\d+):([0-5]\d)$/.exec(value);
  if (clock) {
    const seconds = Number(clock[1]) * 60 + Number(clock[2]);
    return Number.isSafeInteger(seconds) ? seconds : undefined;
  }
  const unit = /^(\d+)([sm]?)$/i.exec(value);
  if (!unit) return undefined;
  const seconds = Number(unit[1]) * (unit[2].toLowerCase() === "m" ? 60 : 1);
  return Number.isSafeInteger(seconds) ? seconds : undefined;
}

export function durationFromParams(params: URLSearchParams) {
  const minLength = params.get("minDuration") ?? "";
  const maxLength = params.get("maxDuration") ?? "";
  const minDuration = parseDuration(minLength);
  const maxDuration = parseDuration(maxLength);
  const invalidMin = minLength.trim() !== "" && minDuration === undefined;
  const invalidMax = maxLength.trim() !== "" && maxDuration === undefined;
  const invalidRange = minDuration !== undefined && maxDuration !== undefined && maxDuration <= minDuration;
  return { minLength, maxLength, minDuration, maxDuration, invalidMin, invalidMax, invalidRange };
}

const PICK_VALUES: readonly AssetPick[] = ["pick", "reject"];

export function pickValuesFromParams(params: URLSearchParams): AssetPick[] {
  const seen = new Set<AssetPick>();
  const out: AssetPick[] = [];
  for (const raw of params.getAll("pick")) {
    const value = PICK_VALUES.find((v) => v === raw);
    if (value && !seen.has(value)) {
      seen.add(value);
      out.push(value);
    }
  }
  return out;
}

export const PUBLISHED_OPTIONS: readonly { value: AssetPublished; label: string }[] = [
  { value: "yes", label: "Published" },
  { value: "pending", label: "Pending" },
  { value: "conflict", label: "Conflict" },
  { value: "no", label: "Not published" },
];

export function publishedValuesFromParams(params: URLSearchParams): AssetPublished[] {
  const raw = params.getAll("published");
  return PUBLISHED_OPTIONS.map((o) => o.value).filter((v) => raw.includes(v));
}

export const ORIGIN_OPTIONS: readonly { value: AssetOrigin; label: string }[] = [
  { value: "mobile", label: "Phone" },
  { value: "agent", label: "Desktop agent" },
  { value: "browser", label: "Browser upload" },
  { value: "scan", label: "Scan" },
  { value: "inbox", label: "Inbox" },
];

export function originValuesFromParams(params: URLSearchParams): AssetOrigin[] {
  const raw = params.getAll("origin");
  return ORIGIN_OPTIONS.map((o) => o.value).filter((v) => raw.includes(v));
}

const HDR_VALUES: readonly VideoHDR[] = ["pq", "hlg", "none"];

// hdrFromParams is ?hdr= when it is a value the server accepts; anything
// else is ignored (not sent, not counted as a filter), like a bad ?minRating=.
export function hdrFromParams(params: URLSearchParams): VideoHDR | undefined {
  const raw = params.get("hdr");
  return HDR_VALUES.find((v) => v === raw);
}

const COLOR_PROFILE_VALUES: readonly VideoColorProfile[] = ["log", "hlg", "normal"];

// colorProfileFromParams is ?colorProfile= when it is a value the server
// accepts; anything else is ignored.
export function colorProfileFromParams(params: URLSearchParams): VideoColorProfile | undefined {
  const raw = params.get("colorProfile");
  return COLOR_PROFILE_VALUES.find((v) => v === raw);
}

const ORIENTATION_VALUES: readonly AssetOrientation[] = ["landscape", "portrait", "square"];

// orientationFromParams is ?orientation= when it is a value the server
// accepts; anything else is ignored.
export function orientationFromParams(params: URLSearchParams): AssetOrientation | undefined {
  const raw = params.get("orientation");
  return ORIENTATION_VALUES.find((v) => v === raw);
}

// fpsFromParams is ?fps= when it is a plain positive decimal the server
// accepts (at most 16 characters, above 0 and at most 1000); it keeps the
// URL's own spelling ("29.97"). Hex, exponents and the like are ignored.
export function fpsFromParams(params: URLSearchParams): string | undefined {
  return parseFps(params.get("fps"));
}

// collectionQueryFromParams builds the query to save from the list page's
// URL. page, sort and collection are view state, not filters, and are left
// out. "My uploads" is stored as the caller's literal user id, so a shared
// collection means the same uploads for everyone who opens it.
export function collectionQueryFromParams(params: URLSearchParams, myUserId: number): CollectionQuery {
  const query: CollectionQuery = {};
  for (const key of SINGLE_STRING_KEYS) {
    const value = params.get(key)?.trim();
    if (value) query[key] = value;
  }
  for (const key of MULTI_STRING_KEYS) {
    const value = collapseValues(params.getAll(key).map((v) => v.trim()).filter(Boolean));
    if (value !== undefined) query[key] = value;
  }
  const storageLocationId = collapseValues(
    params
      .getAll("storageLocationId")
      .map(positiveInt)
      .filter((v): v is number => v !== undefined),
  );
  if (storageLocationId !== undefined) query.storageLocationId = storageLocationId;
  if (params.get("unlinkedOnly") === "true") query.unlinkedOnly = true;
  if (params.get("includeCompanions") === "true") query.includeCompanions = true;
  if (params.get("undescribed") === "true") query.undescribed = true;
  if (params.get("hasMetadataConflicts") === "true") query.hasMetadataConflicts = true;
  if (params.get("editedNotExported") === "true") query.editedNotExported = true;
  if (params.get("final") === "true") query.final = true;
  if (params.get("editOutdated") === "true") query.editOutdated = true;
  const pick = collapseValues(pickValuesFromParams(params));
  if (pick !== undefined) query.pick = pick;
  const origin = collapseValues(originValuesFromParams(params));
  if (origin !== undefined) query.origin = origin;
  const published = collapseValues(publishedValuesFromParams(params));
  if (published !== undefined) query.published = published;
  const uploadedBy = params.get("myUploads") === "true" && myUserId > 0 ? myUserId : positiveInt(params.get("uploadedByUserId"));
  if (uploadedBy) query.uploadedByUserId = uploadedBy;
  // The page's capture days are inclusive local dates; the API (and so the
  // stored query) takes the half-open [from, to) range as RFC 3339
  // instants, exactly what the list page sends.
  const capturedFrom = localDayStart(params.get("capturedFrom") ?? "");
  if (capturedFrom) query.capturedFrom = capturedFrom;
  const capturedTo = localDayStart(params.get("capturedTo") ?? "", 1);
  if (capturedTo) query.capturedTo = capturedTo;
  const rawAddedFrom = params.get("addedFrom")?.trim() ?? "";
  const addedFrom = localDayStart(rawAddedFrom) ?? (isISOInstant(rawAddedFrom) ? rawAddedFrom : undefined);
  if (addedFrom) query.addedFrom = addedFrom;
  const rawAddedTo = params.get("addedTo")?.trim() ?? "";
  const addedTo = localDayStart(rawAddedTo, 1) ?? (isISOInstant(rawAddedTo) ? rawAddedTo : undefined);
  if (addedTo) query.addedTo = addedTo;
  const minRating = positiveInt(params.get("minRating"));
  if (minRating && minRating <= 5) query.minRating = minRating;
  const minQuality = minQualityFromParams(params);
  if (minQuality !== undefined) query.minQuality = minQuality;
  const minAltitude = altitudeFromParams(params, "minAltitude");
  if (minAltitude !== undefined) query.minAltitude = minAltitude;
  const maxAltitude = altitudeFromParams(params, "maxAltitude");
  if (maxAltitude !== undefined) query.maxAltitude = maxAltitude;
  const mediaType = collapseValues(
    params
      .getAll("mediaType")
      .map(parseMediaType)
      .filter((v): v is AssetMediaType => v !== undefined),
  );
  if (mediaType !== undefined) query.mediaType = mediaType;
  const { minDuration, maxDuration, invalidRange } = durationFromParams(params);
  if (!invalidRange) {
    if (minDuration !== undefined) query.minDuration = minDuration;
    if (maxDuration !== undefined) query.maxDuration = maxDuration;
  }
  const hdr = collapseValues(
    params
      .getAll("hdr")
      .map((raw) => HDR_VALUES.find((v) => v === raw))
      .filter((v): v is VideoHDR => v !== undefined),
  );
  if (hdr !== undefined) query.hdr = hdr;
  const colorProfile = collapseValues(
    params
      .getAll("colorProfile")
      .map((raw) => COLOR_PROFILE_VALUES.find((v) => v === raw))
      .filter((v): v is VideoColorProfile => v !== undefined),
  );
  if (colorProfile !== undefined) query.colorProfile = colorProfile;
  const orientation = orientationFromParams(params);
  if (orientation) query.orientation = orientation;
  const fps = collapseValues(
    params
      .getAll("fps")
      .map(parseFps)
      .filter((v): v is string => v !== undefined),
  );
  if (fps !== undefined) query.fps = fps;
  return query;
}

// collectionSearchParams is a collection's stored filters as the URL params
// the asset list and the map read, plus collection=<id>, which names it in a
// removable chip.
function appendValue(params: URLSearchParams, key: string, value: string | number | (string | number)[] | undefined): void {
  if (value === undefined) return;
  const list = Array.isArray(value) ? value : [value];
  for (const item of list) {
    const s = String(item);
    if (s) params.append(key, s);
  }
}

export function collectionSearchParams(id: number, query: CollectionQuery): URLSearchParams {
  const params = new URLSearchParams();
  for (const key of STRING_KEYS) {
    appendValue(params, key, query[key]);
  }
  appendValue(params, "storageLocationId", query.storageLocationId);
  if (query.unlinkedOnly) params.set("unlinkedOnly", "true");
  if (query.includeCompanions) params.set("includeCompanions", "true");
  if (query.undescribed) params.set("undescribed", "true");
  if (query.hasMetadataConflicts) params.set("hasMetadataConflicts", "true");
  if (query.editedNotExported) params.set("editedNotExported", "true");
  if (query.final) params.set("final", "true");
  if (query.editOutdated) params.set("editOutdated", "true");
  appendValue(params, "pick", query.pick);
  appendValue(params, "origin", query.origin);
  appendValue(params, "published", query.published);
  if (query.uploadedByUserId) params.set("uploadedByUserId", String(query.uploadedByUserId));
  const { from, to } = collectionCaptureDays(query);
  if (from) params.set("capturedFrom", localDay(from));
  if (to) params.set("capturedTo", localDay(to));
  if (query.addedFrom) params.set("addedFrom", query.addedFrom);
  if (query.addedTo) params.set("addedTo", query.addedTo);
  if (query.minRating) params.set("minRating", String(query.minRating));
  if (query.minQuality) params.set("minQuality", String(query.minQuality));
  if (query.minAltitude) params.set("minAltitude", query.minAltitude);
  if (query.maxAltitude) params.set("maxAltitude", query.maxAltitude);
  appendValue(params, "mediaType", query.mediaType);
  if (query.minDuration !== undefined) params.set("minDuration", String(query.minDuration));
  if (query.maxDuration !== undefined) params.set("maxDuration", String(query.maxDuration));
  appendValue(params, "hdr", query.hdr);
  appendValue(params, "colorProfile", query.colorProfile);
  if (query.orientation) params.set("orientation", query.orientation);
  appendValue(params, "fps", query.fps);
  params.set("collection", String(id));
  return params;
}

// collectionHref is the asset list URL that shows a collection.
export function collectionHref(id: number, query: CollectionQuery): string {
  return `/assets?${collectionSearchParams(id, query).toString()}`;
}

// collectionMapHref is the map URL that shows a collection's located assets.
export function collectionMapHref(id: number, query: CollectionQuery): string {
  return `/map?${collectionSearchParams(id, query).toString()}`;
}

// keepStoredValues is what "Edit filters" saves: the list's filters, keeping
// what the list cannot carry from the stored query. A capture day that was
// not changed keeps its stored instant (another time zone would otherwise
// shift and widen the range). A stored filter that does not survive the trip
// through the list's URL (one this page does not know) is copied as it is.
// So every key collectionHref writes, collectionQueryFromParams must read,
// and the reverse: a key on one side only would be carried into every save,
// with no way to clear it. The "every stored key" test holds them to that.
export function keepStoredValues(next: CollectionQuery, stored: CollectionQuery): CollectionQuery {
  const href = collectionHref(0, stored);
  const listable = collectionQueryFromParams(new URLSearchParams(href.slice(href.indexOf("?"))), 0);
  const unlisted = Object.fromEntries(Object.entries(stored).filter(([key]) => !(key in listable)));
  const query: CollectionQuery = { ...unlisted, ...next };
  const { from, to } = collectionCaptureDays(stored);
  if (from && query.capturedFrom === localDayStart(localDay(from))) query.capturedFrom = stored.capturedFrom;
  if (to && query.capturedTo === localDayStart(localDay(to), 1)) query.capturedTo = stored.capturedTo;
  return query;
}

// capturedTo is exclusive. The inclusive end is the local day containing
// the last millisecond in the range.
export function collectionCaptureDays({ capturedFrom, capturedTo }: CollectionQuery) {
  return {
    from: capturedFrom ? parseCaptureInstant(capturedFrom) : undefined,
    to: capturedTo ? parseCaptureInstant(capturedTo, -1) : undefined,
  };
}

function parseCaptureInstant(instant: string, offsetMs = 0): Date | undefined {
  const t = Date.parse(instant);
  return Number.isNaN(t) ? undefined : new Date(t + offsetMs);
}

function isISOInstant(raw: string): boolean {
  return raw.includes("T") && !Number.isNaN(Date.parse(raw));
}

// localDay is the viewer's local YYYY-MM-DD for the asset-list URL.
function localDay(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}
