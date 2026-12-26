// Mirrors internal/httpapi/routes_publish.go, routes_publish_status.go and
// routes_publish_rules.go.

import type { BulkAssetError, BulkAssetFilter } from "./asset-query";

import type { CollectionQuery } from "./collections";

export type PublishAction = "publish" | "unpublish" | "pin" | "unpin" | "clear";

export interface PublishOverridesRequest {
  ids?: number[];
  filter?: BulkAssetFilter;
  afterId?: number;
  action: PublishAction;
}

export interface PublishOverridesResponse {
  total: number;
  succeeded: number;
  failed: number;
  errors: BulkAssetError[];
  cleared: number[];
  hasMore: boolean;
  nextAfterId?: number;
}

export type PublishState = "published" | "not_published";

export type PublishReason =
  | "manual_publish"
  | "manual_unpublish"
  | "device_deleted"
  | "original_unpublished"
  | "rejected"
  | "original_published"
  | "rule"
  // An automatic export kept from before publishing was turned on.
  | "adopted"
  | "not_selected"
  | "replaced_by_edit"
  | "older_edit_version"
  | "in_review"
  | "raw"
  | "not_active"
  | "companion"
  | "published_copy"
  // A rule that could change the decision cannot run; state is what is published.
  | "rule_error"
  | "awaiting_export";

export interface PublishRule {
  id: number;
  name: string;
}

export interface AssetPublish {
  nodeId: number;
  state: PublishState;
  // The file has develop settings or catalog edits and no export.
  awaitingExport: boolean;
  // They changed after its newest export.
  outdated: boolean;
  reason: PublishReason;
  rules: PublishRule[];
  // This file's own manual choice, "" for none.
  choice: "" | "publish" | "unpublish";
  pinned: boolean;
  detail?: string;
  // "available" for a file in exports that publishing does not manage,
  // "pending" while one moved to the archive waits to be removed.
  move?: "available" | "pending";
  // Why an earlier move left the file in exports.
  moveNote?: string;
  // An available move may file it as a final (a video).
  moveFinal?: boolean;
}

export type PublishedCopyState = "PENDING" | "PUBLISHED" | "REMOVING" | "REMOVED" | "CONFLICT" | "FAILED";

export interface PublishProblem {
  nodeId: number;
  path: string;
  state: PublishedCopyState;
  error: string;
}

export interface PublishStatus {
  enabled: boolean;
  counts: {
    pending: number;
    published: number;
    removing: number;
    removed: number;
    conflict: number;
    failed: number;
  };
  pendingWork: number;
  problems: PublishProblem[];
}

// The body of POST /api/v1/publish/preview: exactly one of collectionId,
// activate or applyRules. An omitted rule field is left as it is.
export interface PublishPreviewInput {
  collectionId?: number;
  activate?: { photosRule?: boolean };
  applyRules?: boolean;
  enabled?: boolean;
  query?: CollectionQuery;
  add?: number[];
  remove?: number[];
}

export interface PublishPreview {
  toPublish: number;
  toUnpublish: number;
  byReason: Partial<Record<PublishReason, number>>;
  token: string;
  // Only on an activation preview.
  activation?: {
    // Files a reject hides.
    rejected: number;
    adopted: number;
    photosRuleOffered: boolean;
  };
}

// The three counts of an activation preview, as lists.
export type PublishPreviewSet = "published" | "removed" | "rejected";

export interface PublishPreviewAssetsParams {
  set: PublishPreviewSet;
  token: string;
  photosRule: boolean;
  limit: number;
  offset: number;
}

export interface PublishActivateInput {
  photosRule?: boolean;
  token: string;
}

export interface PublishApplyRulesInput {
  token: string;
}

export interface CollectionPublishInput {
  enabled: boolean;
  token: string;
}

// POST /api/v1/assets/{id}/move-to-archive (routes_move.go).
export type MoveToArchiveRequest = { as: "final" } | { as: "edit"; originalId: number };

export interface MoveToArchiveResponse {
  nodeId: number;
}
