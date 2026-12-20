import type { Map as MapLibreMap } from "maplibre-gl";

export const BUILDINGS_LAYER = "bdam-buildings-3d";

// Adds extruded buildings, unless the style already has some or has no
// building layer to extrude. Call once the style has loaded. It reads the
// height from OpenMapTiles' `render_height`/`render_min_height` and, for Mapbox
// Streets v8, from `height`/`min_height`. (Mapbox Standard draws its own
// buildings, so it has no building layer here and is left alone.)
export function addExtrudedBuildings(m: MapLibreMap): void {
  const layers = m.getStyle()?.layers ?? [];
  if (layers.some((l) => l.type === "fill-extrusion")) return;
  const building = layers.find((l) => "source-layer" in l && l["source-layer"] === "building");
  if (!building || !("source" in building) || typeof building.source !== "string") return;
  const firstSymbol = layers.find((l) => l.type === "symbol")?.id;
  m.addLayer(
    {
      id: BUILDINGS_LAYER,
      type: "fill-extrusion",
      source: building.source,
      "source-layer": "building",
      minzoom: 14,
      paint: {
        "fill-extrusion-color": "#b8b8b8",
        "fill-extrusion-height": ["coalesce", ["get", "render_height"], ["get", "height"], 0],
        "fill-extrusion-base": ["coalesce", ["get", "render_min_height"], ["get", "min_height"], 0],
        "fill-extrusion-opacity": 0.7,
      },
    },
    firstSymbol,
  );
}
