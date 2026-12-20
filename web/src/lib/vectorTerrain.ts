import type { Map as MapLibreMap } from "maplibre-gl";
import { MAPBOX_TERRAIN_DEM } from "./mapbox";

export const TERRAIN_SOURCE = "bdam-terrain-dem";
// MapLibre advises a separate source for the hillshade, so terrain and shading each get their own tiles.
export const HILLSHADE_SOURCE = "bdam-hillshade-dem";
export const HILLSHADE_LAYER = "bdam-hillshade";

/**
 * Turns 3D terrain on or off. On: a raster-DEM source (Terrarium encoding)
 * from `terrainUrl`, terrain at true scale and hillshading under the labels and
 * our own layers. Off: the map goes flat and the DEM source is removed, so no
 * elevation tile is requested. A DEM tile that fails to load leaves the map
 * flat; MapLibre reports it as a non-fatal error the callers already ignore.
 * With `MAPBOX_TERRAIN_DEM` the source is Mapbox's raster-dem (its own
 * encoding, 512 px tiles) and there is no extra hillshade: Mapbox styles shade
 * their terrain themselves.
 */
export function setTerrainEnabled(m: MapLibreMap, terrainUrl: string | undefined, on: boolean): void {
  if (!on || !terrainUrl) {
    m.setTerrain(null);
    if (m.getLayer(HILLSHADE_LAYER)) m.removeLayer(HILLSHADE_LAYER);
    for (const id of [TERRAIN_SOURCE, HILLSHADE_SOURCE]) if (m.getSource(id)) m.removeSource(id);
    return;
  }
  if (terrainUrl === MAPBOX_TERRAIN_DEM) {
    if (!m.getSource(TERRAIN_SOURCE)) {
      m.addSource(TERRAIN_SOURCE, { type: "raster-dem", url: MAPBOX_TERRAIN_DEM, tileSize: 512, maxzoom: 14 });
    }
    m.setTerrain({ source: TERRAIN_SOURCE, exaggeration: 1 });
    return;
  }
  for (const id of [TERRAIN_SOURCE, HILLSHADE_SOURCE]) {
    if (m.getSource(id)) continue;
    m.addSource(id, { type: "raster-dem", tiles: [terrainUrl], encoding: "terrarium", tileSize: 256, maxzoom: 15 });
  }
  if (!m.getLayer(HILLSHADE_LAYER)) {
    const layers = m.getStyle()?.layers ?? [];
    const before = layers.find((l) => l.type === "symbol" || l.id.startsWith("bdam-"))?.id;
    m.addLayer(
      {
        id: HILLSHADE_LAYER,
        type: "hillshade",
        source: HILLSHADE_SOURCE,
        paint: { "hillshade-exaggeration": 0.5 },
      },
      before,
    );
  }
  m.setTerrain({ source: TERRAIN_SOURCE, exaggeration: 1 });
}
