import { lazy, Suspense, useEffect, useId, useMemo, useRef, useState, type ComponentType } from "react";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import { addTileLayer } from "../lib/mapTiles";
import type { AssetTrackGeoJSON, TrackPoint } from "../api/types";
import { useVectorChoice } from "../hooks/useMapRenderer";
import type { VectorTrackCanvasProps } from "./VectorTrackCanvas";
import { formatMediaTime } from "../lib/videoMetadata";
import {
  findNearestPointByTime,
  findNearestTrackPoint,
  interpolateTrackPoint,
  selectHeadingArrows,
  type PixelPoint,
} from "../lib/trackPlayback";

// maplibre-gl is large, so the vector canvas is a separate chunk that only the
// vector renderer loads. A chunk that fails to load degrades to Leaflet.
const VectorTrackCanvas = lazy<ComponentType<VectorTrackCanvasProps>>(() =>
  import("./VectorTrackCanvas").catch(() => ({ default: VectorCanvasLoadFailed })),
);

function VectorCanvasLoadFailed({ onUnavailable }: { onUnavailable: () => void }) {
  useEffect(() => {
    onUnavailable();
  }, [onUnavailable]);
  return null;
}

interface TrackMapProps {
  tileUrl: string;
  attribution?: string;
  /** Draws with MapLibre from this style instead of Leaflet (see useMapRenderer). `onReady` is Leaflet-only and is not called then. */
  vectorStyleUrl?: string;
  /** Raster-DEM template: with the vector map, its "3D" toggle draws terrain and the path at its height. */
  vectorTerrainUrl?: string;
  /** `map.threeD` (see useMapRenderer): false hides the "3D" button. Default true. */
  vectorThreeD?: boolean;
  track?: AssetTrackGeoJSON;
  label: string;
  className: string;
  interactive?: boolean;
  onReady?: (map: L.Map) => () => void;
  currentTimeMs?: number;
  onSeek?: (ms: number) => void;
}

const HOVER_MAX_PX = 36;

function trackLatLng([lon, lat]: number[]): L.LatLngTuple {
  return [lat, lon];
}

function addTrackEndpoint(group: L.LayerGroup, latLng: L.LatLngTuple, start: boolean) {
  L.circleMarker(latLng, {
    radius: 5,
    color: "#9a3412",
    fillColor: start ? "#fff7ed" : "#f97316",
    fillOpacity: 1,
    weight: 2,
    interactive: false,
  }).addTo(group);
}

function createHeadingArrowIcon(yawDeg: number, size: number, fill: string, stroke: string): L.DivIcon {
  const half = size / 2;
  return L.divIcon({
    className: "pointer-events-none",
    iconSize: [size, size],
    iconAnchor: [half, half],
    html: `<div aria-hidden="true" style="width:${size}px;height:${size}px;display:flex;align-items:center;justify-content:center;transform:rotate(${yawDeg}deg)"><svg width="${size - 2}" height="${size - 2}" viewBox="0 0 16 16" fill="none"><path d="M8 2L13 13L8 10L3 13L8 2Z" fill="${fill}" stroke="${stroke}" stroke-width="1.5" stroke-linejoin="round"/></svg></div>`,
  });
}

function makeToPixel(map: L.Map): ((lat: number, lon: number) => PixelPoint) | undefined {
  if (typeof map.latLngToContainerPoint !== "function") return undefined;
  return (lat, lon) => map.latLngToContainerPoint([lat, lon]);
}

export default function TrackMap({
  tileUrl,
  attribution,
  vectorStyleUrl,
  vectorTerrainUrl,
  vectorThreeD = true,
  track,
  label,
  className,
  interactive = false,
  onReady,
  currentTimeMs,
  onSeek,
}: TrackMapProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const detailsId = useId();
  const mapRef = useRef<L.Map | null>(null);
  const [activePoint, setActivePoint] = useState<TrackPoint | null>(null);
  const { useVector, onUnavailable } = useVectorChoice(vectorStyleUrl);

  const allPoints = useMemo(
    () => track?.features.flatMap((f) => f.properties.points ?? []) ?? [],
    [track],
  );
  const pointsRef = useRef<TrackPoint[]>(allPoints);
  const onSeekRef = useRef(onSeek);
  useEffect(() => {
    pointsRef.current = allPoints;
    onSeekRef.current = onSeek;
  }, [allPoints, onSeek]);

  useEffect(() => {
    if (useVector || !tileUrl || !containerRef.current) return;

    const map = L.map(containerRef.current, {
      center: [20, 0],
      zoom: 2,
      worldCopyJump: interactive,
      ...(!interactive && {
        dragging: false,
        scrollWheelZoom: false,
        doubleClickZoom: false,
        touchZoom: false,
        tapHold: false,
        boxZoom: false,
        keyboard: false,
        zoomControl: false,
      }),
    });
    addTileLayer(map, tileUrl, attribution);
    mapRef.current = map;

    const handleMouseMove = (e: L.LeafletMouseEvent) => {
      const pts = pointsRef.current;
      if (pts.length === 0) return;
      const toPixel = makeToPixel(map);
      const nearest = findNearestTrackPoint(pts, e.latlng.lat, e.latlng.lng, {
        toPixel,
        maxPx: toPixel ? HOVER_MAX_PX : undefined,
      });
      // Keep the last point while the pointer is off the path, so the readout
      // (and its "Play from here" button) stays reachable.
      if (nearest) setActivePoint(nearest);
    };

    const handleClick = (e: L.LeafletMouseEvent) => {
      const seek = onSeekRef.current;
      const pts = pointsRef.current;
      if (!seek || pts.length === 0) return;
      const toPixel = makeToPixel(map);
      const nearest = findNearestTrackPoint(pts, e.latlng.lat, e.latlng.lng, {
        toPixel,
        maxPx: toPixel ? HOVER_MAX_PX : undefined,
      });
      if (nearest) seek(nearest.tMs);
    };

    map.on?.("mousemove", handleMouseMove);
    map.on?.("click", handleClick);

    const cleanup = onReady?.(map);

    return () => {
      map.off?.("mousemove", handleMouseMove);
      map.off?.("click", handleClick);
      cleanup?.();
      map.remove();
      mapRef.current = null;
    };
  }, [useVector, tileUrl, attribution, interactive, onReady]);

  // Draw track polyline, endpoints, and zoom-aware heading arrows.
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !track?.features.length) return;

    const layer = L.layerGroup().addTo(map);
    const arrowLayer = L.layerGroup().addTo(map);

    for (const { geometry } of track.features) {
      if (geometry.type === "LineString") {
        const latLngs = geometry.coordinates.map(trackLatLng);
        L.polyline(latLngs, {
          color: "#f97316",
          weight: 3,
          opacity: 0.9,
          interactive: false,
        }).addTo(layer);
        const start = latLngs[0];
        const end = latLngs.at(-1);
        if (start) addTrackEndpoint(layer, start, true);
        if (end && end !== start) addTrackEndpoint(layer, end, false);
      } else {
        addTrackEndpoint(layer, trackLatLng(geometry.coordinates), true);
      }
    }

    if (track.bbox?.length === 4) {
      const [minLon, minLat, maxLon, maxLat] = track.bbox;
      map.invalidateSize();
      map.fitBounds(
        [
          [minLat, minLon],
          [maxLat, maxLon],
        ],
        { padding: [32, 32], maxZoom: 17 },
      );
    }

    const drawArrows = () => {
      arrowLayer.clearLayers?.();
      if (typeof L.marker !== "function" || typeof L.divIcon !== "function") return;
      const toPixel = makeToPixel(map);
      for (const { properties } of track.features) {
        const arrows = selectHeadingArrows(properties.points ?? [], toPixel);
        for (const pt of arrows) {
          L.marker([pt.lat, pt.lon], {
            icon: createHeadingArrowIcon(pt.yaw!, 16, "#f97316", "#9a3412"),
            interactive: false,
            keyboard: false,
            alt: "",
          }).addTo(arrowLayer);
        }
      }
    };

    drawArrows();
    map.on?.("zoomend", drawArrows);

    return () => {
      map.off?.("zoomend", drawArrows);
      arrowLayer.remove();
      layer.remove();
    };
  }, [track, useVector, tileUrl, attribution, interactive, onReady]);

  // Draw playback position marker when currentTimeMs is provided.
  useEffect(() => {
    const map = mapRef.current;
    if (!map || currentTimeMs == null || allPoints.length === 0) return;

    const interpolated = interpolateTrackPoint(allPoints, currentTimeMs);
    if (!interpolated) return;

    const markerLayer = L.layerGroup().addTo(map);
    if (interpolated.yaw != null && typeof L.marker === "function" && typeof L.divIcon === "function") {
      L.marker([interpolated.lat, interpolated.lon], {
        icon: createHeadingArrowIcon(interpolated.yaw, 22, "#38bdf8", "#0c4a6e"),
        interactive: false,
        keyboard: false,
        alt: "",
      }).addTo(markerLayer);
    } else {
      L.circleMarker([interpolated.lat, interpolated.lon], {
        radius: 6,
        color: "#0c4a6e",
        fillColor: "#38bdf8",
        fillOpacity: 1,
        weight: 2,
        interactive: false,
      }).addTo(markerLayer);
    }

    return () => {
      markerLayer.remove();
    };
  }, [allPoints, currentTimeMs, useVector, tileUrl, attribution, interactive, onReady]);

  const vectorPointer = (
    { lat, lon, toPixel }: { lat: number; lon: number; toPixel: (lat: number, lon: number) => PixelPoint },
    seek: boolean,
  ) => {
    const pts = pointsRef.current;
    if (pts.length === 0) return;
    const nearest = findNearestTrackPoint(pts, lat, lon, { toPixel, maxPx: HOVER_MAX_PX });
    if (!nearest) return;
    if (seek) onSeekRef.current?.(nearest.tMs);
    else setActivePoint(nearest);
  };

  const handleTrackFocus = () => {
    if (allPoints.length === 0) return;
    if (!activePoint) {
      const initial =
        currentTimeMs != null ? findNearestPointByTime(allPoints, currentTimeMs) : allPoints[0];
      if (initial) setActivePoint(initial);
    }
  };

  const handleTrackKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    if (allPoints.length === 0) return;
    e.preventDefault();
    const idx = activePoint ? allPoints.indexOf(activePoint) : 0;
    const currentIdx = idx === -1 ? 0 : idx;
    const nextIdx = Math.max(
      0,
      Math.min(allPoints.length - 1, currentIdx + (e.key === "ArrowRight" ? 1 : -1)),
    );
    setActivePoint(allPoints[nextIdx]);
  };

  // Escape closes the readout even when it is only being hovered (focus on body).
  const hasActivePoint = activePoint !== null;
  useEffect(() => {
    if (!hasActivePoint) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setActivePoint(null);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [hasActivePoint]);

  return (
    <div
      className={`relative overflow-hidden ${className}`}
      onMouseLeave={() => setActivePoint(null)}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          setActivePoint(null);
        }
      }}
    >
      {useVector ? (
        <Suspense fallback={null}>
          <VectorTrackCanvas
            styleUrl={vectorStyleUrl!}
            terrainUrl={vectorTerrainUrl}
            threeD={vectorThreeD}
            track={track}
            points={allPoints}
            currentTimeMs={currentTimeMs}
            interactive={interactive}
            label={label}
            onHover={(p) => vectorPointer(p, false)}
            onClick={(p) => vectorPointer(p, true)}
            onUnavailable={onUnavailable}
          />
        </Suspense>
      ) : (
        <div
          ref={containerRef}
          role="region"
          aria-label={label}
          className={`h-full w-full ${onSeek && activePoint ? "cursor-pointer" : ""}`}
        />
      )}
      {allPoints.length > 0 && (
        <div
          tabIndex={0}
          role="group"
          aria-label="Flight track points"
          aria-describedby={activePoint ? detailsId : undefined}
          onFocus={handleTrackFocus}
          onKeyDown={handleTrackKeyDown}
          className="sr-only focus:not-sr-only focus:absolute focus:left-2 focus:top-2 focus:z-[1000] focus:rounded focus:border focus:border-neutral-700 focus:bg-neutral-900/95 focus:px-2 focus:py-1 focus:text-xs focus:text-neutral-200"
        >
          Flight track ({allPoints.length} points, use arrow keys to inspect)
        </div>
      )}
      {activePoint && (
        <div
          id={detailsId}
          aria-live="polite"
          data-testid="track-point-details"
          className="pointer-events-auto absolute bottom-2 left-2 z-[1000] rounded-md border border-neutral-700 bg-neutral-900/95 px-2.5 py-2 text-xs text-neutral-200 shadow-lg backdrop-blur-sm"
        >
          <dl className="grid grid-cols-[auto_auto] gap-x-3 gap-y-0.5">
            <dt className="text-neutral-400">Time</dt>
            <dd className="tabular-nums">{formatMediaTime(activePoint.tMs)}</dd>
            {activePoint.altRel != null && (
              <>
                <dt className="text-neutral-400">Above takeoff</dt>
                <dd className="tabular-nums">{activePoint.altRel.toFixed(1)} m</dd>
              </>
            )}
            {activePoint.altAbs != null && (
              <>
                <dt className="text-neutral-400">Altitude</dt>
                <dd className="tabular-nums">{activePoint.altAbs.toFixed(1)} m</dd>
              </>
            )}
            {activePoint.yaw != null && (
              <>
                <dt className="text-neutral-400">Heading</dt>
                <dd className="tabular-nums">{Math.round(((activePoint.yaw % 360) + 360) % 360)}°</dd>
              </>
            )}
            {activePoint.gimbalPitch != null && (
              <>
                <dt className="text-neutral-400">Gimbal pitch</dt>
                <dd className="tabular-nums">{activePoint.gimbalPitch.toFixed(1)}°</dd>
              </>
            )}
          </dl>
          {onSeek && (
            <button
              type="button"
              onClick={() => onSeek(activePoint.tMs)}
              className="mt-1.5 w-full rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs font-medium text-neutral-200 hover:bg-neutral-700"
            >
              Play from here
            </button>
          )}
          {onSeek && (
            <p className="mt-1.5 text-[11px] text-neutral-400">Click the path to play from any point</p>
          )}
        </div>
      )}
    </div>
  );
}
