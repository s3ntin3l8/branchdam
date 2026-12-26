import { useEffect, useMemo, useRef, useState } from "react";
import type { GeoJSONSource, Map as MapLibreMap } from "maplibre-gl";
import type { MapLibreModule } from "../lib/mapEngine";
import type { AssetTrackGeoJSON, LocationPoint } from "../api/types";
import { trackToGeoJSON } from "../lib/vectorTrack";
import { addExtrudedBuildings } from "../lib/vectorBuildings";
import { setTerrainEnabled } from "../lib/vectorTerrain";
import { signalMapDrawn, signalRendered } from "../lib/mapDrawnSignal";
import { createMap, labelFont, loadMapLib } from "../lib/mapEngine";
import { webglAvailable } from "../lib/webgl";
import { useTerrainTrack } from "./useTerrainTrack";
import { formatBoundsBBox, type Viewport } from "../lib/mapViewport";

export interface VectorMapProps {
  styleUrl: string;
  /** Raster-DEM (Terrarium) template: the "3D" toggle then also draws terrain and the track at its height. */
  terrainUrl?: string;
  /** False (`map.threeD` off): no "3D" button, no tilt and no terrain. Default true. */
  threeD?: boolean;
  points?: LocationPoint[];
  selectedAssetId: number | null;
  track?: AssetTrackGeoJSON;
  label: string;
  className: string;
  onViewportChange: (viewport: Viewport | null) => void;
  onSelectAsset: (assetId: number) => void;
  // Called when WebGL is missing or the style cannot load; the page then
  // shows the Leaflet map instead.
  onUnavailable: () => void;
}

const POINTS_SOURCE = "bdam-points";
const TRACK_SOURCE = "bdam-track";
const CLUSTER_LAYER = "bdam-clusters";
const CLUSTER_LABEL_LAYER = "bdam-cluster-labels";
const ASSET_LAYER = "bdam-assets";
const TRACK_LAYER = "bdam-track-line";
const TRACK_ENDS_LAYER = "bdam-track-ends";
const TILTED_PITCH = 60;

type FC = GeoJSON.FeatureCollection;
const EMPTY: FC = { type: "FeatureCollection", features: [] };

function pointsToGeoJSON(points: LocationPoint[] | undefined, selectedAssetId: number | null): FC {
  return {
    type: "FeatureCollection",
    features: (points ?? []).map((pt) => ({
      type: "Feature",
      geometry: { type: "Point", coordinates: [pt.lon, pt.lat] },
      properties: {
        cluster: !(pt.count === 1 && pt.assetId != null),
        count: pt.count,
        assetId: pt.assetId ?? null,
        hasTrack: pt.hasTrack,
        selected: pt.assetId != null && pt.assetId === selectedAssetId,
      },
    })),
  };
}

export default function VectorMap({
  styleUrl,
  terrainUrl,
  threeD = true,
  points,
  selectedAssetId,
  track,
  label,
  className,
  onViewportChange,
  onSelectAsset,
  onUnavailable,
}: VectorMapProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const mapRef = useRef<MapLibreMap | null>(null);
  const [ready, setReady] = useState(false);
  const [tilted, setTilted] = useState(false);
  // Switching `map.threeD` off drops the tilt state (adjusting state during render, not in an effect).
  if (!threeD && tilted) setTilted(false);

  // The map is created once per style; the callbacks it holds are read through refs.
  const callbacks = useRef({ onViewportChange, onSelectAsset, onUnavailable });
  useEffect(() => {
    callbacks.current = { onViewportChange, onSelectAsset, onUnavailable };
  });

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    if (!webglAvailable()) {
      callbacks.current.onUnavailable();
      return;
    }

    let cancelled = false;
    let map: MapLibreMap | null = null;
    let debounce: ReturnType<typeof setTimeout> | null = null;
    let resizeObserver: ResizeObserver | null = null;

    void (async () => {
      let maplibre: MapLibreModule;
      try {
        maplibre = await loadMapLib(styleUrl);
      } catch {
        if (!cancelled) callbacks.current.onUnavailable();
        return;
      }
      if (cancelled) return;

      let loaded = false;
      try {
        map = createMap(maplibre, styleUrl, { container, center: [0, 20], zoom: 1 });
      } catch {
        callbacks.current.onUnavailable();
        return;
      }
      const m = map;
      mapRef.current = m;
      signalMapDrawn(m, container);

      const syncViewport = () => {
        callbacks.current.onViewportChange({
          bbox: formatBoundsBBox(m.getBounds()),
          // MapLibre zoom levels are one below Leaflet's (512 px tiles), and
          // the server clusters by the Leaflet-style zoom.
          zoom: Math.round(m.getZoom()) + 1,
        });
      };
      const onMoveEnd = () => {
        if (debounce) clearTimeout(debounce);
        debounce = setTimeout(syncViewport, 200);
      };

      m.on("error", () => {
        // Tile, glyph and sprite errors after the style is up are not fatal.
        if (!loaded && !cancelled) callbacks.current.onUnavailable();
      });

      m.on("load", () => {
        loaded = true;
        addExtrudedBuildings(m);

        m.addSource(TRACK_SOURCE, { type: "geojson", data: EMPTY });
        m.addSource(`${TRACK_SOURCE}-ends`, { type: "geojson", data: EMPTY });
        m.addSource(POINTS_SOURCE, { type: "geojson", data: EMPTY });
        m.addLayer({
          id: TRACK_LAYER,
          type: "line",
          source: TRACK_SOURCE,
          layout: { "line-cap": "round", "line-join": "round" },
          paint: { "line-color": "#f97316", "line-width": 3, "line-opacity": 0.9 },
        });
        m.addLayer({
          id: TRACK_ENDS_LAYER,
          type: "circle",
          source: `${TRACK_SOURCE}-ends`,
          paint: {
            "circle-radius": 5,
            "circle-color": ["case", ["get", "start"], "#fff7ed", "#f97316"],
            "circle-stroke-color": "#9a3412",
            "circle-stroke-width": 2,
          },
        });
        m.addLayer({
          id: CLUSTER_LAYER,
          type: "circle",
          source: POINTS_SOURCE,
          filter: ["==", ["get", "cluster"], true],
          paint: {
            // 10 + log2(count) * 3, capped at 24: the Leaflet map's sizing.
            "circle-radius": ["min", 24, ["+", 10, ["*", 3, ["/", ["ln", ["get", "count"]], ["ln", 2]]]]],
            "circle-color": "#0ea5e9",
            "circle-opacity": 0.85,
            "circle-stroke-color": "#0369a1",
            "circle-stroke-width": 2,
          },
        });
        m.addLayer({
          id: CLUSTER_LABEL_LAYER,
          type: "symbol",
          source: POINTS_SOURCE,
          filter: ["==", ["get", "cluster"], true],
          layout: {
            "text-field": ["to-string", ["get", "count"]],
            "text-font": labelFont(styleUrl),
            "text-size": 12,
            "text-allow-overlap": true,
          },
          paint: { "text-color": "#ffffff", "text-halo-color": "#0369a1", "text-halo-width": 1 },
        });
        m.addLayer({
          id: ASSET_LAYER,
          type: "circle",
          source: POINTS_SOURCE,
          filter: ["==", ["get", "cluster"], false],
          paint: {
            "circle-radius": ["case", ["any", ["get", "selected"], ["get", "hasTrack"]], 9, 7],
            "circle-color": ["case", ["get", "selected"], "#fb923c", "#38bdf8"],
            "circle-opacity": 0.9,
            "circle-stroke-color": ["case", ["get", "selected"], "#ea580c", "#0284c7"],
            // Circle layers cannot dash their outline; a flight path gets a thicker one.
            "circle-stroke-width": ["case", ["get", "hasTrack"], 3, 2],
          },
        });

        m.on("click", ASSET_LAYER, (e) => {
          const id = e.features?.[0]?.properties?.assetId;
          if (typeof id === "number") callbacks.current.onSelectAsset(id);
        });
        m.on("click", CLUSTER_LAYER, (e) => {
          const f = e.features?.[0];
          if (!f || f.geometry.type !== "Point") return;
          const [lon, lat] = f.geometry.coordinates;
          m.easeTo({ center: [lon!, lat!], zoom: Math.min(m.getZoom() + 2, 17) });
        });
        for (const layer of [ASSET_LAYER, CLUSTER_LAYER]) {
          m.on("mouseenter", layer, () => (m.getCanvas().style.cursor = "pointer"));
          m.on("mouseleave", layer, () => (m.getCanvas().style.cursor = ""));
        }

        m.on("moveend", onMoveEnd);
        syncViewport();
        setReady(true);
      });

      if (typeof ResizeObserver !== "undefined") {
        resizeObserver = new ResizeObserver(() => m.resize());
        resizeObserver.observe(container);
      }
    })();

    return () => {
      cancelled = true;
      if (debounce) clearTimeout(debounce);
      resizeObserver?.disconnect();
      map?.remove();
      mapRef.current = null;
      setReady(false);
      setTilted(false);
      callbacks.current.onViewportChange(null);
    };
  }, [styleUrl]);

  // Switching `map.threeD` off while the map is tilted levels it again.
  useEffect(() => {
    if (threeD) return;
    mapRef.current?.easeTo({ pitch: 0 });
  }, [threeD]);

  // Terrain follows the "3D" toggle: no DEM tile is requested while it is off.
  const terrainOn = threeD && ready && tilted && !!terrainUrl;
  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    setTerrainEnabled(m, terrainUrl, terrainOn);
  }, [ready, terrainOn, terrainUrl]);
  const trackPoints = useMemo(() => track?.features.flatMap((f) => f.properties.points ?? []) ?? [], [track]);
  useTerrainTrack(mapRef, ready, terrainOn, trackPoints);

  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    (m.getSource(POINTS_SOURCE) as GeoJSONSource | undefined)?.setData(pointsToGeoJSON(points, selectedAssetId));
    // For the visual capture: the points are requested only after the map has loaded, so idle alone is too early.
    if (containerRef.current) return signalRendered(m, containerRef.current, "mapPoints", [[CLUSTER_LAYER, ASSET_LAYER]]);
  }, [ready, points, selectedAssetId]);

  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    const { line, ends } = trackToGeoJSON(track);
    (m.getSource(TRACK_SOURCE) as GeoJSONSource | undefined)?.setData(line);
    (m.getSource(`${TRACK_SOURCE}-ends`) as GeoJSONSource | undefined)?.setData(ends);
    if (track?.bbox?.length === 4) {
      const [minLon, minLat, maxLon, maxLat] = track.bbox as [number, number, number, number];
      m.fitBounds(
        [
          [minLon, minLat],
          [maxLon, maxLat],
        ],
        { padding: 32, maxZoom: 16 },
      );
    }
  }, [ready, track]);

  const toggleTilt = () => {
    const next = !tilted;
    setTilted(next);
    mapRef.current?.easeTo({ pitch: next ? TILTED_PITCH : 0 });
  };

  return (
    <div className={`relative ${className}`}>
      {/* maplibre-gl.css (and mapbox-gl.css) make the map container position: relative, so it sits inside the absolute box. */}
      <div role="region" aria-label={label} className="absolute inset-0 overflow-hidden rounded-lg">
        <div ref={containerRef} className="h-full w-full" />
      </div>
      {threeD && (
        <button
          type="button"
          onClick={toggleTilt}
          aria-pressed={tilted}
          disabled={!ready}
          className="absolute left-3 top-3 z-10 rounded border border-neutral-600 bg-neutral-900/90 px-2.5 py-1 text-xs font-medium text-neutral-100 hover:bg-neutral-800 disabled:opacity-50 aria-pressed:border-sky-500 aria-pressed:text-sky-300"
        >
          3D
        </button>
      )}
    </div>
  );
}
