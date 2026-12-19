import type { AssetTrackGeoJSON } from "../api/types";

type FC = GeoJSON.FeatureCollection;

// The track as a line collection plus its start and end points, the sources
// the vector maps draw (a start marker is light, an end marker orange).
export function trackToGeoJSON(track: AssetTrackGeoJSON | undefined): { line: FC; ends: FC } {
  const line: FC = { type: "FeatureCollection", features: [] };
  const ends: FC = { type: "FeatureCollection", features: [] };
  for (const { geometry } of track?.features ?? []) {
    const end = (coordinates: number[], start: boolean): GeoJSON.Feature => ({
      type: "Feature",
      geometry: { type: "Point", coordinates },
      properties: { start },
    });
    if (geometry.type === "LineString") {
      line.features.push({ type: "Feature", geometry, properties: {} });
      const first = geometry.coordinates[0];
      const last = geometry.coordinates.at(-1);
      if (first) ends.features.push(end(first, true));
      if (last && last !== first) ends.features.push(end(last, false));
    } else {
      ends.features.push(end(geometry.coordinates, true));
    }
  }
  return { line, ends };
}
