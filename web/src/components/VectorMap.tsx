import { useEffect, useRef, useState } from "react";
import type { GeoJSONSource, Map as MapLibreMap } from "maplibre-gl";
import "maplibre-gl/dist/maplibre-gl.css";
// Vite bundles the worker (with the shared code it imports) into the build
// and gives its URL; maplibre-gl's default URL is a sibling file Vite never
// emits.
import workerUrl from "maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url";
import type { AssetTrackGeoJSON, LocationPoint } from "../api/types";
import { formatBoundsBBox, type Viewport } from "../lib/mapViewport";

export interface VectorMapProps {
  styleUrl: string;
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
const BUILDINGS_LAYER = "bdam-buildings-3d";
const TILTED_PITCH = 60;

type FC = GeoJSON.FeatureCollection;
const EMPTY: FC = { type: "FeatureCollection", features: [] };

function webglAvailable(): boolean {
  try {
    const canvas = document.createElement("canvas");
    return !!(canvas.getContext("webgl2") || canvas.getContext("webgl"));
  } catch {
    return false;
  }
}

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

function trackToGeoJSON(track: AssetTrackGeoJSON | undefined): { line: FC; ends: FC } {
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

export default function VectorMap({
  styleUrl,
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
      let MapCtor: typeof MapLibreMap;
      try {
        const maplibre = await import("maplibre-gl");
        maplibre.setWorkerUrl(workerUrl);
        MapCtor = maplibre.Map;
      } catch {
        if (!cancelled) callbacks.current.onUnavailable();
        return;
      }
      if (cancelled) return;

      let loaded = false;
      try {
        map = new MapCtor({ container, style: styleUrl, center: [0, 20], zoom: 1 });
      } catch {
        callbacks.current.onUnavailable();
        return;
      }
      const m = map;
      mapRef.current = m;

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
        const style = m.getStyle();
        const layers = style?.layers ?? [];

        // Extruded buildings, unless the style already has some.
        if (!layers.some((l) => l.type === "fill-extrusion")) {
          const building = layers.find((l) => "source-layer" in l && l["source-layer"] === "building");
          if (building && "source" in building && typeof building.source === "string") {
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
                  "fill-extrusion-height": ["coalesce", ["get", "render_height"], 0],
                  "fill-extrusion-base": ["coalesce", ["get", "render_min_height"], 0],
                  "fill-extrusion-opacity": 0.7,
                },
              },
              firstSymbol,
            );
          }
        }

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
            "text-font": ["Noto Sans Regular"],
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

  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    (m.getSource(POINTS_SOURCE) as GeoJSONSource | undefined)?.setData(pointsToGeoJSON(points, selectedAssetId));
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
      {/* maplibre-gl.css makes the map container position: relative, so it sits inside the absolute box. */}
      <div role="region" aria-label={label} className="absolute inset-0 overflow-hidden rounded-lg">
        <div ref={containerRef} className="h-full w-full" />
      </div>
      <button
        type="button"
        onClick={toggleTilt}
        aria-pressed={tilted}
        disabled={!ready}
        className="absolute left-3 top-3 z-10 rounded border border-neutral-600 bg-neutral-900/90 px-2.5 py-1 text-xs font-medium text-neutral-100 hover:bg-neutral-800 disabled:opacity-50 aria-pressed:border-sky-500 aria-pressed:text-sky-300"
      >
        3D
      </button>
    </div>
  );
}
