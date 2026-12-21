// Mirrors internal/httpapi/routes.go's DTOs exactly -- field names,
// optionality, and shape. Keep in sync by hand until PR 10+ adds an
// OpenAPI-generated client from Huma's /openapi.json.

export type PrincipalKind = "user" | "machine";

export interface Me {
  kind: PrincipalKind;
  name?: string;
  email?: string;
  groups?: string[];
  // authenticated is true iff Authentik asserted a username for this
  // request (X-Authentik-Username non-empty). mirrors Principal.Authenticated
  // in internal/auth/principal.go. Always false for kind="machine".
  authenticated: boolean;
  // isAdmin is the resolved admin verdict for browser principals -- true
  // for any authenticated user when authz.groups is empty (permit-all),
  // otherwise true iff one of the user's groups is listed. Machine
  // principals are never admin; an unauthenticated request is never admin.
  // Computed server-side via auth.IsAdmin, not derived client-side, so the
  // SPA doesn't need to know the configured group list.
  isAdmin: boolean;
  // isLocal + localUserId are populated when the request was
  // authenticated via the local session cookie (auth.mode local or
  // both). The SPA uses isLocal to decide whether a logout button
  // is meaningful -- a forward-only user can only be logged out by
  // their IdP, not by branchDAM.
  isLocal?: boolean;
  localUserId?: number;
  // attributionUserId is the resolved users.id for this Principal,
  // populated by /api/v1/me via internal/users.ResolveOrCreate. The
  // SPA pins it on /api/v1/assets?uploadedByUserId= for the "My
  // uploads" filter. 0 / undefined means attribution isn't wired
  // (forward-only deployments, machine principals, anonymous
  // requests) -- the filter is then disabled.
  attributionUserId?: number;
  // mfaRequired is true when the local user has MFA enrolled and
  // the current session has NOT yet been MFA-verified. The SPA
  // uses this to branch to the MFA challenge form on page load /
  // reload (review suggestion, PR #459 round-3 #1). Mirrors
  // MeOutput.Body.MFARequired in internal/httpapi/routes.go.
  mfaRequired?: boolean;
  // mfaVerified is true when the local user has MFA enrolled AND
  // the current session has been MFA-verified. Mirrors
  // MeOutput.Body.MFAVerified in internal/httpapi/routes.go.
  mfaVerified?: boolean;
  // mfaEnabled is true when the local user has a TOTP second factor
  // enrolled, whatever this session's state. The account page uses it to
  // offer set-up or disable. Mirrors MeOutput.Body.MFAEnabled.
  mfaEnabled?: boolean;
}

export interface SetupStatus {
  readyForSetup: boolean;
  mode: "forward" | "local" | "both";
}

export interface LoginInput {
  username: string;
  password: string;
}

export interface SetupAdminInput {
  username: string;
  email?: string;
  password: string;
}

// Password-reset (PR #409). /request is no-auth and always 200; the
// SPA can't tell from the response whether the email had a matching
// user (enumeration defense). The operator retrieves the token from
// the slog.WARN log line or the admin-UI pending-resets panel that
// ships in PR #408.
export interface PasswordResetRequestInput {
  email: string;
}
export interface PasswordResetRequestResponse {
  ok: boolean;
}

export interface PasswordResetConfirmInput {
  token: string;
  newPassword: string;
}
export interface PasswordResetConfirmResponse {
  ok: boolean;
}

// Admin-only. Empty body, the {id} is in the path. The response
// carries the new plaintext password exactly once -- the SPA must
// surface a "copy now or we won't show it again" reveal pattern.
export interface AdminResetPasswordInput {
  // Empty: the target user id is in the URL path.
  _placeholder?: never;
}
export interface AdminResetPasswordUser {
  id: number;
  username: string;
  email?: string;
  isAdmin: boolean;
  source: string;
  createdAt: number;
  createdBy: string;
  disabledAt?: number;
}
export interface AdminResetPasswordResponse {
  user: AdminResetPasswordUser;
  newPassword: string;
  shownOnceNotice: string;
}

export interface PathRewrite {
  from: string;
  to: string;
}

export interface MapConfig {
  enabled: boolean;
  tileUrl: string;
  // Used instead of tileUrl in dark theme; empty or absent means tileUrl.
  tileUrlDark?: string;
  // "vector" draws the Map page, the flight path and the location maps with
  // MapLibre GL from styleUrl; "mapbox" does the same with Mapbox GL from
  // mapboxStyleUrl and the public mapboxToken (no token: Leaflet instead);
  // "raster" (or absent) is Leaflet with tileUrl.
  renderer?: "raster" | "vector" | "mapbox";
  styleUrl?: string;
  // Raster-DEM (Terrarium) tile template for 3D terrain on the vector maps; empty or absent: no terrain.
  terrainUrl?: string;
  // False hides the "3D" button on the vector maps and keeps them flat; absent (an older server) means on.
  threeD?: boolean;
  // Public Mapbox token (pk.…) and mapbox://styles/USER/ID style for the "mapbox" renderer; absent on an older server.
  mapboxToken?: string;
  mapboxStyleUrl?: string;
  attribution: string;
}

// The server's asset list defaults, for what the link and browser don't name.
export interface AssetListConfig {
  defaultView: "table" | "grid";
  defaultSections: Exclude<AssetGroupBy, "person"> | "none";
  defaultRowHeightPx: number;
}

// What the trash dialog pre-fills from the server's trash settings.
export interface TrashConfig {
  removeFromDevicesDefault: boolean;
}

export interface Config {
  version: string;
  // spaBuildId is the identifier the backend read from
  // web/dist/BUILD_ID at startup (written by vite.config.ts's
  // branchdamBuildStamp plugin at build time). Empty string when the
  // embedded bundle is the ci-prebuild.sh stub, which has no BUILD_ID.
  // Operators compare it against the inlined __BRANCHDAM_BUILD__ the
  // Settings page renders to spot a stale local embed.
  spaBuildId?: string;
  pathRewrites?: PathRewrite[];
  map?: MapConfig;
  assetList?: AssetListConfig;
  trash?: TrashConfig;
}

export interface StorageLocation {
  id: number;
  name: string;
  rootPath: string;
  tier:
    | "TIER0_LOCAL_STAGING"
    | "TIER1_LOCAL_SCRATCH"
    | "TIER2_EXPORTS"
    | "TIER3_MASTER_ARCHIVE"
    | "PROJECTS";
  readOnly: boolean;
  prunable: boolean;
  isVirtual?: boolean;
}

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
  // companionCount: companion files folded under the asset. Set by the asset
  // list only; absent when false or zero.
  hasMetadataConflicts?: boolean;
  companionCount?: number;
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

// One time-coded piece of an asset's spoken-word transcript
// (GET /api/v1/assets/{id}/transcript, docs/transcription.md).
export interface TranscriptSegment {
  startMs: number;
  endMs: number;
  text: string;
  // Only with ?words=true, and only when the transcript has word timestamps
  // (transcribe.wordTimestamps). The web UI does not use them yet.
  words?: TranscriptWord[];
}

// One spoken word with its own time span, in milliseconds from the start.
export interface TranscriptWord {
  startMs: number;
  endMs: number;
  word: string;
}

// A list result matched through its spoken words (q=): the earliest
// matching segment's offset and text.
export interface TranscriptMatch {
  startMs: number;
  text: string;
}

// GET /api/v1/assets/{id}/transcript. sourceNodeId names the proxy master
// or audio companion supplying the text.
export interface AssetTranscript {
  nodeId: number;
  sourceNodeId?: number;
  language?: string;
  model: string;
  state: "DONE" | "FAILED" | "SKIPPED";
  error?: string;
  segments: TranscriptSegment[];
  // The generated summary of the current transcript (docs/llm.md); absent
  // when there is none.
  summary?: TranscriptSummary;
}

// A chapter of a generated summary; startMs is a segment start.
export interface TranscriptChapter {
  startMs: number;
  title: string;
}

// An LLM summary of a transcript, attributed to its model and time.
export interface TranscriptSummary {
  text: string;
  chapters: TranscriptChapter[];
  model: string;
  createdAt: string;
}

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

// One recognised on-screen line at a moment in the asset
// (GET /api/v1/assets/{id}/ocr, docs/ocr.md). frameMs is 0 for a still.
export interface OcrLine {
  frameMs: number;
  text: string;
  confidence: number;
}

// A list result matched through its on-screen text (q=): the earliest
// matching line's frame offset and text.
export interface OcrMatch {
  frameMs: number;
  text: string;
}

// A list result filtered by person: the span and best frame, in
// milliseconds, of that person's visible appearance.
export interface PersonMatch {
  firstMs: number;
  lastMs: number;
  bestFrameMs: number;
  frames: number;
  // Sampled times (ms, ascending) the person was found, and the spacing
  // between sampled frames in the clip. Samples: a gap is unseen, not absent.
  // Absent when the clip has no frame rows yet. Not shown in the UI.
  seenMs?: number[];
  sampleStepMs?: number;
}

// GET /api/v1/assets/{id}/ocr. A proxy returns its master's lines and
// names it in sourceNodeId.
export interface AssetOcr {
  nodeId: number;
  sourceNodeId?: number;
  state: "DONE" | "FAILED" | "SKIPPED";
  error?: string;
  lines: OcrLine[];
}

// GET /api/v1/assets/{id}/enrichment: what each background enrichment did
// for one asset. disabled = the worker is off; notApplicable = outside the
// worker's candidate rules; pending = applicable and enabled, no result yet.
export type EnrichmentState = "done" | "failed" | "skipped" | "pending" | "notApplicable" | "disabled";

export interface EnrichmentEntry {
  state: EnrichmentState;
  // The stored failure or skip reason, or why the state is what it is; may be empty.
  reason: string;
  // Unix seconds; only on done and failed.
  updatedAt?: number;
}

export interface AssetEnrichment {
  nodeId: number;
  faces: EnrichmentEntry;
  smartSearch: EnrichmentEntry;
  transcript: EnrichmentEntry;
  ocr: EnrichmentEntry;
  summary: EnrichmentEntry;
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

export interface Edge {
  id: number;
  sourceNodeId: number;
  targetNodeId: number;
  relationshipType: "DERIVED_FROM" | "FINAL_EXPORT" | "PROXY_OF" | "PROJECT_SIDECAR" | "DUPLICATE_OF" | "FRAME_OF";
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
  phash?: number;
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

// name/watch/sweep/sweepIntervalSecs/cacheTtlHours/enabled/writeSidecars are
// the seven safe fields a storageLocation.<rootPath>.* override can set (see
// internal/settings/storagelocation.go's storageLocationFields). rootPath,
// tier, and readOnly stay config-only.
export type StorageLocationSafeField = "name" | "watch" | "sweep" | "sweepIntervalSecs" | "cacheTtlHours" | "enabled" | "writeSidecars";

export interface StorageLocationHealth {
  id: number;
  name: string;
  rootPath: string;
  tier: StorageLocation["tier"];
  readOnly: boolean;
  prunable: boolean;
  isActive: boolean;
  isVirtual?: boolean;
  // watch/sweep/sweepIntervalSecs/cacheTtlHours are the effective (config,
  // with any override applied) values -- all restart-required, so this can
  // legitimately differ from what's actually running until the next
  // restart.
  watch: boolean;
  sweep: boolean;
  sweepIntervalSecs: number;
  cacheTtlHours: number;
  // writeSidecars is the effective sidecar write-back mode: "off",
  // "create" or "merge", merged from config.yaml and any
  // storageLocation.* override. Unlike the four fields above it applies
  // live -- the writer reads the override before its next write. Always
  // sent by the server; optional here so older fixtures stay valid.
  writeSidecars?: "off" | "create" | "merge";
  // disabled is sourced from an "enabled": false override, distinct from
  // isActive (which reflects whether the mount resolved at startup) -- an
  // operator who disabled a location sees this immediately, isActive only
  // catches up on the next restart's seed.
  disabled: boolean;
  // overriddenFields lists which safe fields currently have a live
  // override -- the only way to know whether "Reset to config" would do
  // anything, since every field above already reports the merged value
  // with no per-field provenance.
  overriddenFields: StorageLocationSafeField[];
  // pendingRestart: an edit made since the running process booted that a
  // restart will apply. Unlike overriddenFields it clears after the
  // restart, while the override itself persists. Always sent by the
  // server; optional here so fixtures that predate it stay valid.
  pendingRestart?: boolean;
  nodeCount: number;
  // Always sent by the server; optional here so fixtures that predate it stay valid.
  indexedBytes?: number;
  trashedBytes?: number;
  totalBytes: number;
  usedBytes: number;
  freeBytes: number;
  isDegraded: boolean;
  degradedMessage?: string;
  // maxConcurrentReads is the effective hash-stage read cap the scan
  // producer enforces for this location (storageLocations[].maxConcurrentReads);
  // 0 means unlimited. Always sent by the server; optional here so fixtures
  // that predate it stay valid.
  maxConcurrentReads?: number;
  // watcher* mirror the server's watcher telemetry for this location:
  // how many events the watch queue currently holds, how many it has
  // dropped, how many times the watcher has been restarted after dying,
  // and the error of its most recent failed attempt. watcherLastError is
  // omitted when the watcher has never failed.
  watcherBacklog?: number;
  watcherDroppedEvents?: number;
  watcherRestartCount?: number;
  watcherLastError?: string;
}

export interface PutStorageLocationRequest {
  set?: Partial<Record<StorageLocationSafeField, unknown>>;
  unset?: StorageLocationSafeField[];
}

// QueueStageDepth is one ingest stage's worker-pool depth: how many jobs are
// buffered in its queue, how many are submitted and not yet finished (so
// including jobs still queued), the queue's capacity, and its worker count.
export interface QueueStageDepth {
  queued: number;
  inFlight: number;
  capacity: number;
  workers: number;
}

// IngestQueues is the per-stage shape /api/v1/progress and /api/v1/jobs
// return as `queues`, and that storage-health embeds: the hash stage (file
// I/O, ingest.hashWorkers) and the probe stage (exiftool/ffprobe/perceptual
// hashes, ingest.probeWorkers). One shape, so a new per-stage metric is added
// once.
export interface IngestQueues {
  hash: QueueStageDepth;
  probe: QueueStageDepth;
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

export interface StorageQueueHealth extends IngestQueues {
  runningScanJobs: number;
  // Live nodes the full hash policy wants a full_hash on that have none
  // yet (Tier-3 masters by default); each blocks pruning of its proxies
  // until the background backfill has hashed it.
  hashBackfillBacklog?: number;
}

export interface AgentScratchHealth {
  agentId: string;
  label: string;
  clientVersion: string;
  timestampUnix: number;
  mountPath: string;
  totalBytes: number;
  freeBytes: number;
  usedBytes: number;
  mirrorsSizeBytes: number;
  renderCacheSizeBytes: number;
  proxiesSizeBytes: number;
  prunableBytes: number;
  lastPruneTimestampUnix: number;
  lastReclaimedBytes: number;
  lastPruneDurationMs: number;
  prunedItemCounts: Record<string, number>;
  isLowSpace: boolean;
  isCriticalSpace: boolean;
  isStale: boolean;
}

export type PhoneNetworkType = "wifi" | "cellular" | "none";

// The latest `mobile` telemetry report of a paired phone. safeToFree* is the
// device-reported figure, capped server-side by backedUp* and by the device's
// live nodes the server holds with a server-computed hash.
export interface PhoneTelemetry {
  timestampUnix: number;
  reportedAtUnix: number;
  totalBytes: number;
  freeBytes: number;
  usedBytes: number;
  pendingQueueCount: number;
  failedQueueCount: number;
  backedUpBytes: number;
  backedUpCount: number;
  safeToFreeBytes: number;
  safeToFreeCount: number;
  batteryLevel: number;
  isCharging: boolean;
  networkType: PhoneNetworkType;
}

// A paired phone on Storage health, keyed by its pairing. A *Unix field of 0
// means never. `telemetry` is absent until the phone has reported.
export interface PhoneHealth {
  agentId: string;
  label: string;
  pairedAtUnix: number;
  lastSeenUnix: number;
  lastUploadUnix: number;
  uploadCount: number;
  isStale: boolean;
  telemetry?: PhoneTelemetry;
}

// An active pairing that has not sent a status report yet, so the server does
// not classify it as a workstation or a phone. A *Unix field of 0 means never.
export interface UnreportedPairing {
  agentId: string;
  label: string;
  pairedAtUnix: number;
  lastSeenUnix: number;
  lastUploadUnix: number;
  uploadCount: number;
}

export interface StorageHealth {
  locations: StorageLocationHealth[];
  queues: StorageQueueHealth;
  agents?: AgentScratchHealth[];
  phones?: PhoneHealth[];
  unreported?: UnreportedPairing[];
}

export type StorageLocationMediaKind =
  | "photo"
  | "raw"
  | "video"
  | "proxy"
  | "audio"
  | "sidecar"
  | "project"
  | "other";

export interface StorageLocationKindStats {
  kind: StorageLocationMediaKind;
  count: number;
  bytes: number;
}

export interface StorageLocationLifecycleStats {
  count: number;
  bytes: number;
}

export interface StorageLocationLargestFile {
  nodeId: number;
  fileName: string;
  bytes: number;
}

export interface StorageServerDataStats {
  databaseBytes: number;
  thumbnailBytes: number;
  thumbnailBytesAt: number;
}

export interface StorageLocationStats {
  kinds: StorageLocationKindStats[];
  missing: StorageLocationLifecycleStats;
  trashed: StorageLocationLifecycleStats;
  largestFiles: StorageLocationLargestFile[];
  serverData: StorageServerDataStats;
}

export interface PruneRequest {
  storageLocationId: number;
  nodeIds?: number[];
  // Defaults to false (dry-run) when omitted -- an empty request must
  // plan, never purge.
  execute?: boolean;
}

export interface PruneCandidate {
  nodeId: number;
  filePath: string;
  sizeBytes: number;
  purged: boolean;
  error?: string;
}

export interface PruneResponse {
  executed: boolean;
  candidates: PruneCandidate[];
}

export type RepathPlanStatus = "move" | "collision" | "read_only" | "skipped";

export interface RepathPlanRequest {
  storageLocationId: number;
  pathPrefix?: string;
  limit?: number;
  offset?: number;
}

export interface RepathPlanItem {
  nodeId?: number;
  from: string;
  to: string;
  status: RepathPlanStatus;
  reason?: string;
  sourceFingerprint?: string;
}

export interface RepathPlanCounts {
  move: number;
  collision: number;
  read_only: number;
  skipped: number;
}

export interface RepathPlanResponse {
  items: RepathPlanItem[];
  counts: RepathPlanCounts;
  fingerprint: string;
}

// One previewed move. A plan item can be sent back unchanged; the server
// ignores status and reason.
export interface RepathApplyItem {
  nodeId?: number;
  from: string;
  to: string;
  status?: RepathPlanStatus;
  reason?: string;
  sourceFingerprint?: string;
}

// Applying moves archive files. Editing projects and other tools that point at
// the old paths lose their media and need relinking; branchDAM does not update
// them and there is no undo. The UI must say so before calling applyRepath.
export interface RepathApplyRequest {
  storageLocationId: number;
  pathPrefix?: string;
  // The previewed "move" items; a group moves only if all of its files are listed.
  items: RepathApplyItem[];
}

export interface RepathSkippedItem {
  nodeId?: number;
  from: string;
  to: string;
  reason: string;
}

// The running re-path, or the last one since the server started. Counts are files.
export interface RepathStatus {
  running: boolean;
  storageLocationId?: number;
  pathPrefix?: string;
  total: number;
  moved: number;
  skipped: number;
  // At most 1000 entries; skipped counts them all.
  skippedItems: RepathSkippedItem[];
  error?: string;
  startedAtUnix?: number;
  finishedAtUnix?: number;
}

// Companion pairing: per-device API keys for /api/v1/agent/*.
// Pairings are admin-managed via the SPA's /companion page. The
// pairing model has one row per device (server-minted unique agent_id)
// with N rows in device_pairing_keys (multi-key per device so rotation
// can have a grace window).
export interface CompanionPairingListItem {
  id: number;
  agentId: string;
  friendlyLabel: string;
  createdAtUnix: number;
  createdBy: string;
  revokedAtUnix?: number;
  activeKeyCount: number;
  deleteDefault: DeviceDeleteDefault;
}

// What a device delete without a scope does on the server: "ignore" keeps the
// server copy, "trash" moves it to the server trash, "ask" keeps it and lets
// the device ask the user later.
export type DeviceDeleteDefault = "ignore" | "trash" | "ask";

// UpdatePairing: PATCH /{id}. Admin only.
export interface UpdateCompanionPairingRequest {
  deleteDefault: DeviceDeleteDefault;
}

export interface UpdateCompanionPairingResponse {
  id: number;
  agentId: string;
  friendlyLabel: string;
  deleteDefault: DeviceDeleteDefault;
}

export interface CompanionPairingDetail {
  id: number;
  agentId: string;
  friendlyLabel: string;
  createdAtUnix: number;
  createdBy: string;
  revokedAtUnix?: number;
  deleteDefault: DeviceDeleteDefault;
  keys: CompanionPairingKey[];
  auditTail: CompanionPairingAuditItem[];
}

export interface CompanionPairingKey {
  id: number;
  keyPreview: string;
  createdAtUnix: number;
  expiresAtUnix?: number;
  revokedAtUnix?: number;
}

export interface CompanionPairingAuditItem {
  id: number;
  actor: string;
  event: string;
  detailsJson: string;
  createdAtUnix: number;
}

export interface CreateCompanionPairingRequest {
  friendlyLabel: string;
}

export interface CreateCompanionPairingResponse {
  pairingId: number;
  agentId: string;
  apiKey: string;
  keyPreview: string;
  pairingUrl: string;
  qrSvg: string;
  createdAtUnix: number;
}

export interface RotateCompanionPairingRequest {
  graceMinutes?: number;
}

export interface RotateCompanionPairingResponse {
  keyId: number;
  apiKey: string;
  keyPreview: string;
  pairingUrl: string;
  qrSvg: string;
  previousKeyExpiresAtUnix: number;
}


export interface RevokeCompanionPairingResponse {
  revokedAtUnix: number;
}

export interface DeleteCompanionPairingResponse {
  ok: boolean;
}

// RenamePairing: POST /{id}/rename -- action-style POST matching /rotate
// and /revoke. Allowed on revoked pairings (history rename is harmless).
export interface RenameCompanionPairingRequest {
  friendlyLabel: string;
}

export interface RenameCompanionPairingResponse {
  id: number;
  agentId: string;
  friendlyLabel: string;
  createdAtUnix: number;
  createdBy: string;
  revokedAtUnix?: number;
}

// PairingCredentials: GET /{id}/credentials -- re-displayable material
// for an existing pairing's current key. apiKey/pairingUrl are empty
// strings when the row has no sealed pairing_url (keyless server or
// pre-00034 legacy); keyPreview is always the newest active key's
// last-4. sealingEnabled is s.box != nil -- whether a secrets box is
// configured on this server *right now*, not row provenance. It only
// tells the SPA how to label an empty pairingUrl: true => "legacy row
// -- rotate to seal", false => "keyless server" (Hermes round 3/4).
// Cache-Control is always private, no-store (set by the server header).
export interface PairingCredentialsResponse {
  pairingId: number;
  agentId: string;
  friendlyLabel: string;
  apiKey: string;
  keyPreview: string;
  pairingUrl: string;
  qrSvg: string;
  sealingEnabled: boolean;
}

export interface ListPairingsResponse {
  pairings: CompanionPairingListItem[];
  total: number;
}

export interface PairingAuditResponse {
  events: CompanionPairingAuditItem[];
  total: number;
}

export type AssetMediaType = "photo" | "video" | "audio" | "timelapse" | "panorama";

export interface AssetQueryParams {
  // false lists every version as its own row; the server's default folds
  // them under their original. A view setting, like sort.
  stack?: boolean;
  // The open smart collection: applies its hand-picked includes and
  // excludes on top of the filters.
  collection?: number;
  // With collection: list as if these filters were the collection's saved
  // query, so edit mode previews what saving them would hold. Never stored.
  collectionPreview?: boolean;
  limit?: number;
  offset?: number;
  cameraMake?: string;
  cameraModel?: string;
  mediaType?: AssetMediaType;
  // Inclusive duration bounds in whole seconds.
  minDuration?: number;
  maxDuration?: number;
  graphStatus?: Asset["graphStatus"];
  storageLocationId?: number;
  lifecycleState?: Asset["lifecycleState"];
  unlinkedOnly?: boolean;
  includeCompanions?: boolean;
  // uploadedByUserId, when set, restricts the list to assets that
  // carry the given attribution FK (media_nodes.uploaded_by_user_id).
  // The "My uploads" filter passes the request's own id; 0 / undefined
  // disables the filter.
  uploadedByUserId?: number;
  // q searches filename, path, selected metadata, tags and annotation
  // text (FTS). Blank disables it.
  q?: string;
  // tag is an exact tag. The server trims and lowercases it.
  tag?: string;
  // location matches a resolved city, region, country (name or ISO code)
  // or named place, case-insensitively.
  location?: string;
  person?: string;
  // personId selects one named person by id (names are unique), or
  // "none" for the assets without a named person; it replaces person. Set by
  // the grid's person sections only.
  personId?: string;
  // capturedFrom / capturedTo bound the capture time as RFC 3339
  // instants, half-open [from, to). The page turns picked days into
  // instants in the browser's time zone.
  capturedFrom?: string;
  capturedTo?: string;
  // addedFrom / addedTo bound when the node was indexed (created_at) as
  // RFC 3339 instants, half-open [from, to).
  addedFrom?: string;
  addedTo?: string;
  // minRating (1-5) keeps assets whose effective rating (user >
  // assistant > file) is at least this.
  minRating?: number;
  // label is the effective colour label (user > assistant > file),
  // case-insensitive.
  label?: string;
  // undescribed keeps assets with no description from any source.
  undescribed?: boolean;
  hasMetadataConflicts?: boolean;
  // editedNotExported keeps live assets a desktop photo catalog marks as edited
  // that have no export (no FINAL_EXPORT or DERIVED_FROM child that is not rejected).
  editedNotExported?: boolean;
  // minQuality (1-100) keeps assets whose quality score (computed by the
  // smart-search worker) is at least this; unscored assets never match.
  minQuality?: number;
  // minAltitude / maxAltitude filter assets by their DJI flight track max
  // altitude in meters (DJISRT:MaxAltRel, falling back to MaxAltAbs).
  minAltitude?: number;
  maxAltitude?: number;
  // hdr keeps videos whose dynamic range (node_metadata ffprobe:hdr) is
  // this; fps keeps videos whose frame rate (ffprobe:fps) equals this at
  // 2 decimals ("29.97", "23.976", "30").
  hdr?: VideoHDR;
  colorProfile?: VideoColorProfile;
  fps?: string;
  // smart is a semantic search by what the footage shows (CLIP); it
  // combines with the other filters. 503 while smart search is off.
  smart?: string;
  // sort is one of the server's whitelisted orders; omitted = "newest"
  // (id DESC, the historical order), or relevance with smart.
  sort?: AssetSort;
}

// GET /api/v1/assets' sections (docs/asset-list.md). Kept out of
// AssetQueryParams: grouping is not a filter.
export type AssetGroupBy = "day" | "month" | "year" | "place" | "camera" | "person";

// groupBy=person is accepted by GET /api/v1/assets/groups only; its sections
// are loaded with personId, not by offset.

export interface AssetListParams extends AssetQueryParams {
  // groupBy orders the list by group first. It cannot be combined with
  // smart or sort: "relevance" (422). Never "person" on the list.
  groupBy?: Exclude<AssetGroupBy, "person">;
  // tzOffsetMin is the browser's current UTC offset in minutes
  // (-new Date().getTimezoneOffset()), used by day, month and year.
  tzOffsetMin?: number;
}

// GET /api/v1/assets/groups takes the list's filters; limit and offset
// are ignored.
export type AssetGroupsParams = Omit<AssetListParams, "limit" | "offset" | "groupBy" | "tzOffsetMin"> & {
  groupBy: AssetGroupBy;
  tzOffsetMin: number;
};

export interface AssetGroup {
  // key is "2026-08-16", "2026-08", "2026", "PT/Lisbon", a camera name, or
  // "none" for the group without a value. A place stored under two spellings
  // makes two groups, the later one numbered ("PT/Lisbon~2"). The number
  // depends on which spellings are in the response, so compare keys only
  // between responses with the same filters; offset is what a refetch of the
  // group passes. Not a display string: show label, never parse the key.
  key: string;
  // label is "city, country" for a place; date groups repeat the ISO key.
  label: string;
  count: number;
  // offset is the position of the group's first asset in the list with the
  // same filters and groupBy. A person group has none on the wire (an asset
  // with several people is in several groups): useAssetGroups numbers the
  // groups one after another, so the grid has a position for every tile,
  // and the section loads by personId instead.
  offset: number;
  // place is a day group's most common "city, country".
  place?: string;
}

export interface AssetGroupsResponse {
  groups: AssetGroup[];
  // total is the number of distinct assets, sent for groupBy=person where
  // the groups overlap and their counts add up to more.
  total?: number;
  // truncated reports more than 5000 groups.
  truncated?: boolean;
}

export type AssetSort =
  | "newest"
  | "relevance"
  | "name_asc"
  | "name_desc"
  | "created_asc"
  | "created_desc"
  | "captured_asc"
  | "captured_desc"
  | "size_asc"
  | "size_desc"
  | "camera_asc"
  | "camera_desc"
  // quality: best quality score first, unscored assets last.
  | "quality";

export type BulkAssetFilter = Omit<AssetQueryParams, "limit" | "offset" | "sort" | "personId" | "stack">;

// GET /api/v1/locations/points accepts the asset list's filters (including
// collection) without paging, sort, stacking or grouping.
export type LocationPointFilters = Omit<
  AssetQueryParams,
  "limit" | "offset" | "sort" | "stack" | "groupBy" | "tzOffsetMin" | "collectionPreview" | "personId"
>;

export interface BulkLocationOp {
  lat: number;
  lon: number;
}

export interface BulkOperations {
  addTags?: string[];
  removeTags?: string[];
  rating?: string;
  label?: string;
  caption?: string;
  title?: string;
  creator?: string;
  copyright?: string;
  location?: BulkLocationOp;
  inheritMetadata?: boolean;
}

export interface BulkAssetsRequest {
  nodeIds?: number[];
  filter?: BulkAssetFilter;
  afterId?: number;
  operations: BulkOperations;
}

export interface BulkAssetError {
  nodeId: number;
  error: string;
}

export interface BulkAssetsResponse {
  total: number;
  succeeded: number;
  failed: number;
  errors: BulkAssetError[];
  hasMore: boolean;
  nextAfterId?: number;
}

// Who wrote a tag. Precedence on the one row per (asset, tag):
// user > assistant > catalog (a pick or reject flag from a desktop photo
// catalog) > embedded (a keyword in the file) > auto (a machine tag) >
// lineage (copied down from sourceNodeId).
export type TagSource = "user" | "assistant" | "catalog" | "embedded" | "lineage" | "auto";

export type AnnotationSource = "user" | "assistant";

// The editable descriptive fields (GET/PUT /api/v1/assets/{id}/fields).
export type AssetFieldName = "rating" | "label" | "title" | "caption" | "creator" | "copyright";

// Precedence: user > catalog (a desktop photo catalog's rating or label) >
// assistant > embedded (the file's own value).
export type AssetFieldSource = "user" | "catalog" | "assistant" | "embedded";

// The colour labels a user may set.
export const ASSET_FIELD_LABELS = ["Red", "Yellow", "Green", "Blue", "Purple"] as const;

export interface AssetFieldValue {
  value: string;
  source: AssetFieldSource;
  userId?: number;
  updatedAt: number;
}

export interface AssetField {
  field: AssetFieldName;
  // The highest-precedence source's value; null when no source has one.
  effective: AssetFieldValue | null;
  // Every source's value, highest precedence first.
  sources: AssetFieldValue[];
}

export interface AssetTag {
  id: number;
  nodeId: number;
  tag: string;
  source: TagSource;
  createdByUserId: number;
  patId?: number;
  createdAt: number;
  confidence?: number;
  model?: string;
  sourceNodeId?: number;
}

export interface AssetAnnotation {
  id: number;
  nodeId: number;
  kind: "description" | "note";
  text: string;
  source: AnnotationSource;
  model?: string;
  createdByUserId: number;
  patId?: number;
  createdAt: number;
  updatedAt: number;
}

export interface TagCount {
  tag: string;
  count: number;
}

// Where an asset was shot (internal/httpapi/locations.go locationDTO).
// exif: its own GPS; dji_srt: a DJI telemetry proxy or embedded djmd stream (sourceNodeId);
// lineage: copied from its parent (sourceNodeId); user: set by a person.
export type LocationSource = "exif" | "dji_srt" | "lineage" | "user";

export interface PlaceRef {
  id: number;
  name: string;
}

export interface AssetLocation {
  lat: number;
  lon: number;
  source: LocationSource;
  sourceNodeId?: number;
  countryCode: string;
  country: string;
  admin1: string;
  city: string;
  setByUserId?: number;
  updatedAt: number;
  // Metres above sea level and, for a DJI photo, above take-off (omitted when unknown).
  altitudeM?: number;
  relativeAltitudeM?: number;
  places: PlaceRef[];
}

export interface TrackPoint {
  tMs: number;
  lat: number;
  lon: number;
  altRel?: number;
  altAbs?: number;
  roll?: number;
  pitch?: number;
  yaw?: number;
  gimbalPitch?: number;
  gimbalYaw?: number;
  gimbalRoll?: number;
}

export interface AssetTrackFeature {
  type: "Feature";
  geometry:
    | { type: "LineString"; coordinates: number[][] }
    | { type: "Point"; coordinates: number[] };
  properties: {
    nodeId: number;
    pointCount: number;
    maxAltRel?: number;
    maxAltAbs?: number;
    distanceM: number;
    points: TrackPoint[];
  };
}

export interface AssetTrackGeoJSON {
  type: "FeatureCollection";
  bbox?: number[];
  features: AssetTrackFeature[];
}

// VideoHDR is the ffprobe:hdr classification the asset list filters by.
export type VideoHDR = "pq" | "hlg" | "none";

// VideoColorProfile is the internal:color_profile filter the asset list accepts.
export type VideoColorProfile = "log" | "hlg" | "normal";

// CollectionQuery is a smart collection's stored filter set: the filter
// params of GET /api/v1/assets (internal/httpapi validateListParams).
// limit, offset and sort are never stored; the server strips them.
export interface CollectionQuery {
  q?: string;
  smart?: string;
  tag?: string;
  person?: string;
  location?: string;
  cameraMake?: string;
  cameraModel?: string;
  mediaType?: AssetMediaType;
  // Inclusive duration bounds in whole seconds.
  minDuration?: number;
  maxDuration?: number;
  graphStatus?: string;
  lifecycleState?: string;
  storageLocationId?: number;
  unlinkedOnly?: boolean;
  includeCompanions?: boolean;
  // undescribed keeps assets with no description from any source.
  undescribed?: boolean;
  uploadedByUserId?: number;
  // RFC 3339 instants, half-open [capturedFrom, capturedTo).
  capturedFrom?: string;
  capturedTo?: string;
  // RFC 3339 instants, half-open [addedFrom, addedTo).
  addedFrom?: string;
  addedTo?: string;
  minRating?: number;
  label?: string;
  minQuality?: number;
  hasMetadataConflicts?: boolean;
  // editedNotExported keeps live assets a desktop photo catalog marks as edited
  // that have no export (no FINAL_EXPORT or DERIVED_FROM child that is not rejected).
  editedNotExported?: boolean;
  minAltitude?: string;
  maxAltitude?: string;
  hdr?: VideoHDR;
  colorProfile?: VideoColorProfile;
  fps?: string;
}

export interface LatestIngestResponse {
  from?: string;
  to?: string;
  count: number;
}

// Collection mirrors internal/httpapi collectionDTO. No count: each card
// asks /api/v1/collections/{id}/count on its own.
export interface Collection {
  id: number;
  name: string;
  query: CollectionQuery;
  shared: boolean;
  ownerUserId: number;
  ownerName: string;
  createdAt: number;
  updatedAt: number;
  // false when the stored query no longer decodes or validates; /count and
  // /assets answer 422 for such a collection.
  queryValid: boolean;
  // Sizes of the hand-picked include and exclude lists.
  includedCount: number;
  excludedCount: number;
}

// CollectionInput is the POST and PUT body. PUT replaces all three.
export interface CollectionInput {
  name: string;
  query: CollectionQuery;
  shared?: boolean;
}

export interface CollectionItemsInput {
  add?: number[];
  remove?: number[];
}

export interface Place {
  id: number;
  name: string;
  lat: number;
  lon: number;
  radiusM: number;
  createdByUserId: number;
  createdAt: number;
  updatedAt: number;
}

export interface PlaceInput {
  name: string;
  lat: number;
  lon: number;
  radiusM: number;
}

/** A CLIP text prompt that auto-tags footage (docs/smart-search.md "Tag rules"). */
export interface TagRule {
  id: number;
  tag: string;
  prompt: string;
  /** Best-frame CLIP score (0..1) at or above which an asset gets the tag. */
  threshold: number;
  enabled: boolean;
  createdByUserId: number;
  createdAt: number;
  updatedAt: number;
}

export interface TagRuleInput {
  tag: string;
  prompt: string;
  threshold: number;
  /** Defaults to true on create; omitted on update keeps the current state. */
  enabled?: boolean;
}

export interface TagRuleMatch {
  assetId: number;
  nodeUuid: string;
  fileName: string;
  lifecycleState: string;
  score: number;
  frameMs: number;
  thumbUpdatedAt?: number;
}

/** POST /api/v1/tag-rules/preview and /api/v1/tag-rules/{id}/preview. Writes nothing. */
export interface TagRulePreview {
  count: number;
  model: string;
  /** The best 20 matches, best first. */
  matches: TagRuleMatch[];
}

/** One proposal of the tag-rule suggestion job (vocabulary sweep). */
export interface TagRuleSuggestion {
  prompt: string;
  /** The (German) tag an accepted rule assigns. */
  tagName: string;
  /** Assets scoring at or above the suggestion threshold when the job ran. */
  matchCount: number;
  /** Up to five of them (asset ids), best first. */
  sampleNodeIds: number[];
}

/** GET /api/v1/tag-rules/suggestions (admin only). */
export interface TagRuleSuggestions {
  suggestions: TagRuleSuggestion[];
  /** The latest suggestion job, absent before the first run. */
  job?: ScanJob;
}

export interface LocationFacets {
  countries: { countryCode: string; country: string; count: number }[];
  cities: { city: string; admin1: string; countryCode: string; country: string; count: number }[];
  places: { id: number; name: string; count: number }[];
}

export interface LocationPoint {
  lat: number;
  lon: number;
  count: number;
  assetId?: number;
  hasTrack: boolean;
}

export interface RevertAssistantTagsResult {
  tagsRemoved: number;
  annotationsRemoved: number;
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

// Settings: a UI-set value takes precedence over config.yaml/.env, which
// stays the bootstrap -- see docs/configuration.md's precedence section.
// "value" is any because a field's runtime type varies with "type"
// (string/int/bool/stringList/pathRewriteList); never present for a secret field, use
// hasValue instead.
export type SettingsFieldType =
  | "string"
  | "int"
  | "bool"
  | "stringList"
  | "pathRewriteList"
  | "cameraClockOffsetList"
  | "cameraTimezoneList"
  | "cameraNameList";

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

export interface CameraClockOffset {
  camera: string;
  offsetSeconds: number;
}
export interface CameraTimezone {
  camera: string;
  timezone: string;
}
// One entry of the cameraNames setting: the model a file reports and the name
// its camera is stored under (a name equal to the camera switches a built-in
// default off).
export interface CameraName {
  camera: string;
  name: string;
}
// GET /api/v1/cameras: one item per distinct (make, raw model) among live
// assets, ordered by name then rawModel.
export type CameraNameSource = "default" | "user" | "none";
export interface CameraSummary {
  make: string;
  rawModel: string;
  name: string;
  source: CameraNameSource;
  count: number;
}
export interface CamerasResponse {
  cameras: CameraSummary[];
}
export type SettingsApplyMode = "live" | "restart" | "never";
export type SettingsFieldSource = "override" | "config";

export interface SettingsField {
  key: string;
  type: SettingsFieldType;
  label: string;
  group: string;
  value?: unknown;
  source: SettingsFieldSource;
  applyMode: SettingsApplyMode;
  secret: boolean;
  // True iff the UI should offer to fill this secret field with a fresh
  // random value instead of requiring the operator to paste one in.
  generatable?: boolean;
  hasValue?: boolean;
  editable: boolean;
  readOnlyReason?: string;
  pendingRestart?: boolean;
  doc?: string;
}

export interface SettingsResponse {
  fields: SettingsField[];
  pendingRestart: string[];
  secretsAvailable: boolean;
}

export interface PutSettingsRequest {
  set?: Record<string, unknown>;
  unset?: string[];
}

export interface NamingTemplateToken {
  name: string;
  label: string;
  example: string;
}

export interface NamingTemplatePreview {
  tokens: NamingTemplateToken[];
  errors: string[];
  paths: string[];
  example: boolean;
  framePath?: string;
}

export interface RetryFailedThumbnailsResponse {
  requeued: number;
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

export type ProcessingWorker =
  | "transcription"
  | "ocr"
  | "smartSearch"
  | "faces"
  | "summaries"
  | "thumbnails"
  | "hashBackfill"
  | "rehash";

export interface ProcessingFailure {
  worker: ProcessingWorker;
  assetId: number;
  path: string;
  // The stored error text, or the state name for workers that store none.
  error: string;
  attempts: number;
  // Unix seconds; null where no time is stored.
  lastAttemptAt: number | null;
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
  // Omitted: all of the worker's failed items.
  assetId?: number;
}

export interface ProcessingRetryResponse {
  requeued: number;
}

export interface PostRestartResponse {
  ok: boolean;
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

// AttributionUser is one row from /api/v1/users (admin-only). Used by
// the asset list's "uploaded by" lookup and the pairing UI's
// "Owned by" selector. externalUid is the stable per-user id
// (Authentik X-Authentik-Uid); username is the denormalized display
// label, refreshed on every ResolveOrCreate.
export interface AttributionUser {
  id: number;
  authProvider: string;
  externalUid: string;
  username: string;
  email?: string;
  createdAt: number;
  lastSeenAt: number;
  isAdmin?: boolean;
  source?: string;
  disabledAt?: number;
  mfaEnabled?: boolean;
}

// GET /api/v1/users query. q searches username/email server-side; ids
// restricts the result to specific users (the asset list resolves the
// uploader names on its current page this way).
export interface ListUsersParams {
  limit?: number;
  offset?: number;
  q?: string;
  ids?: number[];
}

export interface ListUsersResponse {
  users: AttributionUser[];
  total: number;
}

export interface CreateUserInput {
  username: string;
  email?: string;
  password?: string;
  isAdmin?: boolean;
}

export interface CreateUserResponse {
  user: AttributionUser;
  temporaryPassword?: string;
  shownOnceNotice?: string;
}

export interface UpdateUserInput {
  isAdmin?: boolean;
}

export interface UpdateUserResponse {
  ok: boolean;
  user: AttributionUser;
}

export interface RevokeUserSessionsResponse {
  ok: boolean;
  id: number;
  revokedCount: number;
}

// AuditEntry is the merged row shape returned by /api/v1/audit. Source
// discriminates actor_audit (cross-cutting admin event log) from
// login_audit (PR #407's local-auth login/reset log); the route merges
// them via ?type=activity|login.
export interface AuditEntry {
  id: number;
  source: "actor_audit" | "login_audit";
  actorUserId?: number;
  actorKind: string;
  actorName: string;
  event: string;
  resourceType?: string;
  resourceId?: string;
  detailsJson?: string;
  createdAt: number;
  // Activity rows only. authProvider is authentik, local, pat or oauth.
  // patId is null when no personal access token acted. patName is the
  // token's name when patId is set.
  authProvider?: string;
  patId?: number | null;
  patName?: string;
}

export interface AuditQueryParams {
  type?: "activity" | "login";
  actorUserId?: number;
  event?: string;
  resourceType?: string;
  resourceId?: string;
  sinceUnix?: number;
  untilUnix?: number;
  limit?: number;
  offset?: number;
}

// MFA (PR #410)

export interface MfaSetupResponse {
  otpauthURI: string;
  asciiQR: string;
  // qrSvg is an SVG QR code of otpauthURI (internal/qr). Omitted when
  // the server couldn't render one; the URI alone still works.
  qrSvg?: string;
}

export interface MfaEnableInput {
  code: string;
}

export interface MfaEnableResponse {
  ok: boolean;
  recoveryCodes: string[];
  notice: string;
}

export interface MfaChallengeInput {
  code: string;
}

export interface MfaChallengeResponse {
  ok: boolean;
}

export interface MfaDisableInput {
  password: string;
  code: string;
}

// Personal access tokens (internal/httpapi/pats.go). A live admin may
// mint any grantable scope list; a live non-admin may mint, list and
// revoke their own MCP-only tokens (every scope starts with "mcp:"). A
// non-MCP token authenticates only while its owner is still an admin.

// PatScope mirrors auth.PATGrantableScopes. "*" is the full-access
// wildcard; "admin" covers every admin route without its own scope; the
// "mcp:*" scopes admit a token to /mcp and its tools.
export type PatScope =
  | "admin"
  | "pats:write"
  | "pairings:write"
  | "mcp:read"
  | "mcp:review"
  | "mcp:enrich"
  | "*";

export interface Pat {
  id: number;
  name: string;
  scopes: string[];
  createdAt: number;
  lastUsedAt?: number;
  expiresAt?: number;
  revokedAt?: number;
  hashedKeyPrefix: string;
}

export interface ListPatsResponse {
  pats: Pat[];
  total: number;
}

export interface CreatePatInput {
  name: string;
  scopes: string[];
  // Unix seconds; omit for a token that never expires.
  expiresAt?: number;
}

export interface CreatePatResponse {
  // Shown exactly once; the server never returns it again.
  plaintext: string;
  id: number;
  name: string;
  scopes: string[];
  createdAt: number;
  hashedKeyPrefix: string;
}

export interface LoginResponse {
  ok: boolean;
  mfaRequired?: boolean;
}

export interface AssetPerson {
  name: string;
  source: "immich" | "lineage" | "user" | "faces" | "faces_proxy";
  immichPersonId?: string;
  sourceNodeId?: number;
  createdAt: number;
}
export interface PersonCount { name: string; count: number }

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
export interface FaceClusterList {
  clusters: FaceCluster[];
  belowMinAppearances: number;
}

export interface FaceClusterQuery {
  named?: "all" | "yes" | "no";
  hidden?: boolean;
  minAppearances?: number;
  limit?: number;
  offset?: number;
}

// POST /api/v1/trash/purge (internal/httpapi/trash_purge.go): permanently
// deletes trashed assets. A purged asset's bytes are unlinked and it drops
// out of every asset list, the TRASHED filter included; restore refuses it.
/** POST /api/v1/assets/{id}/trash body. */
export interface TrashAssetRequest {
  keepExports: boolean;
  /**
   * true queues a removal on each paired device that holds a copy of every
   * node the trash moves; false queues none. Omitted: the server's
   * trash.removeFromDevicesDefault setting decides.
   */
  removeFromDevices?: boolean;
}

export interface PurgeTrashRequest {
  assetIds?: number[];
  // all deletes every trashed asset the caller may delete (their own
  // uploads; an admin: every one).
  all?: boolean;
  // afterId resumes a batched purge (the previous response's nextAfterId).
  afterId?: number;
}

// The server works in bounded batches (so a request answers inside its
// write timeout): while hasMore, send the request again with
// afterId = nextAfterId.
export interface PurgeTrashResponse {
  purged: number[];
  skipped: { assetId: number; reason: string }[];
  hasMore: boolean;
  nextAfterId: number;
}
