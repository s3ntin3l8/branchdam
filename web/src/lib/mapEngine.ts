import type { Map as MapLibreMap, MapOptions } from "maplibre-gl";
// Vite bundles the MapLibre worker (with the shared code it imports) into the
// build and gives its URL; maplibre-gl's default URL is a sibling file Vite
// never emits.
import workerUrl from "maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url";
import { getMapboxToken, isMapboxStyle } from "./mapbox";

/**
 * The vector maps' library, typed as MapLibre: Mapbox GL v3 has the same map
 * API for everything these maps use (sources, layers, markers, terrain,
 * easeTo, fitBounds), so one set of components drives both. Everything that
 * differs lives in this file, in vectorTerrain (the DEM source) and in
 * track3dLayer (the custom layer's camera matrix).
 */
export type MapLibreModule = typeof import("maplibre-gl");

/**
 * Loads the library a style needs, as its own chunk: Mapbox GL for a mapbox://
 * style, MapLibre otherwise. Neither chunk is loaded for the other renderer.
 */
export async function loadMapLib(styleUrl: string): Promise<MapLibreModule> {
  if (isMapboxStyle(styleUrl)) {
    const [mod] = await Promise.all([import("mapbox-gl"), import("mapbox-gl/dist/mapbox-gl.css")]);
    const mapboxgl = (mod as { default?: unknown }).default ?? mod;
    (mapboxgl as { accessToken: string }).accessToken = getMapboxToken();
    return mapboxgl as unknown as MapLibreModule;
  }
  const [maplibre] = await Promise.all([import("maplibre-gl"), import("maplibre-gl/dist/maplibre-gl.css")]);
  maplibre.setWorkerUrl(workerUrl);
  return maplibre;
}

/** Creates the map; a Mapbox map also gets the access token (its logo and attribution control stay on). */
export function createMap(lib: MapLibreModule, styleUrl: string, options: Omit<MapOptions, "style">): MapLibreMap {
  const opts: Record<string, unknown> = { ...options, style: styleUrl };
  if (isMapboxStyle(styleUrl)) opts.accessToken = getMapboxToken();
  return new lib.Map(opts as unknown as MapOptions);
}

/** The font stack of our cluster labels: Mapbox serves its own fonts, OpenFreeMap serves Noto Sans. */
export function labelFont(styleUrl: string): string[] {
  return isMapboxStyle(styleUrl) ? ["DIN Pro Medium", "Arial Unicode MS Regular"] : ["Noto Sans Regular"];
}
