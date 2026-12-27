import type { OcrMatch, PersonMatch, TranscriptMatch } from "./enrichment";

export type ThumbState = "PENDING" | "READY" | "UNSUPPORTED" | "FAILED";

export interface Asset {
  id: number;
  nodeUuid: string;
  filePath: string;
  fileName: string;
  fileExt: string;
  sizeBytes: number;
  fastHash?: string;
  fullHash?: string;
  indexingStatus: "PENDING" | "INDEXED_SHALLOW" | "INDEXED_FULL" | "INDEX_FAILED";
  graphStatus: "UNLINKED" | "LINKED" | "NEEDS_REVIEW" | "ROOT";
  lifecycleState: "ACTIVE" | "MISSING" | "ARCHIVED" | "HIDDEN" | "TRASHED";
  storageLocationId: number;
  originalDocumentId?: string;
  cameraMake?: string;
  cameraModel?: string;
  cameraSerial?: string;
  capturedAtUnix?: number;
  capturedAtRawUnix?: number;
  // captureUtcOffsetMin: the UTC offset in minutes of the local time at the
  // place and moment of capture. Absent when unknown; 0 is a real offset.
  captureUtcOffsetMin?: number;
  // captureTimeSource: the tag capturedAtUnix came from. Set by the asset
  // list and the single asset read; absent when unknown.
  captureTimeSource?: string;
  // colorProfile: the camera-recorded colour profile (internal:color_profile:
  // normal, hlg, dlog_m). Set by the asset list; omitted when absent.
  colorProfile?: string;
  // displayLut: the display LUT the browser grades this node's video with
  // (GET /api/v1/luts/{profile}); absent when none applies. Set by the asset
  // list, the single asset read and the lineage nodes.
  displayLut?: DisplayLut | null;
  indexedAtUnix?: number;
  thumbState: ThumbState;
  // thumbVersion: generation version of the cached thumbnail; changes when it
  // is regenerated.
  thumbVersion?: string;
  // thumbUpdatedAt: unix seconds of the last write to the node; moves when the
  // thumbnail is regenerated even if the hash and thumbVersion do not.
  thumbUpdatedAt?: number;
  // uploadedByUserID carries the resolved attribution user id from
  // media_nodes.uploaded_by_user_id (migration 00020). Optional: legacy
  // rows and background-scan writes have null. The SPA's "My uploads"
  // filter pins it to the request's own id; the row-level render
  // resolves it via /api/v1/users when present.
  uploadedByUserId?: number;
  supersededBy?: number;
  // displayWidth/displayHeight: the size as shown (orientation and rotation
  // applied); durationSec: a video's or audio file's length. Set by the asset
  // list only; absent when unknown.
  displayWidth?: number;
  displayHeight?: number;
  durationSec?: number;
  // hasMetadataConflicts: the file and its sidecar disagree on a value;
  // companionCount: companion files folded under the asset; cameraPair: true
  // when the node is the source of an active, accepted/confirmed CAMERA_PAIR
  // edge whose target is live. Set by the asset list only; absent when false
  // or zero.
  hasMetadataConflicts?: boolean;
  companionCount?: number;
  cameraPair?: boolean;
  // stackCount: versions folded under the row. Set by the asset list only;
  // absent when zero or when the list is not stacked.
  stackCount?: number;
  // previewNodeId: the asset's live video proxy, which a preview plays;
  // lensModel: the lens's name. Set by the asset list only; absent when none.
  previewNodeId?: number;
  lensModel?: string;
  // previewClip: the server has a short low-resolution clip of the video
  // (GET /assets/{id}/preview-clip); absent when not, and for an ARCHIVED asset.
  previewClip?: boolean;
  // The fields below are set by the asset list (and collection assets) only.
  // durationSeconds is null for a still.
  durationSeconds?: number | null;
  // rating and label are the effective values (AssetField.effective.value).
  rating?: string;
  label?: string;
  tags?: string[];
  // "city, country", empty when unlocated.
  place?: string;
  // Pending, unconfirmed "city, country" of an asset with no location,
  // inferred from files shot nearby in time. Present (possibly empty) whenever
  // a suggestion is pending. `place` stays confirmed-only.
  suggestedPlace?: string;
  width?: number;
  height?: number;
  fps?: number;
  // smartMatch is set on a smart (semantic) search result: cosine
  // similarity of the query to the best frame, and that frame's offset.
  smartMatch?: SmartMatch;
  // purged: set by GET /api/v1/assets/{id} on a TRASHED asset that was
  // permanently deleted; it cannot be restored. Lists never contain one.
  purged?: boolean;
  // qualityScore: the combined culling score (0-100) from the smart-search
  // worker, set by the asset list and detail; absent while unscored.
  qualityScore?: number;
  // publishState is set when the file is published, pending or in conflict.
  publishState?: "yes" | "pending" | "conflict";
  // transcriptMatch: set on a list result the spoken-word search found:
  // the earliest matching segment (docs/transcription.md).
  transcriptMatch?: TranscriptMatch;
  // ocrMatch: set on a list result the on-screen-text search found: the
  // earliest matching line (docs/ocr.md).
  ocrMatch?: OcrMatch;
  // personMatch: set on a list result filtered by person: when that person
  // appears in the clip. Not shown in the UI.
  personMatch?: PersonMatch;
  // orphanedCompanion: true when a companion has no live (ACTIVE/HIDDEN)
  // parent. Companion edges are active and non-rejected: PROXY_OF for
  // .srt/.lrf, PROJECT_SIDECAR for .xmp, and DERIVED_FROM from a video for .aac.
  orphanedCompanion: boolean;
  // frameSet: set on a timelapse or panorama set's first frame, by the asset
  // list, the single asset read, and the lineage graph.
  frameSet?: FrameSet;
}

export interface FrameSet {
  kind: "timelapse" | "panorama";
  // The first frame and the frames under it.
  frameCount: number;
  // The frames among companionCount, including ones the trash leaves behind.
  foldedCount: number;
}

// AssetFrame is one entry of GET /api/v1/assets/{id}/frames.
export interface AssetFrame {
  id: number;
  fileName: string;
  thumbnailUrl: string;
  capturedAtUnix?: number;
}

export interface AssetFramesResponse {
  frames: AssetFrame[];
  total: number;
}

export interface MetadataConflict {
  key: string;
  embedded: string;
  sidecar: string;
}

export interface DisplayLut {
  profile: string;
  // camera: the node's camera name; the LUT request carries it so the
  // camera's own LUT wins over the profile default.
  camera?: string;
  // etag: the LUT's content hash.
  etag: string;
}

export interface CatalogEdit {
  // The catalog application's key, e.g. "luminar-neo".
  app: string;
  // Unix seconds.
  editedAt: number;
  // Raw tool names, as the catalog recorded them (see lib/catalogEdits.ts).
  tools: string[];
}

export interface AssetDetail extends Asset {
  captureTz?: string;
  captureTzSource?: string;
  colorProfile?: string;
  // Pending suggested location of an asset with no location; unconfirmed.
  locationSuggestion?: {
    id: number;
    lat: number;
    lon: number;
    place: string;
  };
  metadataConflicts: MetadataConflict[];
  // One entry per desktop photo catalog that marks the asset as edited.
  catalogEdits: CatalogEdit[];
  duplicateCopies: {
    storageLocation: string;
    path: string;
    lastSeen: number; // Unix seconds
  }[];
}

export interface SmartMatch {
  score: number;
  frameMs: number;
}

// GET /api/v1/assets/{id}/similar?mode=: perceptual (the default) ranks by
// perceptual-hash distance, semantic by smart-search frame vectors.
export type SimilarMode = "perceptual" | "semantic";

export interface SimilarAsset {
  id: number;
  nodeUuid: string;
  filePath: string;
  fileName: string;
  thumbState: ThumbState;
  // Moves when the thumbnail is regenerated; the thumbnail cache-buster.
  thumbUpdatedAt?: number;
  // Hamming distance; perceptual mode only.
  distance?: number;
  // Best frame-to-frame cosine similarity and this asset's frame of that
  // pair; semantic mode only.
  smartMatch?: SmartMatch;
  // Read from the asset; omitted when unknown. width and height are the size
  // as shown.
  mediaType?: "photo" | "video" | "audio";
  capturedAtUnix?: number;
  captureUtcOffsetMin?: number;
  durationSeconds?: number;
  width?: number;
  height?: number;
  location?: SimilarAssetLocation;
}

// The asset detail's location without altitudes, source node ids and who set
// it.
export interface SimilarAssetLocation {
  lat: number;
  lon: number;
  source: string;
  countryCode: string;
  country: string;
  admin1: string;
  city: string;
  estimated: boolean;
  places: { id: number; name: string }[];
}

export interface SimilarAssetsResponse {
  assets: SimilarAsset[];
  reason?: string;
}

// One node_metadata row (GET /api/v1/assets/{id}/metadata). Keys are
// free-form per source; the video production keys (#741: "ffprobe:fps",
// "ffprobe:start_timecode", "ffprobe:rotation", "ffprobe:hdr",
// "ffprobe:bit_depth", "ffprobe:audio_channels", "XMP:TapeName", ...) are listed
// in docs/schema.md "Video production fields" and read by
// lib/videoMetadata.ts.
export interface NodeMetadatum {
  nodeId: number;
  source: string;
  key: string;
  value: string;
}

// PUT/DELETE /api/v1/assets/{id}/capture-time: the asset's capture time after
// the change, and whether its file moved to the folder of the new time.
export interface CaptureTimeResult {
  capturedAtUnix?: number;
  captureTimeSource?: string;
  captureUtcOffsetMin?: number;
  moved: boolean;
  // filePath is the file's new absolute path when moved is true.
  filePath?: string;
  // moveNote says why a file that should have moved stayed where it was.
  moveNote?: string;
}

export type CaptureClockReference = {
  frameMs: number;
} & (
  | { referenceNodeId: number; referenceFrameMs: number }
  | { trueTimeMs: number }
);
