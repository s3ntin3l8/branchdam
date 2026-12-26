import { useEffect, useRef } from "react";
import type { GeoJSONSource, Map as MapLibreMap, MapMouseEvent } from "maplibre-gl";
import type { AssetTrackGeoJSON, TrackPoint } from "../api/types";
import { interpolateTrackPoint, type PixelPoint } from "../lib/trackPlayback";
import { trackToGeoJSON } from "../lib/vectorTrack";
import { signalRendered } from "../lib/mapDrawnSignal";
import { useVectorMap } from "./useVectorMap";
import { useTerrainTrack } from "./useTerrainTrack";
import VectorTiltButton from "./VectorTiltButton";

export interface VectorTrackPointer {
  lat: number;
  lon: number;
  toPixel: (lat: number, lon: number) => PixelPoint;
}

export interface VectorTrackCanvasProps {
  styleUrl: string;
  terrainUrl?: string;
  /** `map.threeD`: false hides the "3D" button and keeps the map flat. Default true. */
  threeD?: boolean;
  track?: AssetTrackGeoJSON;
  points: TrackPoint[];
  currentTimeMs?: number;
  interactive: boolean;
  label: string;
  onHover: (p: VectorTrackPointer) => void;
  onClick: (p: VectorTrackPointer) => void;
  onUnavailable: () => void;
}

const TRACK_SOURCE = "bdam-track";
const ENDS_SOURCE = "bdam-track-ends";
const PLAYBACK_SOURCE = "bdam-playback";
const EMPTY: GeoJSON.FeatureCollection = { type: "FeatureCollection", features: [] };

function pointerOf(m: MapLibreMap, e: MapMouseEvent): VectorTrackPointer {
  return {
    lat: e.lngLat.lat,
    lon: e.lngLat.lng,
    toPixel: (lat, lon) => m.project([lon, lat]),
  };
}

function playbackData(points: TrackPoint[], currentTimeMs?: number): GeoJSON.FeatureCollection {
  const at = currentTimeMs == null ? null : interpolateTrackPoint(points, currentTimeMs);
  if (!at) return EMPTY;
  return {
    type: "FeatureCollection",
    features: [{ type: "Feature", geometry: { type: "Point", coordinates: [at.lon, at.lat] }, properties: {} }],
  };
}

// The flight path on MapLibre: track line, start and end markers, the
// playback position and a fit to the track's bounds.
export default function VectorTrackCanvas({
  styleUrl,
  terrainUrl,
  threeD = true,
  track,
  points,
  currentTimeMs,
  interactive,
  label,
  onHover,
  onClick,
  onUnavailable,
}: VectorTrackCanvasProps) {
  // The map is created once; the pointer callbacks it holds are read through a ref.
  const latestHandlers = useRef({ onHover, onClick });
  useEffect(() => {
    latestHandlers.current = { onHover, onClick };
  });
  const { containerRef, mapRef, ready, tilted, terrainOn, toggleTilt } = useVectorMap({
    styleUrl,
    terrainUrl,
    threeD,
    interactive,
    onUnavailable,
    onLoad: (m) => {
      m.addSource(TRACK_SOURCE, { type: "geojson", data: EMPTY });
      m.addSource(ENDS_SOURCE, { type: "geojson", data: EMPTY });
      m.addSource(PLAYBACK_SOURCE, { type: "geojson", data: EMPTY });
      m.addLayer({
        id: "bdam-track-line",
        type: "line",
        source: TRACK_SOURCE,
        layout: { "line-cap": "round", "line-join": "round" },
        paint: { "line-color": "#f97316", "line-width": 3, "line-opacity": 0.9 },
      });
      m.addLayer({
        id: "bdam-track-ends",
        type: "circle",
        source: ENDS_SOURCE,
        paint: {
          "circle-radius": 5,
          "circle-color": ["case", ["get", "start"], "#fff7ed", "#f97316"],
          "circle-stroke-color": "#9a3412",
          "circle-stroke-width": 2,
        },
      });
      m.addLayer({
        id: "bdam-playback-position",
        type: "circle",
        source: PLAYBACK_SOURCE,
        paint: {
          "circle-radius": 6,
          "circle-color": "#38bdf8",
          "circle-stroke-color": "#0c4a6e",
          "circle-stroke-width": 2,
        },
      });
      m.on("mousemove", (e) => latestHandlers.current.onHover(pointerOf(m, e)));
      m.on("click", (e) => latestHandlers.current.onClick(pointerOf(m, e)));
    },
  });

  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    const { line, ends } = trackToGeoJSON(track);
    (m.getSource(TRACK_SOURCE) as GeoJSONSource | undefined)?.setData(line);
    (m.getSource(ENDS_SOURCE) as GeoJSONSource | undefined)?.setData(ends);
    // For the visual capture: tells a map showing the flight path from one without it.
    const stopSignal =
      containerRef.current &&
      signalRendered(m, containerRef.current, "mapTrack", [["bdam-track-line"], ["bdam-track-ends"]]);
    if (track?.bbox?.length === 4) {
      const [minLon, minLat, maxLon, maxLat] = track.bbox as [number, number, number, number];
      m.resize();
      m.fitBounds(
        [
          [minLon, minLat],
          [maxLon, maxLat],
        ],
        { padding: 32, maxZoom: 16, animate: false },
      );
    }
    return () => stopSignal?.();
  }, [ready, track, mapRef, containerRef]);

  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    (m.getSource(PLAYBACK_SOURCE) as GeoJSONSource | undefined)?.setData(playbackData(points, currentTimeMs));
  }, [ready, points, currentTimeMs, mapRef]);

  useTerrainTrack(mapRef, ready, terrainOn, points, currentTimeMs);

  return (
    <>
      <div ref={containerRef} role="region" aria-label={label} className="h-full w-full" />
      {threeD && (interactive || !!terrainUrl) && <VectorTiltButton tilted={tilted} disabled={!ready} onToggle={toggleTilt} />}
    </>
  );
}
