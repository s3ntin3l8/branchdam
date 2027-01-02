import type {
  FileInboxItemRequest,
  InboxItem,
  ListRetireParams,
  ListRetireResponse,
  RetireActionsRequest,
  RetireActionsResponse,
  ListInboxResponse,
  AssetPublish,
  PublishOverridesRequest,
  PublishOverridesResponse,
  MoveToArchiveRequest,
  MoveToArchiveResponse,
  PublishStatus,
  DisplayLut,
  AssetField,
  AssetFieldName,
  AdminResetPasswordInput,
  AdminResetPasswordResponse,
  Asset,
  AssetDetail,
  AssetFacets,
  AssetFramesResponse,
  AssetAnnotation,
  AssetGraph,
  AssetGroupsParams,
  AssetGroupsResponse,
  AssetListParams,
  AssetQueryParams,
  LatestIngestResponse,
  AssetLocation,
  AssetFace,
  AssetPerson,
  FaceAppearance,
  FaceCluster,
  FaceClusterList,
  FaceClusterQuery,
  FaceReviewItem,
  FaceNameSuggestion,
  FaceRematchResult,
  FaceSamePersonList,
  FaceStatus,
  ImmichPeopleStatus,
  SmartSearchStatus,
  TranscribeStatus,
  LLMStatus,
  LLMTestResult,
  LLMModelsResult,
  OcrStatus,
  ThumbnailStatus,
  ProcessingHashStatus,
  PersonCount,
  AssetSyncStatus,
  AssetTag,
  AssetTrackGeoJSON,
  AssetTranscript,
  AssetOcr,
  AssetEnrichment,
  AuditEntry,
  AuditQueryParams,
  AuditQueueParams,
  AuditQueueResponse,
  BulkAssetsRequest,
  BulkAssetsResponse,
  CheckContentResult,
  CompanionPairingDetail,
  Config,
  CameraClockOffset,
  CaptureClockReference,
  CaptureTimeResult,
  CreateCompanionPairingRequest,
  CreateCompanionPairingResponse,
  CreateEdgeInput,
  CreateUserInput,
  CreateUserResponse,
  DeleteCompanionPairingResponse,
  Edge,
  CreatePatInput,
  CreatePatResponse,
  InheritMetadataResponse,
  InFlightUploadList,
  AgentImportList,
  DeleteImportInput,
  JobsQueryParams,
  LineageResponse,
  ListPairingsResponse,
  ListPatsResponse,
  ListLUTsResponse,
  LUTEntry,
  ListUsersParams,
  ListUsersResponse,
  LocationFacets,
  LocationPoint,
  LocationSuggestionActionResponse,
  LocationSuggestion,
  LocationSuggestionBulkRequest,
  LocationSuggestionConfirmRequest,
  LocationSuggestionBulkResponse,
  LocationSuggestionListParams,
  LocationSuggestionListResponse,
  SimilarAssetsResponse,
  SimilarMode,
  PurgeTrashRequest,
  TrashAssetRequest,
  PurgeTrashResponse,
  LoginInput,
  LoginResponse,
  Me,
  MfaChallengeInput,
  MfaDisableInput,
  MfaEnableInput,
  MfaEnableResponse,
  MfaChallengeResponse,
  MfaSetupResponse,
  NodeMetadatum,
  PairingAuditResponse,
  PairingCredentialsResponse,
  PasswordResetConfirmInput,
  PasswordResetConfirmResponse,
  PasswordResetRequestInput,
  PasswordResetRequestResponse,
  Place,
  PlaceInput,
  Collection,
  CollectionInput,
  CollectionItemsInput,
  CollectionPublishInput,
  PublishActivateInput,
  PublishApplyRulesInput,
  PublishPreview,
  PublishPreviewInput,
  PublishPreviewAssetsParams,
  SavedFilter,
  CreateSavedFilterInput,
  RenameSavedFilterInput,
  PostBackupResponse,
  PostRestartResponse,
  ProcessingFailuresParams,
  ProcessingFailuresResponse,
  ProcessingRetryInput,
  ProcessingRetryResponse,
  RetryFailedThumbnailsResponse,
  UploadRefileResponse,
  PruneRequest,
  PruneResponse,
  RepathApplyRequest,
  RepathPlanRequest,
  RepathPlanResponse,
  RepathStatus,
  PutSettingsRequest,
  PutStorageLocationRequest,
  RenameCompanionPairingRequest,
  RenameCompanionPairingResponse,
  ResetEdgeReviewResponse,
  RevertAssistantTagsResult,
  RevokeCompanionPairingResponse,
  RevokeUserSessionsResponse,
  RotateCompanionPairingRequest,
  RotateCompanionPairingResponse,
  UpdateCompanionPairingRequest,
  UpdateCompanionPairingResponse,
  ScanJob,
  CamerasResponse,
  SettingsResponse,
  NamingTemplatePreview,
  SetupAdminInput,
  SetupStatus,
  SourceStatusResult,
  StartScanRequest,
  StorageHealth,
  StorageLocationStats,
  StorageLocation,
  TagCount,
  TagRule,
  TagRuleInput,
  TagRulePreview,
  TagRuleSuggestions,
  UpdateUserInput,
  UpdateUserResponse,
  UploadOptions,
  UploadProgressEvent,
  WebUploadResponse,
} from "./types";
import { assetFilterQuery } from "../lib/assetQuery";

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
    this.name = "ApiError";
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: { "Content-Type": "application/json", ...init?.headers },
  });
  if (!res.ok) {
    let detail = res.statusText;
    try {
      const body = (await res.json()) as { detail?: string };
      if (body.detail) detail = body.detail;
    } catch {
      // response body wasn't JSON -- fall back to statusText
    }
    if (res.status === 401 || res.status === 403) {
      // Layout listens for this to re-check /api/v1/me (a lost session
      // redirects to /login); AuthErrorBanner shows it only for a 401.
      // A 403 is usually a page-level "not allowed" (an admin-only list
      // for a non-admin) that the page renders itself.
      window.dispatchEvent(
        new CustomEvent<ApiAuthErrorDetail>(API_AUTH_ERROR_EVENT, {
          detail: { status: res.status, message: detail, path },
        })
      );
    }
    throw new ApiError(res.status, detail);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

// API_AUTH_ERROR_EVENT fires on window for every 401/403 API response.
// API_AUTH_SUCCESS_EVENT fires only when /api/v1/me confirms a signed-in
// session -- not on any 2xx, whose ordering against a parallel query's
// 401 would otherwise make the auth banner flicker.
export const API_AUTH_ERROR_EVENT = "api-auth-error";
export const API_AUTH_SUCCESS_EVENT = "api-auth-success";
export const ME_PATH = "/api/v1/me";

export interface ApiAuthErrorDetail {
  status: number;
  message: string;
  path: string;
}

async function fetchMe(): Promise<Me> {
  const me = await request<Me>(ME_PATH);
  if (me.authenticated) {
    window.dispatchEvent(new CustomEvent(API_AUTH_SUCCESS_EVENT));
  }
  return me;
}

export const api = {
  me: fetchMe,
  config: () => request<Config>("/api/v1/config"),

  listStorageLocations: () => request<{ locations: StorageLocation[] }>("/api/v1/storage-locations"),

  // Multi-user attribution: list of all users (admin-only). Backs the
  // pairing UI's "Owned by" selector, the asset list's "uploaded by"
  // display, and the Users administration page. Returns 503 when the
  // server hasn't wired attribution -- matches the route's 503 contract.
  listUsers: (params: ListUsersParams = {}) => {
    const qs = new URLSearchParams();
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    if (params.q?.trim()) qs.set("q", params.q.trim());
    if (params.ids && params.ids.length > 0) qs.set("ids", params.ids.join(","));
    const q = qs.toString();
    return request<ListUsersResponse>(`/api/v1/users${q ? `?${q}` : ""}`);
  },
  createUser: (input: CreateUserInput) =>
    request<CreateUserResponse>("/api/v1/admin/users", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  disableUser: (userId: number) =>
    request<{ ok: boolean; id: number; disabledAt: number }>(`/api/v1/admin/users/${userId}/disable`, {
      method: "POST",
    }),
  enableUser: (userId: number) =>
    request<{ ok: boolean; id: number }>(`/api/v1/admin/users/${userId}/enable`, {
      method: "POST",
    }),
  updateUser: (userId: number, input: UpdateUserInput) =>
    request<UpdateUserResponse>(`/api/v1/admin/users/${userId}`, {
      method: "PATCH",
      body: JSON.stringify(input),
    }),
  revokeUserSessions: (userId: number) =>
    request<RevokeUserSessionsResponse>(`/api/v1/admin/users/${userId}/revoke-sessions`, {
      method: "POST",
    }),
  listAudit: (params: AuditQueryParams = {}) => {
    const qs = new URLSearchParams();
    if (params.type) qs.set("type", params.type);
    if (params.actorUserId) qs.set("actorUserId", String(params.actorUserId));
    if (params.event) qs.set("event", params.event);
    if (params.resourceType) qs.set("resourceType", params.resourceType);
    if (params.resourceId) qs.set("resourceId", params.resourceId);
    if (params.sinceUnix) qs.set("sinceUnix", String(params.sinceUnix));
    if (params.untilUnix) qs.set("untilUnix", String(params.untilUnix));
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    return request<{ entries: AuditEntry[]; total: number }>(`/api/v1/audit?${qs.toString()}`);
  },

  // Local-auth endpoints (only meaningful when auth.mode is local or both).
  // The SPA calls setupStatus() on the login page to decide whether to
  // render the first-user setup form vs the login form; setupAdmin()
  // creates the first admin and auto-logs them in via Set-Cookie;
  // login() is the standard login form post.
  setupStatus: () => request<SetupStatus>("/api/v1/setup/status"),
  setupAdmin: (input: SetupAdminInput) =>
    request<{ ok: boolean }>("/api/v1/setup/admin", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  login: (input: LoginInput) =>
    request<LoginResponse>("/api/v1/login", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  logout: () => request<void>("/api/v1/session", { method: "DELETE" }),

  // Password-reset endpoints (PR #409). /request is no-auth and always
  // returns 200; /confirm is no-auth and 200/404; /admin/users/{id}/reset-
  // password is admin-only and returns the new plaintext once.
  requestPasswordReset: (input: PasswordResetRequestInput) =>
    request<PasswordResetRequestResponse>("/api/v1/password-reset/request", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  confirmPasswordReset: (input: PasswordResetConfirmInput) =>
    request<PasswordResetConfirmResponse>("/api/v1/password-reset/confirm", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  adminResetPassword: (userId: number) =>
    request<AdminResetPasswordResponse>(
      `/api/v1/admin/users/${userId}/reset-password`,
      { method: "POST", body: JSON.stringify({} as AdminResetPasswordInput) }
    ),

  // MFA endpoints (PR #410).
  mfaSetup: () =>
    request<MfaSetupResponse>("/api/v1/mfa/setup", { method: "POST" }),
  mfaEnable: (input: MfaEnableInput) =>
    request<MfaEnableResponse>("/api/v1/mfa/enable", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  mfaChallenge: (input: MfaChallengeInput) =>
    request<MfaChallengeResponse>("/api/v1/mfa/challenge", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  mfaDisable: (input: MfaDisableInput) =>
    request<{ ok: boolean }>("/api/v1/mfa/disable", {
      method: "POST",
      body: JSON.stringify(input),
    }),

  // Personal access tokens (internal/httpapi/pats.go). Admins may mint
  // any grantable scope; non-admins only mcp:read and mcp:enrich.
  listPats: (params: { limit?: number; offset?: number } = {}) => {
    const qs = new URLSearchParams();
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    const q = qs.toString();
    return request<ListPatsResponse>(`/api/v1/users/me/pats${q ? `?${q}` : ""}`);
  },
  createPat: (input: CreatePatInput) =>
    request<CreatePatResponse>("/api/v1/users/me/pats", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  revokePat: (id: number) =>
    request<{ ok: boolean }>(`/api/v1/users/me/pats/${id}/revoke`, { method: "POST" }),

  listAssets: (params: AssetListParams = {}) => {
    const qs = assetFilterQuery(params);
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    if (params.groupBy) qs.set("groupBy", params.groupBy);
    if (params.tzOffsetMin) qs.set("tzOffsetMin", String(params.tzOffsetMin));
    return request<{ assets: Asset[]; total: number }>(`/api/v1/assets?${qs.toString()}`);
  },
  latestIngest: () => request<LatestIngestResponse>("/api/v1/assets/latest-ingest"),
  getAssetStack: (id: number, params: AssetQueryParams = {}) =>
    request<{ assets: Asset[] }>(`/api/v1/assets/${id}/stack?${assetFilterQuery(params).toString()}`),
  listAssetGroups: (params: AssetGroupsParams) => {
    const qs = assetFilterQuery(params);
    qs.set("groupBy", params.groupBy);
    qs.set("tzOffsetMin", String(params.tzOffsetMin));
    return request<AssetGroupsResponse>(`/api/v1/assets/groups?${qs.toString()}`);
  },
  bulkAssets: (body: BulkAssetsRequest, signal?: AbortSignal) =>
    request<BulkAssetsResponse>("/api/v1/assets/bulk", {
      method: "POST",
      body: JSON.stringify(body),
      signal,
    }),
  listAssetTags: (id: number) => request<{ tags: AssetTag[] }>(`/api/v1/assets/${id}/tags`),
  addAssetTag: (id: number, tag: string) =>
    request<AssetTag>(`/api/v1/assets/${id}/tags`, {
      method: "POST",
      body: JSON.stringify({ tag }),
    }),
  deleteAssetTag: (id: number, tag: string) =>
    request<{ ok: boolean }>(`/api/v1/assets/${id}/tags/${encodeURIComponent(tag)}`, { method: "DELETE" }),
  listAssetAnnotations: (id: number) =>
    request<{ annotations: AssetAnnotation[] }>(`/api/v1/assets/${id}/annotations`),
  putAssetDescription: (id: number, text: string, model?: string) =>
    request<AssetAnnotation>(`/api/v1/assets/${id}/annotations/description`, {
      method: "PUT",
      body: JSON.stringify(model ? { text, model } : { text }),
    }),
  getAssetFields: (id: number) => request<{ fields: AssetField[] }>(`/api/v1/assets/${id}/fields`),
  // An empty value clears the user's override, so the file's value applies again.
  putAssetField: (id: number, field: AssetFieldName, value: string) =>
    request<AssetField>(`/api/v1/assets/${id}/fields/${field}`, {
      method: "PUT",
      body: JSON.stringify({ value }),
    }),
  listTags: () => request<{ tags: TagCount[] }>("/api/v1/tags"),
  revertAssistantTags: (body: { source: "assistant"; patId?: number; since?: number }) =>
    request<RevertAssistantTagsResult>("/api/v1/tags/revert", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  getAssetLocation: (id: number) => request<{ location: AssetLocation | null }>(`/api/v1/assets/${id}/location`),
  putAssetLocation: (id: number, lat: number, lon: number) =>
    request<{ location: AssetLocation | null }>(`/api/v1/assets/${id}/location`, {
      method: "PUT",
      body: JSON.stringify({ lat, lon }),
    }),
  deleteAssetLocation: (id: number) =>
    request<{ ok: boolean }>(`/api/v1/assets/${id}/location`, { method: "DELETE" }),
  getAssetPeople: (id: number) => request<{ people: AssetPerson[] }>(`/api/v1/assets/${id}/people`),
  deleteAssetPerson: (id: number, name: string) => request<{ ok: boolean }>(`/api/v1/assets/${id}/people/${encodeURIComponent(name)}`, { method: "DELETE" }),
  listPeople: () => request<{ people: PersonCount[] }>("/api/v1/people"),
  getAssetFaces: (id: number) => request<{ faces: AssetFace[] }>(`/api/v1/assets/${id}/faces`),
  getFaceStatus: () => request<FaceStatus>("/api/v1/faces/status"),
  immichPeopleStatus: () => request<ImmichPeopleStatus>("/api/v1/immich/people/status"),
  syncImmichPeople: () => request<{ ok: boolean }>("/api/v1/immich/people/sync", { method: "POST" }),
  getSmartSearchStatus: () => request<SmartSearchStatus>("/api/v1/smart-search/status"),
  getAssetTranscript: (id: number) => request<AssetTranscript>(`/api/v1/assets/${id}/transcript`),
  getTranscribeStatus: () => request<TranscribeStatus>("/api/v1/transcribe/status"),
  deleteTranscriptSummary: (id: number) =>
    request<{ ok: boolean }>(`/api/v1/assets/${id}/transcript/summary`, { method: "DELETE" }),
  regenerateTranscriptSummary: (id: number) =>
    request<{ ok: boolean }>(`/api/v1/assets/${id}/transcript/summary`, { method: "POST" }),
  getLLMStatus: () => request<LLMStatus>("/api/v1/llm/status"),
  testLLMConnection: () => request<LLMTestResult>("/api/v1/llm/test", { method: "POST" }),
  getLLMModels: () => request<LLMModelsResult>("/api/v1/llm/models"),
  getAssetOcr: (id: number) => request<AssetOcr>(`/api/v1/assets/${id}/ocr`),
  getAssetEnrichment: (id: number) => request<AssetEnrichment>(`/api/v1/assets/${id}/enrichment`),
  getOcrStatus: () => request<OcrStatus>("/api/v1/ocr/status"),
  getProcessingHashStatus: () => request<ProcessingHashStatus>("/api/v1/processing/hash-status"),
  getThumbnailStatus: () => request<ThumbnailStatus>("/api/v1/thumbnails/status"),
  listSettingsLUTs: () => request<ListLUTsResponse>("/api/v1/settings/luts"),
  // camera empty or omitted: the profile's default LUT.
  uploadSettingsLUT: async (profile: string, file: File, camera = ""): Promise<LUTEntry> => {
    const formData = new FormData();
    formData.append("file", file);
    const qs = camera ? `?camera=${encodeURIComponent(camera)}` : "";
    const res = await fetch(`/api/v1/settings/luts/${encodeURIComponent(profile)}${qs}`, {
      method: "PUT",
      body: formData,
    });
    if (!res.ok) {
      let detail = res.statusText;
      try {
        const body = (await res.json()) as { detail?: string };
        if (body.detail) detail = body.detail;
      } catch {
        // non-JSON response
      }
      throw new ApiError(res.status, detail);
    }
    return (await res.json()) as LUTEntry;
  },
  deleteSettingsLUT: (profile: string, camera = "") =>
    request<LUTEntry>(
      `/api/v1/settings/luts/${encodeURIComponent(profile)}${camera ? `?camera=${encodeURIComponent(camera)}` : ""}`,
      { method: "DELETE" },
    ),
  listFaceClusters: (params: FaceClusterQuery = {}) => {
    const qs = new URLSearchParams();
    if (params.named) qs.set("named", params.named);
    if (params.hidden) qs.set("hidden", "true");
    if (params.includeHidden) qs.set("includeHidden", "true");
    if (params.minAppearances !== undefined) qs.set("minAppearances", String(params.minAppearances));
    if (params.hideSmall) qs.set("hideSmall", "true");
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    return request<FaceClusterList>(`/api/v1/faces/clusters?${qs.toString()}`);
  },
  getFaceCluster: (id: number, limit = 100, offset = 0) =>
    request<{ cluster: FaceCluster; appearances: FaceAppearance[] }>(
      `/api/v1/faces/clusters/${id}?limit=${limit}&offset=${offset}`,
    ),
  nameFaceCluster: (id: number, name: string) =>
    request<{ id: number }>(`/api/v1/faces/clusters/${id}`, { method: "PUT", body: JSON.stringify({ name }) }),
  mergeFaceCluster: (id: number, into: number) =>
    // Returns the surviving cluster: a named person is never merged into an unnamed one.
    request<{ id: number }>(`/api/v1/faces/clusters/${id}/merge`, { method: "POST", body: JSON.stringify({ into }) }),
  hideFaceCluster: (id: number) => request<{ ok: boolean; collected: number }>(`/api/v1/faces/clusters/${id}/hide`, { method: "POST" }),
  unhideFaceCluster: (id: number) => request<{ ok: boolean }>(`/api/v1/faces/clusters/${id}/unhide`, { method: "POST" }),
  forgetFaceCluster: (id: number) => request<{ ok: boolean }>(`/api/v1/faces/clusters/${id}`, { method: "DELETE" }),
  listFaceSamePerson: (limit = 50, offset = 0) =>
    request<FaceSamePersonList>(`/api/v1/faces/same-person?limit=${limit}&offset=${offset}`),
  dismissFaceSamePerson: (clusterId: number, otherClusterId: number) =>
    request<{ ok: boolean }>("/api/v1/faces/same-person/dismiss", {
      method: "POST",
      body: JSON.stringify({ clusterId, otherClusterId }),
    }),
  listFaceReview: (limit = 50, offset = 0) =>
    request<{ items: FaceReviewItem[]; total: number }>(`/api/v1/faces/review?limit=${limit}&offset=${offset}`),
  listFaceNameSuggestions: (limit = 50, offset = 0) =>
    request<{ items: FaceNameSuggestion[]; hasMore: boolean }>(`/api/v1/faces/name-suggestions?limit=${limit}&offset=${offset}`),
  reviewFaceNameSuggestion: (id: number, action: "accept" | "dismiss") =>
    request<{ ok: boolean }>(`/api/v1/faces/name-suggestions/${id}/${action}`, { method: "POST" }),
  reviewFacesBulk: (ids: number[], action: "confirm" | "reject") =>
    request<{ done: number; skipped: number[] }>("/api/v1/faces/review/bulk", {
      method: "POST",
      body: JSON.stringify({ ids, action }),
    }),
  confirmFace: (id: number) => request<{ ok: boolean }>(`/api/v1/faces/appearances/${id}/confirm`, { method: "POST" }),
  rejectFace: (id: number) => request<{ ok: boolean }>(`/api/v1/faces/appearances/${id}/reject`, { method: "POST" }),
  moveFace: (id: number, clusterId: number) =>
    request<{ ok: boolean }>(`/api/v1/faces/appearances/${id}/move`, { method: "POST", body: JSON.stringify({ clusterId }) }),
  rescanFaces: (assetId?: number) =>
    request<{ ok: boolean }>("/api/v1/faces/rescan", { method: "POST", body: JSON.stringify(assetId ? { assetId } : {}) }),
  rematchFaces: () => request<FaceRematchResult>("/api/v1/faces/rematch", { method: "POST" }),
  wipeFaces: () => request<{ ok: boolean }>("/api/v1/faces", { method: "DELETE" }),
  faceCropUrl: (appearanceId: number) => `/api/v1/faces/appearances/${appearanceId}/crop`,
  listLocations: () => request<LocationFacets>("/api/v1/locations"),
  getLocationPoints: (bbox: string, zoom: number, filters?: import("./types").LocationPointFilters) => {
    const qs = filters ? assetFilterQuery({ ...filters, sort: undefined }) : new URLSearchParams();
    qs.set("bbox", bbox);
    qs.set("zoom", String(zoom));
    return request<LocationPoint[]>(`/api/v1/locations/points?${qs.toString()}`);
  },
  getAssetTrack: (id: number) => request<AssetTrackGeoJSON>(`/api/v1/assets/${id}/track`),
  listPlaces: () => request<{ places: Place[] }>("/api/v1/places"),
  createPlace: (body: PlaceInput) =>
    request<Place>("/api/v1/places", { method: "POST", body: JSON.stringify(body) }),
  updatePlace: (id: number, body: PlaceInput) =>
    request<Place>(`/api/v1/places/${id}`, { method: "PUT", body: JSON.stringify(body) }),
  deletePlace: (id: number) => request<{ ok: boolean }>(`/api/v1/places/${id}`, { method: "DELETE" }),
  listTagRules: () => request<{ rules: TagRule[] }>("/api/v1/tag-rules"),
  createTagRule: (body: TagRuleInput) =>
    request<TagRule>("/api/v1/tag-rules", { method: "POST", body: JSON.stringify(body) }),
  updateTagRule: (id: number, body: TagRuleInput) =>
    request<TagRule>(`/api/v1/tag-rules/${id}`, { method: "PUT", body: JSON.stringify(body) }),
  deleteTagRule: (id: number) => request<{ ok: boolean }>(`/api/v1/tag-rules/${id}`, { method: "DELETE" }),
  previewTagRule: (body: { prompt: string; threshold: number }) =>
    request<TagRulePreview>("/api/v1/tag-rules/preview", { method: "POST", body: JSON.stringify(body) }),
  previewSavedTagRule: (id: number) =>
    request<TagRulePreview>(`/api/v1/tag-rules/${id}/preview`, { method: "POST" }),
  listTagRuleSuggestions: () => request<TagRuleSuggestions>("/api/v1/tag-rules/suggestions"),
  runTagRuleSuggestions: () => request<{ jobId: number }>("/api/v1/tag-rules/suggestions/run", { method: "POST" }),
  runCaptureTimezoneBackfill: () =>
    request<{ jobId: number }>("/api/v1/metadata/capture-timezone/backfill", { method: "POST" }),
  acceptTagRuleSuggestion: (prompt: string) =>
    request<TagRule>(`/api/v1/tag-rules/suggestions/${encodeURIComponent(prompt)}/accept`, { method: "POST" }),
  listCollections: () => request<{ collections: Collection[] }>("/api/v1/collections"),
  getCollectionCount: (id: number) => request<{ total: number }>(`/api/v1/collections/${id}/count`),
  createCollection: (body: CollectionInput) =>
    request<Collection>("/api/v1/collections", { method: "POST", body: JSON.stringify(body) }),
  updateCollection: (id: number, body: CollectionInput) =>
    request<Collection>(`/api/v1/collections/${id}`, { method: "PUT", body: JSON.stringify(body) }),
  updateCollectionItems: (id: number, body: CollectionItemsInput) =>
    request<Collection>(`/api/v1/collections/${id}/items`, { method: "POST", body: JSON.stringify(body) }),
  deleteCollection: (id: number) => request<{ ok: boolean }>(`/api/v1/collections/${id}`, { method: "DELETE" }),
  listSavedFilters: () => request<{ filters: SavedFilter[] }>("/api/v1/saved-filters"),
  createSavedFilter: (body: CreateSavedFilterInput) =>
    request<SavedFilter>("/api/v1/saved-filters", { method: "POST", body: JSON.stringify(body) }),
  renameSavedFilter: (id: number, body: RenameSavedFilterInput) =>
    request<SavedFilter>(`/api/v1/saved-filters/${id}`, { method: "PATCH", body: JSON.stringify(body) }),
  deleteSavedFilter: (id: number) => request<{ ok: boolean }>(`/api/v1/saved-filters/${id}`, { method: "DELETE" }),
  getAssetFacets: (filters?: AssetQueryParams) => {
    const qs = filters ? assetFilterQuery(filters).toString() : "";
    return request<AssetFacets>(`/api/v1/assets/facets${qs ? `?${qs}` : ""}`);
  },
  getAsset: (id: number) => request<AssetDetail>(`/api/v1/assets/${id}`),
  listAssetFrames: (id: number, params: { limit: number; offset: number }) =>
    request<AssetFramesResponse>(`/api/v1/assets/${id}/frames?limit=${params.limit}&offset=${params.offset}`),
  // mode omitted keeps the perceptual default (and the URL unchanged).
  getSimilarAssets: (id: number, mode?: SimilarMode) =>
    request<SimilarAssetsResponse>(`/api/v1/assets/${id}/similar${mode ? `?mode=${mode}` : ""}`),
  deleteAsset: (id: number) => request<{ ok: boolean }>(`/api/v1/assets/${id}`, { method: "DELETE" }),
  trashAsset: (id: number, body: TrashAssetRequest) =>
    request<{ ok: boolean }>(`/api/v1/assets/${id}/trash`, { method: "POST", body: JSON.stringify(body) }),
  restoreAsset: (id: number) => request<{ ok: boolean }>(`/api/v1/assets/${id}/restore`, { method: "POST" }),
  purgeTrash: (body: PurgeTrashRequest) =>
    request<PurgeTrashResponse>("/api/v1/trash/purge", { method: "POST", body: JSON.stringify(body) }),
  setCaptureClockOffset: (id: number, body: CaptureClockReference) =>
    request<CameraClockOffset>(`/api/v1/assets/${id}/capture-clock-offset`, { method: "POST", body: JSON.stringify(body) }),
  // capturedAt is RFC 3339 with an offset. The server moves an upload-engine
  // file to the folder of the new time and says so in the result.
  setCaptureTime: (id: number, capturedAt: string) =>
    request<CaptureTimeResult>(`/api/v1/assets/${id}/capture-time`, { method: "PUT", body: JSON.stringify({ capturedAt }) }),
  resetCaptureTime: (id: number) =>
    request<CaptureTimeResult>(`/api/v1/assets/${id}/capture-time`, { method: "DELETE" }),
  getAssetMetadata: (id: number) => request<{ metadata: NodeMetadatum[] }>(`/api/v1/assets/${id}/metadata`),
  getAssetGraph: (id: number) => request<AssetGraph>(`/api/v1/assets/${id}/graph`),
  getAssetLineage: (id: number | string, depth = 2) => request<LineageResponse>(`/api/v1/assets/${id}/lineage?depth=${depth}`),
  getAssetSyncStatus: (id: number) => request<AssetSyncStatus>(`/api/v1/assets/${id}/sync-status`),
  retrySync: (id: number) => request<{ requeued: number }>(`/api/v1/assets/${id}/sync/retry`, { method: "POST" }),

  // Not a request<T> call -- this is a plain URL for an <img src>, served
  // directly off the mux (see internal/httpapi/thumbnail.go), not through
  // Huma's JSON response path. The browser's own session cookie carries
  // auth, same as any other same-origin image request.
  // version is a cache-buster (streamVersion for streams): these URLs are
  // otherwise stable. The server marks streams cacheable for an hour, so a rewritten
  // file would keep showing the old bytes until the cache expired.
  // For thumbnails pass thumbnailVersion(node): the server lets the browser
  // keep only that format, and revalidates anything else by ETag.
  thumbnailUrl: (id: number, version?: string) =>
    `/api/v1/assets/${id}/thumbnail${version ? `?v=${encodeURIComponent(version)}` : ""}`,
  // A plain URL for a <video src>; revalidated by ETag like thumbnails.
  previewClipUrl: (id: number) => `/api/v1/assets/${id}/preview-clip`,
  // lutUrl is the .cube display LUT a log node is graded with; the etag
  // keeps a replaced LUT from being served out of the browser cache.
  lutUrl: (lut: DisplayLut) => {
    const qs = new URLSearchParams();
    if (lut.camera) qs.set("camera", lut.camera);
    qs.set("v", lut.etag);
    return `/api/v1/luts/${encodeURIComponent(lut.profile)}?${qs}`;
  },
  streamUrl: (id: number, version?: string) =>
    `/api/v1/assets/${id}/stream${version ? `?v=${encodeURIComponent(version)}` : ""}`,

  listAuditQueue: (params: AuditQueueParams = {}) => {
    const qs = new URLSearchParams();
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.beforeId) qs.set("beforeId", String(params.beforeId));
    if (params.offset) qs.set("offset", String(params.offset));
    if (params.tier) qs.set("tier", String(params.tier));
    if (params.resolver) qs.set("resolver", params.resolver);
    if (params.relationshipType) qs.set("relationshipType", params.relationshipType);
    if (params.minConfidence) qs.set("minConfidence", String(params.minConfidence));
    if (params.reviewSource) qs.set("reviewSource", params.reviewSource);
    if (params.sort) qs.set("sort", params.sort);
    return request<AuditQueueResponse>(`/api/v1/edges/audit?${qs}`);
  },
  confirmEdge: (id: number) => request<{ ok: boolean }>(`/api/v1/edges/${id}/confirm`, { method: "POST" }),
  rejectEdge: (id: number) => request<{ ok: boolean }>(`/api/v1/edges/${id}/reject`, { method: "POST" }),
  resetEdgeReview: (id: number) =>
    request<ResetEdgeReviewResponse>(`/api/v1/edges/${id}/reset-review`, { method: "POST" }),
  createEdge: (input: CreateEdgeInput) =>
    request<Edge>("/api/v1/edges", {
      method: "POST",
      body: JSON.stringify(input),
    }),

  // Location suggestions: GPS-less clips located by capture-time matching
  // against clips that carry a location. A person confirms or rejects each
  // proposal (or a batch of them).
  listLocationSuggestions: (params: LocationSuggestionListParams = {}) => {
    const qs = new URLSearchParams();
    if (params.limit !== undefined) qs.set("limit", String(params.limit));
    if (params.offset !== undefined) qs.set("offset", String(params.offset));
    if (params.sort) qs.set("sort", params.sort);
    if (params.state) qs.set("state", params.state);
    const query = qs.toString();
    return request<LocationSuggestionListResponse>(
      `/api/v1/location-suggestions${query ? `?${query}` : ""}`
    );
  },
  // The asset's own proposal awaiting review, or null.
  getAssetLocationSuggestion: (id: number) =>
    request<LocationSuggestion | null>(`/api/v1/assets/${id}/location-suggestion`),
  // moved: confirm at this point instead of the proposed one.
  confirmLocationSuggestion: (id: number, moved?: LocationSuggestionConfirmRequest) =>
    request<LocationSuggestionActionResponse>(`/api/v1/location-suggestions/${id}/confirm`, {
      method: "POST",
      ...(moved ? { body: JSON.stringify(moved) } : {}),
    }),
  rejectLocationSuggestion: (id: number) =>
    request<LocationSuggestionActionResponse>(`/api/v1/location-suggestions/${id}/reject`, {
      method: "POST",
    }),
  bulkLocationSuggestions: (body: LocationSuggestionBulkRequest) =>
    request<LocationSuggestionBulkResponse>("/api/v1/location-suggestions/bulk", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  inheritMetadata: (id: number, opts: { dryRun?: boolean } = {}) =>
    request<InheritMetadataResponse>(
      `/api/v1/assets/${id}/inherit-metadata${opts.dryRun ? "?dryRun=1" : ""}`,
      { method: "POST" },
    ),

  startScan: (input: StartScanRequest) =>
    request<{ jobId: number }>("/api/v1/scan", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  listProgress: (limit = 10) => request<{ jobs: ScanJob[] }>(`/api/v1/progress?limit=${limit}`),
  listJobs: (params: JobsQueryParams = {}) => {
    const qs = new URLSearchParams();
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    if (params.kind) qs.set("kind", params.kind);
    if (params.state) qs.set("state", params.state);
    return request<{ jobs: ScanJob[]; total: number }>(`/api/v1/jobs?${qs.toString()}`);
  },
  cancelJob: (id: number) =>
    request<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/cancel`, {
      method: "POST",
    }),
  listUploads: () => request<InFlightUploadList>("/api/v1/uploads"),
  listImports: () => request<AgentImportList>("/api/v1/imports"),
  deleteImport: ({ agentId, runId }: DeleteImportInput) =>
    request<void>(`/api/v1/imports/${encodeURIComponent(agentId)}/${encodeURIComponent(runId)}`, {
      method: "DELETE",
    }),

  getStorageHealth: () => request<StorageHealth>("/api/v1/storage-health"),
  getStorageLocationStats: (id: number) =>
    request<StorageLocationStats>(`/api/v1/storage-health/locations/${encodeURIComponent(id)}/stats`),
  deleteAgentTelemetry: (agentId: string) =>
    request<{ ok: boolean }>(`/api/v1/storage-health/agents/${encodeURIComponent(agentId)}`, {
      method: "DELETE",
    }),
  putStorageLocation: (id: number, input: PutStorageLocationRequest) =>
    request<{ ok: boolean }>(`/api/v1/storage-locations/${id}`, {
      method: "PUT",
      body: JSON.stringify(input),
    }),

  // The inbox (docs/curation.md 5.1), admin only.
  listInbox: () => request<ListInboxResponse>("/api/v1/inbox"),
  dismissInboxItem: (id: number) => request<InboxItem>(`/api/v1/inbox/${id}/dismiss`, { method: "POST" }),
  retryInboxItem: (id: number) => request<InboxItem>(`/api/v1/inbox/${id}/retry`, { method: "POST" }),

  fileInboxItem: (id: number, body: FileInboxItemRequest) =>
    request<InboxItem>(`/api/v1/inbox/${id}/file`, { method: "POST", body: JSON.stringify(body) }),

  // Publishing (docs/curation.md 7.1), admin only.
  setPublishOverrides: (body: PublishOverridesRequest) =>
    request<PublishOverridesResponse>("/api/v1/publish/overrides", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  getAssetPublish: (id: number) => request<AssetPublish>(`/api/v1/assets/${id}/publish`),
  moveToArchive: (id: number, body: MoveToArchiveRequest) =>
    request<MoveToArchiveResponse>(`/api/v1/assets/${id}/move-to-archive`, { method: "POST", body: JSON.stringify(body) }),
  getPublishStatus: () => request<PublishStatus>("/api/v1/publish/status"),
  previewPublish: (body: PublishPreviewInput) =>
    request<PublishPreview>("/api/v1/publish/preview", { method: "POST", body: JSON.stringify(body) }),
  listPublishPreviewAssets: (p: PublishPreviewAssetsParams) => {
    const qs = new URLSearchParams({ set: p.set, token: p.token, limit: String(p.limit), offset: String(p.offset) });
    if (p.photosRule) qs.set("photosRule", "true");
    return request<{ assets: Asset[]; total: number }>(`/api/v1/publish/preview/assets?${qs.toString()}`);
  },
  activatePublishing: (body: PublishActivateInput) =>
    request<PublishPreview>("/api/v1/publish/activate", { method: "POST", body: JSON.stringify(body) }),
  applyPublishRules: (body: PublishApplyRulesInput) =>
    request<PublishPreview>("/api/v1/publish/apply-rules", { method: "POST", body: JSON.stringify(body) }),
  setCollectionPublish: (id: number, body: CollectionPublishInput) =>
    request<Collection>(`/api/v1/collections/${id}/publish`, { method: "PUT", body: JSON.stringify(body) }),

  // The review list (docs/curation.md 7.4); the actions are admin only.
  listRetire: (params: ListRetireParams = {}) => {
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(params)) {
      if (value !== undefined) query.set(key, String(value));
    }
    const qs = query.toString();
    return request<ListRetireResponse>(`/api/v1/retire${qs ? `?${qs}` : ""}`);
  },
  runRetireActions: (body: RetireActionsRequest) =>
    request<RetireActionsResponse>("/api/v1/retire/actions", { method: "POST", body: JSON.stringify(body) }),

  // Companion pairing API. /qr.svg is registered directly on the mux
  // (Huma is JSON-only), so it lives outside request<T> -- the SPA
  // renders the SVG via <img src> with the browser's same-origin
  // session cookie carrying auth.
  listPairings: () => request<ListPairingsResponse>("/api/v1/companion/pairings"),
  getPairing: (id: number) => request<CompanionPairingDetail>(`/api/v1/companion/pairings/${id}`),
  createPairing: (input: CreateCompanionPairingRequest) =>
    request<CreateCompanionPairingResponse>("/api/v1/companion/pairings", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  rotatePairing: (id: number, input: RotateCompanionPairingRequest) =>
    request<RotateCompanionPairingResponse>(`/api/v1/companion/pairings/${id}/rotate`, {
      method: "POST",
      body: JSON.stringify(input),
    }),
  revokePairing: (id: number) =>
    request<RevokeCompanionPairingResponse>(`/api/v1/companion/pairings/${id}/revoke`, {
      method: "POST",
    }),
  deletePairing: (id: number) =>
    request<DeleteCompanionPairingResponse>(`/api/v1/companion/pairings/${id}`, {
      method: "DELETE",
    }),
  renamePairing: (id: number, input: RenameCompanionPairingRequest) =>
    request<RenameCompanionPairingResponse>(`/api/v1/companion/pairings/${id}/rename`, {
      method: "POST",
      body: JSON.stringify(input),
    }),
  updatePairing: (id: number, input: UpdateCompanionPairingRequest) =>
    request<UpdateCompanionPairingResponse>(`/api/v1/companion/pairings/${id}`, {
      method: "PATCH",
      body: JSON.stringify(input),
    }),
  pairingCredentials: (id: number) =>
    request<PairingCredentialsResponse>(`/api/v1/companion/pairings/${id}/credentials`),
  pairingAudit: (id: number, params: { limit?: number; offset?: number } = {}) => {
    const qs = new URLSearchParams();
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    return request<PairingAuditResponse>(`/api/v1/companion/pairings/${id}/audit?${qs}`);
  },

  pruneCache: (input: PruneRequest) =>
    request<PruneResponse>("/api/v1/prune", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  planRepath: (input: RepathPlanRequest) =>
    request<RepathPlanResponse>("/api/v1/repath/plan", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  applyRepath: (input: RepathApplyRequest) =>
    request<RepathStatus>("/api/v1/repath/apply", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  getRepathStatus: () => request<RepathStatus>("/api/v1/repath/status"),

  getSettings: () => request<SettingsResponse>("/api/v1/settings"),
  getCameras: () => request<CamerasResponse>("/api/v1/cameras"),
  previewNamingTemplate: (template: string, signal?: AbortSignal) =>
    request<NamingTemplatePreview>("/api/v1/settings/naming-template/preview", {
      method: "POST",
      body: JSON.stringify({ template }),
      signal,
    }),
  putSettings: (input: PutSettingsRequest) =>
    request<SettingsResponse>("/api/v1/settings", {
      method: "PUT",
      body: JSON.stringify(input),
    }),
  /** Dry run unless apply is true. */
  uploadRefile: (body: { apply: boolean; limit?: number }) =>
    request<UploadRefileResponse>("/api/v1/maintenance/upload-refile", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  retryFailedThumbnails: () =>
    request<RetryFailedThumbnailsResponse>("/api/v1/settings/retry-failed-thumbnails", { method: "POST" }),
  postRestart: () => request<PostRestartResponse>("/api/v1/restart", { method: "POST" }),
  postBackup: () => request<PostBackupResponse>("/api/v1/backup", { method: "POST" }),

  // Failed background-worker items (admin-only; internal/httpapi/processing.go).
  listProcessingFailures: (params: ProcessingFailuresParams = {}) => {
    const qs = new URLSearchParams();
    if (params.worker) qs.set("worker", params.worker);
    if (params.assetId) qs.set("assetId", String(params.assetId));
    if (params.limit) qs.set("limit", String(params.limit));
    if (params.offset) qs.set("offset", String(params.offset));
    const q = qs.toString();
    return request<ProcessingFailuresResponse>(`/api/v1/processing/failures${q ? `?${q}` : ""}`);
  },
  retryProcessing: (input: ProcessingRetryInput) =>
    request<ProcessingRetryResponse>("/api/v1/processing/retry", {
      method: "POST",
      body: JSON.stringify(input),
    }),

  uploadFile: (
    file: File,
    options: UploadOptions = {},
    onProgress?: (event: UploadProgressEvent) => void,
    signal?: AbortSignal
  ): Promise<WebUploadResponse> => {
    if (signal?.aborted) {
      return Promise.reject(new DOMException("Upload aborted", "AbortError"));
    }

    return new Promise((resolve, reject) => {
      const path = "/api/v1/upload";
      const xhr = new XMLHttpRequest();
      xhr.open("POST", path);

      const onAbort = () => {
        cleanup();
        xhr.abort();
        reject(new DOMException("Upload aborted", "AbortError"));
      };

      const cleanup = () => {
        if (signal) {
          signal.removeEventListener("abort", onAbort);
        }
      };

      if (signal) {
        signal.addEventListener("abort", onAbort, { once: true });
      }

      if (onProgress && xhr.upload) {
        xhr.upload.onprogress = (e) => {
          if (e.lengthComputable) {
            const percent = Math.round((e.loaded / e.total) * 100);
            onProgress({ loaded: e.loaded, total: e.total, percent });
          }
        };
      }

      xhr.onload = () => {
        cleanup();
        if (xhr.status >= 200 && xhr.status < 300) {
          try {
            const data = JSON.parse(xhr.responseText) as WebUploadResponse;
            const dedupHeader = xhr.getResponseHeader("X-Dedup") || xhr.getResponseHeader("x-dedup");
            data.isDedup = dedupHeader?.toLowerCase() === "true" || data.status === "DEDUPLICATED";
            resolve(data);
          } catch {
            reject(new ApiError(xhr.status, "Invalid JSON response"));
          }
        } else {
          let detail = xhr.statusText;
          try {
            const errBody = JSON.parse(xhr.responseText) as { error?: string; detail?: string };
            detail = errBody.error || errBody.detail || detail;
          } catch {
            // non-json response
          }
          if (xhr.status === 401 || xhr.status === 403) {
            window.dispatchEvent(
              new CustomEvent<ApiAuthErrorDetail>(API_AUTH_ERROR_EVENT, {
                detail: { status: xhr.status, message: detail, path },
              })
            );
          }
          reject(new ApiError(xhr.status, detail));
        }
      };

      xhr.onerror = () => {
        cleanup();
        reject(new ApiError(xhr.status || 0, "Network error during upload"));
      };

      const formData = new FormData();
      if (options.storageLocationId) {
        formData.append("storageLocationId", String(options.storageLocationId));
      }
      if (options.relativePath) {
        formData.append("relativePath", options.relativePath);
      }
      if (options.applyNamingTemplate !== undefined) {
        formData.append("applyNamingTemplate", String(options.applyNamingTemplate));
      }
      if (options.overrideCameraModel) {
        formData.append("overrideCameraModel", options.overrideCameraModel);
      }
      if (options.overrideCapturedAt) {
        formData.append("overrideCapturedAt", String(options.overrideCapturedAt));
      }
      formData.append("file", file, file.name);

      xhr.send(formData);
    });
  },

  checkContent: (fastHash: string | undefined, fullHash: string) => {
    const qs = new URLSearchParams();
    if (fastHash) qs.set("fastHash", fastHash);
    qs.set("fullHash", fullHash);
    return request<CheckContentResult>(`/api/v1/agent/check-content?${qs.toString()}`);
  },

  getSourceStatus: (sourcePathHash: string) => {
    const qs = new URLSearchParams();
    qs.set("sourcePathHash", sourcePathHash);
    return request<SourceStatusResult>(`/api/v1/agent/source-status?${qs.toString()}`);
  },
};
