// Mirrors internal/httpapi/routes_publish.go.

import type { BulkAssetError, BulkAssetFilter } from "./asset-query";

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
  | "original_unpublished"
  | "rejected"
  | "original_published"
  | "rule"
  | "not_selected"
  | "replaced_by_edit"
  | "raw"
  | "not_active"
  | "companion"
  | "published_copy";

export interface PublishRule {
  id: number;
  name: string;
}

export interface AssetPublish {
  nodeId: number;
  state: PublishState;
  reason: PublishReason;
  rules: PublishRule[];
}
