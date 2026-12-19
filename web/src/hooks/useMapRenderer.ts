import { useCallback, useMemo, useState } from "react";
import { useConfig } from "./queries";
import type { MapConfig } from "../api/types";
import { MAPBOX_TERRAIN_DEM, setMapboxToken } from "../lib/mapbox";
import { webglAvailable } from "../lib/webgl";

/**
 * The vector style and terrain source a map config asks for, or an empty
 * object for Leaflet. `mapbox` needs a token: without one it is Leaflet too.
 * It also hands the token to the Mapbox loader (see mapEngine), before any
 * map is created.
 */
export function vectorChoice(map: MapConfig | undefined): { styleUrl?: string; terrainUrl?: string } {
  if (map?.renderer === "mapbox") {
    setMapboxToken(map.mapboxToken);
    if (!map.mapboxToken || !map.mapboxStyleUrl) return {};
    return { styleUrl: map.mapboxStyleUrl, terrainUrl: MAPBOX_TERRAIN_DEM };
  }
  if (map?.renderer === "vector" && map.styleUrl) return { styleUrl: map.styleUrl, terrainUrl: map.terrainUrl || undefined };
  return {};
}

/**
 * The style URL the maps should draw with MapLibre (or Mapbox GL, for a
 * mapbox:// style), or undefined for Leaflet: only when `map.renderer` is
 * `vector` (or `mapbox` with a token), a style is configured and WebGL works.
 * `vectorTerrainUrl` is the raster-DEM template for the "3D" toggle (empty: no terrain;
 * Mapbox's own DEM source with a mapbox:// style).
 * `vectorThreeD` is `map.threeD`: false hides the "3D" button on every vector map.
 * Every map component takes this as `vectorStyleUrl` and falls back to Leaflet
 * the same way (see useVectorChoice).
 */
export function useMapRenderer(): { vectorStyleUrl?: string; vectorTerrainUrl?: string; vectorThreeD: boolean } {
  const { data: config } = useConfig();
  const map = config?.map;
  const { styleUrl, terrainUrl } = vectorChoice(map);
  const ok = useMemo(() => !!styleUrl && webglAvailable(), [styleUrl]);
  return {
    vectorStyleUrl: ok ? styleUrl : undefined,
    vectorTerrainUrl: ok ? terrainUrl : undefined,
    // `map.threeD` off: no "3D" button, no tilt, no terrain on any vector map.
    vectorThreeD: map?.threeD !== false,
  };
}

/**
 * Whether a map component draws with MapLibre: it got a style, WebGL works and
 * the vector map has not failed to come up. `onUnavailable` is what the vector
 * canvas calls when WebGL, the chunk or the style fails; the component then
 * shows its Leaflet map.
 */
export function useVectorChoice(vectorStyleUrl?: string): { useVector: boolean; onUnavailable: () => void } {
  const [failed, setFailed] = useState(false);
  const onUnavailable = useCallback(() => setFailed(true), []);
  const webgl = useMemo(() => !!vectorStyleUrl && webglAvailable(), [vectorStyleUrl]);
  return { useVector: !!vectorStyleUrl && !failed && webgl, onUnavailable };
}
