// GET /api/v1/llm/status (docs/llm.md).
export interface LLMStatus {
  enabled: boolean;
  summariesEnabled: boolean;
  // llm.baseUrl and llm.model are set.
  configured: boolean;
  reachable: boolean;
  model: string;
  // host[:port] the data is sent to, and whether it is on a private network.
  host: string;
  privateEndpoint: boolean;
  summarized: number;
  backlog: number;
  failed: number;
}

// POST /api/v1/llm/test ("Test connection").
export interface LLMTestResult {
  ok: boolean;
  error?: string;
}

// GET /api/v1/llm/models: the ids the saved endpoint lists. On failure (LLM
// off, no URL, endpoint down) models is empty and error says why.
export interface LLMModelsResult {
  models: string[];
  error?: string;
}

// GET /api/v1/ocr/status (docs/ocr.md).
// PreviewStateCounts counts live assets by thumbnail or preview clip state.
export interface PreviewStateCounts {
  pending: number;
  ready: number;
  unsupported: number;
  failed: number;
}

export interface ThumbnailStatus {
  thumbnails: PreviewStateCounts;
  previewClips: PreviewStateCounts;
  // thumbnails.enabled and thumbnails.previewClips are both on.
  previewClipsEnabled: boolean;
}

// HashStatusFigures are one hash worker's done and backlog counts.
export interface HashStatusFigures {
  done: number;
  backlog: number;
}

// ProcessingHashStatus is GET /api/v1/processing/hash-status.
export interface ProcessingHashStatus {
  hashBackfill: HashStatusFigures;
  rehash: HashStatusFigures;
}

export interface LUTEntry {
  profile: string;
  label: string;
  // Camera name a camera LUT is for; empty for a profile's default LUT.
  camera: string;
  configured: boolean;
  fileName?: string;
  sizeBytes?: number;
  updatedAt?: number;
}

export interface LUTFootageCamera {
  camera: string;
  count: number;
  // The camera has a LUT of its own for the profile.
  configured: boolean;
}

export interface LUTProfileFootage {
  profile: string;
  cameras: LUTFootageCamera[];
}

export interface ListLUTsResponse {
  luts: LUTEntry[];
  footage: LUTProfileFootage[];
}

export interface OcrStatus {
  enabled: boolean;
  // ocr.url is set.
  configured: boolean;
  reachable: boolean;
  minConfidence: number;
  maxFramesPerClip: number;
  scanned: number;
  backlog: number;
  failed: number;
  skipped: number;
}

// GET /api/v1/transcribe/status (docs/transcription.md).
export interface TranscribeStatus {
  enabled: boolean;
  // transcribe.url is set.
  configured: boolean;
  reachable: boolean;
  model: string;
  language?: string;
  transcribed: number;
  backlog: number;
  failed: number;
  skipped: number;
}

// GET /api/v1/smart-search/status (docs/smart-search.md).
export interface SmartSearchStatus {
  enabled: boolean;
  // faces.mlUrl (the Immich ML service, shared with faces) is set.
  configured: boolean;
  reachable: boolean;
  model: string;
  // The in-memory index does not hold the configured model's vectors yet.
  reindexing: boolean;
  indexed: number;
  backlog: number;
  failed: number;
  skipped: number;
}

export interface RetryFailedThumbnailsResponse {
  requeued: number;
}

export type ProcessingWorker =
  | "transcription"
  | "ocr"
  | "smartSearch"
  | "faces"
  | "summaries"
  | "thumbnails"
  | "previewClips"
  | "hashBackfill"
  | "rehash"
  | "reprobe"
  | "agentEvents";

export interface ProcessingFailure {
  worker: ProcessingWorker;
  assetId: number;
  path: string;
  // The stored error text, or the state name for workers that store none.
  error: string;
  attempts: number;
  // Unix seconds; null where no time is stored.
  lastAttemptAt: number | null;
  // Set for agentEvents only, whose items have no asset (assetId 0, path "").
  eventId?: number;
  agentId?: string;
  eventType?: string;
  // A later event overtook this one, so a retry leaves it.
  superseded?: boolean;
}

export interface ProcessingFailuresParams {
  worker?: ProcessingWorker;
  assetId?: number;
  limit?: number;
  offset?: number;
}

export interface ProcessingFailuresResponse {
  items: ProcessingFailure[];
  // Items matching the filters.
  total: number;
  // Every worker's failed count, regardless of the filters.
  counts: Record<ProcessingWorker, number>;
}

export interface ProcessingRetryInput {
  worker: ProcessingWorker;
  // Omitted, with eventId: all of the worker's failed items.
  assetId?: number;
  // agentEvents only.
  eventId?: number;
}

export interface ProcessingRetryResponse {
  requeued: number;
}
