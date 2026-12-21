import type { AssetGroupBy } from "./asset-query";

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

// name/watch/sweep/sweepIntervalSecs/cacheTtlHours/enabled/writeSidecars are
// the seven safe fields a storageLocation.<rootPath>.* override can set (see
// internal/settings/storagelocation.go's storageLocationFields). rootPath,
// tier, and readOnly stay config-only.
export type StorageLocationSafeField = "name" | "watch" | "sweep" | "sweepIntervalSecs" | "cacheTtlHours" | "enabled" | "writeSidecars";

export interface PutStorageLocationRequest {
  set?: Partial<Record<StorageLocationSafeField, unknown>>;
  unset?: StorageLocationSafeField[];
}
