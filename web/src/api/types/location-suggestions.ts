import type { FrameSet, ThumbState } from "./assets";
import type { ReviewSort } from "./graph";

// Location suggestions: a GPS-less clip located by matching its capture
// time against clips shot alongside that DO carry a location. The backend
// proposes the point; a person confirms or rejects it in the review queue.
//
// LocationSuggestionNode is the node shape the suggestion endpoints return
// (id, fileName, filePath, thumbState + optional capture metadata). It is
// NOT AuditNode: these responses carry no nodeUuid and no phash.
export interface LocationSuggestionNode {
  id: number;
  fileName: string;
  filePath: string;
  thumbState: ThumbState;
  thumbUpdatedAt?: number;
  capturedAtUnix?: number;
  // captureUtcOffsetMin: UTC offset in minutes at the place of capture.
  captureUtcOffsetMin?: number;
  cameraModel?: string;
}

export type LocationSuggestionState = "NEEDS_REVIEW" | "CONFIRMED" | "REJECTED";

export interface LocationSuggestion {
  id: number;
  // nodeId/node: the GPS-less asset the location is proposed FOR.
  nodeId: number;
  node: LocationSuggestionNode;
  lat: number;
  lon: number;
  // The resolved place names of the suggested point; empty strings when
  // the point resolved to no place.
  city: string;
  country: string;
  countryCode: string;
  // basisNodeId/basisNode: the clip the location was taken FROM.
  basisNodeId: number;
  basisNode: LocationSuggestionNode;
  // "nearest": the point is the basis clip's. "interpolated": the point is
  // estimated between basisNode (shot before the asset) and basisAfterNode
  // (shot after it).
  mode: "nearest" | "interpolated";
  basisAfterNode?: LocationSuggestionNode;
  // Absolute difference in capture time between the asset and its closest
  // basis clip, in seconds: the smaller of the before and after gaps for
  // an interpolated proposal. The review queue's "Closest in time" sort
  // uses the same number. Absent when no clip pair is dated.
  captureDeltaSeconds?: number;
  state: LocationSuggestionState;
  // True when the asset carries a location now. A proposal whose asset was
  // located since it was made is stale: the backend refuses to confirm it,
  // so the row offers only a rejection.
  located: boolean;
  // JSON string with the match evidence (window, neighbour count,
  // spread in km).
  evidenceJson: string;
  createdAt: number;
  // Set when the asset is a timelapse or panorama set's first frame: one
  // confirm locates every frame of the set.
  frameSet?: FrameSet;
}

// GET /api/v1/location-suggestions?limit=&offset=&sort=&state=
export interface LocationSuggestionListParams {
  limit?: number;
  offset?: number;
  sort?: ReviewSort;
  state?: "pending" | "decided" | "all";
}

export interface LocationSuggestionListResponse {
  suggestions: LocationSuggestion[];
  total: number;
}

// POST /api/v1/location-suggestions/{id}/confirm takes this optional body: a
// moved point is written instead of the proposed one, and the suggestion's
// evidence records `adjusted`. No body confirms the proposed point.
export interface LocationSuggestionConfirmRequest {
  lat: number;
  lon: number;
}

// POST /api/v1/location-suggestions/{id}/confirm and .../reject
export interface LocationSuggestionActionResponse {
  ok: boolean;
}

// POST /api/v1/location-suggestions/bulk
export interface LocationSuggestionBulkRequest {
  ids: number[];
  action: "confirm" | "reject";
}

export interface LocationSuggestionBulkResponse {
  ok: boolean;
  confirmed: number;
  rejected: number;
  failed: number;
}
