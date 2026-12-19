import { useCallback, useMemo, useState } from "react";
import { useConfig } from "./queries";
import { webglAvailable } from "../lib/webgl";

/**
 * The style URL the maps should draw with MapLibre, or undefined for Leaflet:
 * only when `map.renderer` is `vector`, a style is configured and WebGL works.
 * `vectorTerrainUrl` is the raster-DEM template for the "3D" toggle (empty: no terrain).
 * `vectorThreeD` is `map.threeD`: false hides the "3D" button on every vector map.
 * Every map component takes this as `vectorStyleUrl` and falls back to Leaflet
 * the same way (see useVectorChoice).
 */
export function useMapRenderer(): { vectorStyleUrl?: string; vectorTerrainUrl?: string; vectorThreeD: boolean } {
  const { data: config } = useConfig();
  const map = config?.map;
  const styleUrl = map?.renderer === "vector" && map.styleUrl ? map.styleUrl : undefined;
  const ok = useMemo(() => !!styleUrl && webglAvailable(), [styleUrl]);
  return {
    vectorStyleUrl: ok ? styleUrl : undefined,
    vectorTerrainUrl: ok && map?.terrainUrl ? map.terrainUrl : undefined,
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
