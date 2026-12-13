import type { AssetQueryParams } from "../api/types";

// assetFilterQuery encodes the asset list's filters (the server's
// ListAssetsInput) as query params. The asset list sends these plus paging;
// the metadata export sends exactly the same params without paging, so the
// two can never drift apart.
export function assetFilterQuery(params: AssetQueryParams): URLSearchParams {
  const qs = new URLSearchParams();
  if (params.collection) qs.set("collection", String(params.collection));
  if (params.cameraMake) qs.set("cameraMake", params.cameraMake);
  if (params.cameraModel) qs.set("cameraModel", params.cameraModel);
  if (params.mediaType) qs.set("mediaType", params.mediaType);
  if (params.minDuration !== undefined) qs.set("minDuration", String(params.minDuration));
  if (params.maxDuration !== undefined) qs.set("maxDuration", String(params.maxDuration));
  if (params.graphStatus) qs.set("graphStatus", params.graphStatus);
  if (params.storageLocationId) qs.set("storageLocationId", String(params.storageLocationId));
  if (params.lifecycleState) qs.set("lifecycleState", params.lifecycleState);
  if (params.unlinkedOnly) qs.set("unlinkedOnly", "true");
  if (params.includeCompanions) qs.set("includeCompanions", "true");
  if (params.stack === false) qs.set("stack", "false");
  if (params.uploadedByUserId) qs.set("uploadedByUserId", String(params.uploadedByUserId));
  if (params.q?.trim()) qs.set("q", params.q.trim());
  if (params.tag?.trim()) qs.set("tag", params.tag.trim());
  if (params.person?.trim()) qs.set("person", params.person.trim());
  if (params.location?.trim()) qs.set("location", params.location.trim());
  if (params.capturedFrom) qs.set("capturedFrom", params.capturedFrom);
  if (params.capturedTo) qs.set("capturedTo", params.capturedTo);
  if (params.minRating) qs.set("minRating", String(params.minRating));
  if (params.label?.trim()) qs.set("label", params.label.trim());
  if (params.undescribed) qs.set("undescribed", "true");
  if (params.hasMetadataConflicts) qs.set("hasMetadataConflicts", "true");
  if (params.minQuality) qs.set("minQuality", String(params.minQuality));
  if (params.minAltitude !== undefined && Number.isFinite(params.minAltitude)) {
    qs.set("minAltitude", String(params.minAltitude));
  }
  if (params.maxAltitude !== undefined && Number.isFinite(params.maxAltitude)) {
    qs.set("maxAltitude", String(params.maxAltitude));
  }
  if (params.hdr) qs.set("hdr", params.hdr);
  if (params.fps?.trim()) qs.set("fps", params.fps.trim());
  if (params.smart?.trim()) qs.set("smart", params.smart.trim());
  // With smart the server defaults to relevance, so an explicit "newest"
  // must be sent; without it "newest" is the default and stays implicit.
  if (params.sort && (params.sort !== "newest" || params.smart?.trim())) qs.set("sort", params.sort);
  return qs;
}
