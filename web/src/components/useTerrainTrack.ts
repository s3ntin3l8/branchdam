import { useEffect, useRef } from "react";
import type { Map as MapLibreMap } from "maplibre-gl";
import type { TrackPoint } from "../api/types";
import { buildTrack3D } from "../lib/track3d";
import { createTrack3DLayer, TRACK_3D_LAYER, type Track3DLayer } from "../lib/track3dLayer";
import { heightAtTime, takeoffPoint, trackHeights } from "../lib/trackHeight";
import { interpolateTrackPoint } from "../lib/trackPlayback";

const FLAT_LAYERS = ["bdam-track-line", "bdam-playback-position"];

function setFlatLayersVisible(m: MapLibreMap, visible: boolean) {
  for (const id of FLAT_LAYERS) {
    if (m.getLayer(id)) m.setLayoutProperty(id, "visibility", visible ? "visible" : "none");
  }
}

function moveMarker(layer: Track3DLayer, heights: number[] | null, pts: TrackPoint[], tMs?: number) {
  const at = tMs == null || !heights ? null : interpolateTrackPoint(pts, tMs);
  const h = at && heights && tMs != null ? heightAtTime(pts, heights, tMs) : null;
  layer.setMarker(at && h != null ? { lon: at.lon, lat: at.lat, heightM: h } : null);
}

/**
 * While 3D terrain is on, draws the flight path as a 3D line at its real
 * height (take-off ground elevation plus `altRel`; `altAbs` only when the
 * track has no `altRel`), with a faint curtain and a ground shadow, and moves
 * the playback marker at the same height. With terrain off, or when no height
 * is known, the flat on-the-ground layers are drawn as before.
 */
export function useTerrainTrack(
  mapRef: React.RefObject<MapLibreMap | null>,
  ready: boolean,
  terrainOn: boolean,
  points: TrackPoint[],
  currentTimeMs?: number,
) {
  const layerRef = useRef<Track3DLayer | null>(null);
  const heightsRef = useRef<number[] | null>(null);
  const timeRef = useRef(currentTimeMs);
  useEffect(() => {
    timeRef.current = currentTimeMs;
  });

  // (Re)build the 3D path once the terrain can tell the take-off elevation.
  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    const remove = () => {
      try {
        if (layerRef.current && m.getLayer(TRACK_3D_LAYER)) m.removeLayer(TRACK_3D_LAYER);
        setFlatLayersVisible(m, true);
      } catch {
        // The map is already gone (it unmounts before this cleanup runs).
      }
      layerRef.current = null;
      heightsRef.current = null;
      try {
        delete m.getContainer().dataset.track3d;
      } catch {
        // The map is already gone.
      }
    };
    if (!terrainOn || points.length < 2) {
      remove();
      return;
    }

    const elevationAt = (lon: number, lat: number): number | null => {
      const e = m.queryTerrainElevation([lon, lat]);
      return typeof e === "number" && Number.isFinite(e) ? e : null;
    };
    const build = (): boolean => {
      const takeoff = takeoffPoint(points);
      const base = takeoff ? elevationAt(takeoff.lon, takeoff.lat) : null;
      const heights = trackHeights(points, base);
      if (!heights) return false;
      const geometry = buildTrack3D(points, heights, (lon, lat) => elevationAt(lon, lat) ?? base ?? 0);
      if (!geometry) return false;
      if (!layerRef.current) {
        // For the visual capture: set only by a frame that drew the path, not by building it.
        layerRef.current = createTrack3DLayer(() => {
          m.getContainer().dataset.track3d = "true";
        });
        m.addLayer(layerRef.current);
      }
      heightsRef.current = heights;
      // The new path is not drawn yet; the map is not done until it is (lib/mapDrawnSignal).
      delete m.getContainer().dataset.track3d;
      m.getContainer().dataset.mapDrawn = "false";
      layerRef.current.setTrack(geometry);
      moveMarker(layerRef.current, heights, points, timeRef.current);
      setFlatLayersVisible(m, false);
      return true;
    };

    // The terrain's tiles load asynchronously; try again on every idle until
    // the elevation is known, then once more when the ground under the path
    // has finished loading so the curtain reaches it.
    let settled = 0;
    const attempt = () => {
      if (build() && ++settled >= 2) m.off("idle", attempt);
    };
    // queryTerrainElevation answers 0 while the DEM is not loaded, so wait for the map to be idle first.
    if (m.loaded()) attempt();
    if (settled < 2) m.on("idle", attempt);
    return () => {
      try {
        m.off("idle", attempt);
      } catch {
        // The map is already gone.
      }
      remove();
    };
  }, [ready, terrainOn, points, mapRef]);

  // The playback marker follows the track's height.
  useEffect(() => {
    if (layerRef.current) moveMarker(layerRef.current, heightsRef.current, points, currentTimeMs);
  }, [currentTimeMs, points]);
}
