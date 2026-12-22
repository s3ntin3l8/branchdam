import type { Asset } from "./assets";
import type { Edge } from "./graph";

export type SyncStatus =
  | "NOT_QUEUED"
  | "PENDING_CLOUD_PUSH"
  | "PUSHING"
  | "PUSHED"
  | "PUSH_FAILED";

export interface SyncState {
  remote: string;
  syncStatus: SyncStatus;
  remoteAssetId?: string;
  lastError?: string;
  lastAttemptAt?: number;
  retryCount: number;
  exhausted: boolean;
}

export interface AssetSyncStatus {
  sync: SyncState[];
}

export interface ScanJob {
  id: number;
  // TAG_SUGGESTIONS is a tag-rule suggestion job: no storage location;
  // filesSeen counts prompts scored, filesFailed prompts not encoded.
  kind: "FULL_SCAN" | "INCREMENTAL" | "WATCH" | "TAG_SUGGESTIONS" | "CAPTURE_TZ_BACKFILL";
  state: "RUNNING" | "COMPLETED" | "FAILED" | "CANCELLED";
  filesSeen: number;
  filesHashed: number;
  filesDuplicate: number;
  filesFailed: number;
  edgesCreated: number;
  lastError?: string;
  // The storage location the job scanned (absent for a row without one).
  storageLocationId?: number;
  // Unix seconds. finishedAt is absent while the job is still running.
  // The server always sends startedAt/updatedAt; optional here so
  // fixtures that predate them stay valid.
  startedAt?: number;
  updatedAt?: number;
  finishedAt?: number;
}

export interface StartScanRequest {
  storageLocationId: number;
  // Differential, if true, uses the touch-only fast path instead of
  // re-hashing every file -- permitted specifically against
  // TIER3_MASTER_ARCHIVE locations (#226). Omitted or false is a full,
  // non-differential scan -- unaffected by this field's addition.
  differential?: boolean;
}

export interface UploadOptions {
  storageLocationId?: number;
  relativePath?: string;
  applyNamingTemplate?: boolean;
  overrideCameraModel?: string;
  overrideCapturedAt?: number;
}

export interface UploadProgressEvent {
  loaded: number;
  total: number;
  percent: number;
}

export interface WebUploadResponse {
  asset: Asset;
  nodeUuid: string;
  status: string;
  bytesWritten: number;
  blake3Hash: string;
  relativePath: string;
  isDedup?: boolean;
}

export interface LineageResponse {
  rootId: number;
  nodes: Asset[];
  edges: Edge[];
}

export interface InFlightUpload {
  id: string;
  filename: string;
  source: "agent" | "browser";
  device: string;
  offset: number;
  size: number;
  updatedAt: number;
  active: boolean;
}

export interface InFlightUploadList {
  uploads: InFlightUpload[];
  total: number;
  totalOffsetBytes: number;
  totalSizeBytes: number;
}

export type AgentImportState = "running" | "paused" | "finished" | "cancelled" | "failed";

export interface AgentImport {
  runId: string;
  agentId: string;
  device: string;
  source: string;
  state: AgentImportState;
  startedAt: string;
  updatedAt: string;
  stalled: boolean;
  filesDone: number;
  filesTotal: number;
  filesFailed: number;
  filesQueued: number;
  bytesDone: number;
  bytesTotal: number;
  currentFile?: string;
  currentPhase?: string;
  currentBytesDone?: number;
  currentBytesTotal?: number;
}

export interface AgentImportList {
  imports: AgentImport[];
}

export interface DeleteImportInput {
  agentId: string;
  runId: string;
}

export interface LatestIngestResponse {
  from?: string;
  to?: string;
  count: number;
}

export interface JobsQueryParams {
  limit?: number;
  offset?: number;
  kind?: ScanJob["kind"];
  state?: ScanJob["state"];
}

export interface AgentHelloResponse {
  ok: boolean;
  version: string;
}

export interface AgentEventRequest {
  agentId: string;
  eventType:
    | "EVENT_NODE_CREATED"
    | "EVENT_EDGE_ATTACHED"
    | "EVENT_NODE_MOVED"
    | "EVENT_NODE_DELETED"
    | "EVENT_PATH_REBASED"
    | "EVENT_VIRTUAL_NODE_CREATED"
    | "EVENT_NODE_RESTORED";
  payload: string;
}

export interface AgentEventResponse {
  eventId: string;
}

export interface UploadRefileMove {
  nodeId: number;
  from: string;
  to: string;
}

export interface UploadRefileItem {
  nodeId: number;
  fileName: string;
  redated: boolean;
  /** Unix seconds; omitted when the node had no capture time or it does not change. */
  oldCapturedAtUnix?: number;
  newCapturedAtUnix?: number;
  /** The file first, then its companion files. */
  moves: UploadRefileMove[];
}

export interface UploadRefileSkipped {
  nodeId: number;
  fileName: string;
  path?: string;
  reason: string;
}

export interface UploadRefileResponse {
  applied: boolean;
  items: UploadRefileItem[];
  skipped: UploadRefileSkipped[];
  skippedTotal: number;
  redated: number;
  /** Files moved, companions included. */
  moved: number;
  failed: UploadRefileSkipped[];
  /** The batch limit stopped the run early; run again. */
  more: boolean;
}

export interface CheckContentResult {
  found: boolean;
  /** True when a live node may hold the same content (fast-hash pre-screen hit, or a full-hash match). */
  possibleMatch?: boolean;
  nodeUuid?: string;
  filePath?: string;
  lifecycleState?: string;
  indexingStatus?: string;
}

export interface SourceStatusResult {
  tracked: boolean;
  nodeUuid?: string;
  filePath?: string;
  indexingStatus?: string;
  lifecycleState?: string;
}
