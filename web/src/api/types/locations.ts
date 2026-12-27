import type { AssetQueryParams } from "./asset-query";

// GET /api/v1/locations/points accepts the asset list's filters (including
// collection) without paging, sort, stacking or grouping.
export type LocationPointFilters = Omit<
  AssetQueryParams,
  "limit" | "offset" | "sort" | "stack" | "groupBy" | "tzOffsetMin" | "collectionPreview" | "personId"
>;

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
  // A confirmed suggestion's point, or a lineage copy of one: estimated from the
  // clips shot nearby in time, not measured or placed by hand.
  estimated: boolean;
  estimatedFromNodeIds?: number[];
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
