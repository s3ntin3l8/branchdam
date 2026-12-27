export interface AssetPerson {
  name: string;
  source: "immich" | "lineage" | "user" | "faces" | "faces_proxy";
  immichPersonId?: string;
  sourceNodeId?: number;
  createdAt: number;
}

export interface PersonCount { name: string; count: number }

// GET /api/v1/immich/people/status (internal/httpapi/routes_immich.go). Times
// are unix seconds, 0 when there is none; lastError is empty when the last
// finished import worked.
export interface ImmichPeopleStatus {
  configured: boolean;
  running: boolean;
  lastStartedAt: number;
  lastFinishedAt: number;
  lastError: string;
  imported: number;
  unmatched: number;
}

// Face recognition (internal/httpapi/faces.go). Embeddings never leave the
// server; crops are at /api/v1/faces/appearances/{id}/crop.
export type FaceState = "ASSIGNED" | "NEEDS_REVIEW" | "UNNAMED" | "REJECTED";

export interface FaceCluster {
  id: number;
  name?: string;
  hidden: boolean;
  count: number;
  review: number;
  coverAppearanceId?: number;
}

export interface FaceAppearance {
  id: number;
  assetId: number;
  assetUuid: string;
  fileName: string;
  bestFrameMs: number;
  firstMs: number;
  lastMs: number;
  frames: number;
  state: FaceState;
  assignedBy?: "auto" | "user";
  similarity: number;
}

export interface AssetFace {
  id: number;
  clusterId?: number;
  name?: string;
  hidden: boolean;
  bestFrameMs: number;
  firstMs: number;
  lastMs: number;
  frames: number;
  state: FaceState;
  assignedBy?: "auto" | "user";
  similarity: number;
  // x1, y1, x2, y2 as fractions of the frame.
  box: [number, number, number, number];
  // Sampled times (ms, ascending) this face was found, and the spacing between
  // sampled frames in the clip. Absent for a hidden person or when the
  // appearance has no frame rows yet. Not shown in the UI.
  seenMs?: number[];
  sampleStepMs?: number;
}

export interface FaceReviewItem {
  appearanceId: number;
  assetId: number;
  assetUuid: string;
  fileName: string;
  clusterId: number;
  name: string;
  similarity: number;
  bestFrameMs: number;
}

export interface FaceNameSuggestion {
  id: number;
  appearanceId: number;
  assetId: number;
  fileName: string;
  name: string;
  rationale: string;
}

export interface FaceStatus {
  enabled: boolean;
  configured: boolean;
  reachable: boolean;
  model: string;
  // Face data from another model exists; nothing is scanned until it is wiped.
  modelMismatch: boolean;
  scans: Record<string, number>;
  /** Originals still to scan, videos waiting for a rescan after a sampling change included. */
  backlog: number;
  review: number;
}

export interface FaceRematchResult {
  assigned: number;
  proposed: number;
  removedClusters: number;
}

// GET /api/v1/faces/clusters (internal/httpapi/faces.go ListFaceClustersOutput).
// belowMinAppearances counts the unnamed people left out for having fewer
// than minAppearances faces; the server always sends it (0 for named=yes).
// smallSeenOnce counts the unnamed people whose only face is a small one,
// which hideSmall leaves out (0 when minAppearances is above 1).
// total counts everyone listed by the filters, ignoring limit and offset.
export interface FaceClusterList {
  clusters: FaceCluster[];
  belowMinAppearances: number;
  smallSeenOnce: number;
  total: number;
}

export interface FaceClusterQuery {
  named?: "all" | "yes" | "no";
  hidden?: boolean;
  // Hidden people after all the visible ones; not together with hidden.
  includeHidden?: boolean;
  minAppearances?: number;
  // Leave out unnamed people whose only face is a small one.
  hideSmall?: boolean;
  limit?: number;
  offset?: number;
}

// GET /api/v1/faces/same-person (internal/httpapi/faces_same_person.go): two
// unnamed groups that are probably one person.
export interface FaceSamePersonPair {
  first: FaceCluster;
  second: FaceCluster;
  similarity: number;
}

export interface FaceSamePersonList {
  pairs: FaceSamePersonPair[];
  total: number;
}
