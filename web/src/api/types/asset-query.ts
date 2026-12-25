import type { AssetPickValue } from "./tags";
import type { Asset } from "./assets";

export type AssetMediaType = "photo" | "video" | "audio" | "timelapse" | "panorama";
export type AssetPick = "pick" | "reject";

// Where an asset's file came from (node_origins.kind).
export type AssetOrigin = "mobile" | "agent" | "browser" | "scan" | "inbox";

// The publish state the list filters by (v_publish_state).
export type AssetPublished = "yes" | "no" | "pending" | "conflict";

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
  cameraMake?: string | string[];
  cameraModel?: string | string[];
  mediaType?: AssetMediaType | AssetMediaType[];
  // Inclusive duration bounds in whole seconds.
  minDuration?: number;
  maxDuration?: number;
  graphStatus?: Asset["graphStatus"] | Asset["graphStatus"][];
  storageLocationId?: number | number[];
  lifecycleState?: Asset["lifecycleState"] | Asset["lifecycleState"][];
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
  location?: string | string[];
  person?: string | string[];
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
  label?: string | string[];
  // undescribed keeps assets with no description from any source.
  undescribed?: boolean;
  hasMetadataConflicts?: boolean;
  // editedNotExported keeps live assets a desktop photo catalog marks as edited
  // that have no export (no FINAL_EXPORT or DERIVED_FROM child that is not rejected; a CAMERA_PAIR camera JPEG is not an export).
  editedNotExported?: boolean;
  // final keeps finished films (docs/curation.md 5.4).
  final?: boolean;
  // editOutdated keeps assets whose export is older than their latest edit settings.
  editOutdated?: boolean;
  // pick keeps assets whose effective pick field (user > catalog > assistant >
  // embedded) matches any value.
  pick?: AssetPick | AssetPick[];
  // origin keeps assets whose file came from any of these kinds of source;
  // device keeps assets created by any of these paired devices (agent ids).
  origin?: AssetOrigin | AssetOrigin[];
  device?: string | string[];
  // published keeps assets whose publish state is any of these.
  published?: AssetPublished | AssetPublished[];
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
  hdr?: VideoHDR | VideoHDR[];
  colorProfile?: VideoColorProfile | VideoColorProfile[];
  orientation?: AssetOrientation;
  fps?: string | string[];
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

export interface BulkLocationOp {
  lat: number;
  lon: number;
}

export interface BulkOperations {
  addTags?: string[];
  removeTags?: string[];
  // "" clears the user value; "none" stores "neither pick nor reject".
  pick?: AssetPickValue | "";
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

// VideoHDR is the ffprobe:hdr classification the asset list filters by.
export type VideoHDR = "pq" | "hlg" | "none";

// VideoColorProfile is the internal:color_profile filter the asset list accepts.
export type VideoColorProfile = "log" | "hlg" | "normal";

// AssetOrientation is the displayed-orientation filter the asset list accepts.
export type AssetOrientation = "landscape" | "portrait" | "square";

export interface FacetOption {
  value: string;
  label: string;
  count: number;
}

// AssetFacets is GET /api/v1/assets/facets: legacy global option lists,
// whether any live asset records an altitude (the Altitude filter is only
// offered when one does), and filter-aware facet counts.
export interface AssetFacets {
  cameraMakes: string[];
  cameraModels: string[];
  hasAltitude: boolean;
  cameraMake: FacetOption[];
  cameraModel: FacetOption[];
  person: FacetOption[];
  location: FacetOption[];
  label: FacetOption[];
  rating: FacetOption[];
  flag: FacetOption[];
  origin: FacetOption[];
  device: FacetOption[];
  fps: FacetOption[];
  hdr: FacetOption[];
  colorProfile: FacetOption[];
  storageLocation: FacetOption[];
  lifecycleState: FacetOption[];
  graphStatus: FacetOption[];
  mediaType: FacetOption[];
}
