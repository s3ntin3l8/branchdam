import type { AssetMediaType, AssetOrientation, VideoColorProfile, VideoHDR } from "./asset-query";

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
  // that have no export (no FINAL_EXPORT or DERIVED_FROM child that is not rejected; a CAMERA_PAIR camera JPEG is not an export).
  editedNotExported?: boolean;
  minAltitude?: string;
  maxAltitude?: string;
  hdr?: VideoHDR;
  colorProfile?: VideoColorProfile;
  orientation?: AssetOrientation;
  fps?: string;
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
