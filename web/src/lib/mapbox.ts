// What the main bundle needs to know about Mapbox, without loading the library
// (that is mapEngine's lazy chunk).

/** A Mapbox style is `mapbox://styles/USER/ID`; it needs Mapbox GL and an access token. */
export function isMapboxStyle(styleUrl: string): boolean {
  return styleUrl.startsWith("mapbox://");
}

/** Mapbox's own terrain DEM: with a mapbox:// style the "terrain URL" is this source URL instead of a Terrarium template. */
export const MAPBOX_TERRAIN_DEM = "mapbox://mapbox.mapbox-terrain-dem-v1";

// The public Mapbox token is global state, like mapboxgl.accessToken itself:
// useMapRenderer (and the Map page) sets it from `map.mapboxToken` before a
// map is created.
let mapboxToken = "";
export function setMapboxToken(token: string | undefined): void {
  mapboxToken = token ?? "";
}
export function getMapboxToken(): string {
  return mapboxToken;
}

export const MAPBOX_DEFAULT_STYLE = "mapbox://styles/mapbox/standard";

/** The style dropdown's presets; any other mapbox://styles/USER/ID is "Custom". */
export const MAPBOX_STYLE_PRESETS: Array<{ url: string; label: string; tag?: string }> = [
  { url: MAPBOX_DEFAULT_STYLE, label: "Standard", tag: "3D" },
  { url: "mapbox://styles/mapbox/streets-v12", label: "Streets" },
  { url: "mapbox://styles/mapbox/outdoors-v12", label: "Outdoors", tag: "Terrain" },
  { url: "mapbox://styles/mapbox/light-v11", label: "Light", tag: "Minimal" },
  { url: "mapbox://styles/mapbox/dark-v11", label: "Dark", tag: "Minimal" },
  { url: "mapbox://styles/mapbox/satellite-streets-v12", label: "Satellite Streets" },
];
