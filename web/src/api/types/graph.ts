import type { ThumbState } from "./assets";

export interface Edge {
  id: number;
  sourceNodeId: number;
  targetNodeId: number;
  relationshipType: "DERIVED_FROM" | "FINAL_EXPORT" | "PROXY_OF" | "PROJECT_SIDECAR" | "DUPLICATE_OF" | "FRAME_OF" | "CAMERA_PAIR" | "USED_IN";
  confidence: number;
  reviewState: "AUTO_ACCEPTED" | "NEEDS_REVIEW" | "CONFIRMED" | "REJECTED";
  resolver: string;
  reviewSource?: "human" | "assistant";
}

export interface AssetGraph {
  parents: Edge[];
  children: Edge[];
}

export interface AuditNode {
  id: number;
  nodeUuid: string;
  fileName: string;
  filePath: string;
  capturedAtUnix?: number;
  // captureUtcOffsetMin: UTC offset in minutes at the place of capture.
  captureUtcOffsetMin?: number;
  cameraModel?: string;
  /** 64-bit perceptual hash as 16 lowercase hex digits. */
  phash?: string;
  thumbState: ThumbState;
  thumbUpdatedAt?: number;
}

export interface EdgeAuditEntry {
  id: number;
  sourceNodeId: number;
  targetNodeId: number;
  relationshipType: Edge["relationshipType"];
  confidence: number;
  tier: number;
  resolver: string;
  evidenceJson: string;
  parentAlive: boolean;
  parentMissing: boolean;
  reviewSource?: "human" | "assistant";
  sourceNode: AuditNode;
  targetNode: AuditNode;
  captureDeltaSeconds?: number;
  phashDistance?: number;
}

// GET /api/v1/edges/audit query. Every filter is applied server-side to
// both the page and total; beforeId is the keyset cursor (0 = first page);
// offset skips that many rows instead (used only when beforeId is 0).
// Review queue order: "confidence" is the default; "delta" lists the pairs
// captured closest in time first, undated pairs last.
export type ReviewSort = "confidence" | "delta";

export interface AuditQueueParams {
  limit?: number;
  beforeId?: number;
  offset?: number;
  tier?: number;
  resolver?: string;
  relationshipType?: Edge["relationshipType"];
  minConfidence?: number;
  reviewSource?: "assistant";
  sort?: ReviewSort;
}

export interface AuditQueueResponse {
  entries: EdgeAuditEntry[];
  total: number;
  // Every resolver with a NEEDS_REVIEW edge (not just the loaded page's),
  // for the resolver filter. Optional for older servers.
  resolvers?: string[];
}

// POST /api/v1/edges/{id}/reset-review: a human CONFIRMED/REJECTED edge
// back to NEEDS_REVIEW. Admin-only; 409 for a non-human-reviewed edge.
export interface ResetEdgeReviewResponse {
  ok: boolean;
  previousState: "CONFIRMED" | "REJECTED";
}

export interface CreateEdgeInput {
  sourceNodeId: number;
  targetNodeId: number;
  relationshipType: Edge["relationshipType"];
}

export interface InheritMetadataResponse {
  inherited: Record<string, string>;
  // Set on a ?dryRun=1 response: `inherited` is then the planned tag set
  // and nothing was written. parentId/parentFileName name the winning
  // parent the tags would come from (dry runs only).
  dryRun?: boolean;
  parentId?: number;
  parentFileName?: string;
}
