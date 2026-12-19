import { useCallback, useEffect, useRef, useState } from "react";
import type { Map as MapLibreMap, MapOptions } from "maplibre-gl";
import "maplibre-gl/dist/maplibre-gl.css";
// Vite bundles the worker (with the shared code it imports) into the build
// and gives its URL; maplibre-gl's default URL is a sibling file Vite never
// emits.
import workerUrl from "maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url";
import { addExtrudedBuildings } from "../lib/vectorBuildings";
import { setTerrainEnabled } from "../lib/vectorTerrain";
import { webglAvailable } from "../lib/webgl";

const TILTED_PITCH = 60;

export type MapLibreModule = typeof import("maplibre-gl");

interface Options {
  styleUrl: string;
  /** Raster-DEM (Terrarium) tile template; with it, the "3D" toggle also draws terrain. */
  terrainUrl?: string;
  /** False (`map.threeD` off): no tilt and no terrain. Default true. */
  threeD?: boolean;
  /** False draws a fixed preview: no pan, zoom, rotate or keyboard handling. */
  interactive: boolean;
  /** False keeps the scroll wheel for the page (a map inside a scrolling page). Default true. */
  scrollZoom?: boolean;
  /** Read once, when the map is created. */
  initialView?: Pick<MapOptions, "center" | "zoom">;
  /** Runs once the style has loaded; add sources, layers and event handlers here. */
  onLoad: (map: MapLibreMap, maplibre: MapLibreModule) => void;
  /** WebGL is missing, or the chunk or style failed: the caller shows Leaflet instead. */
  onUnavailable: () => void;
}

/**
 * Creates and owns one MapLibre map for the vector track and location maps.
 * maplibre-gl is imported here, so a component that uses this hook only ever
 * loads in the lazy chunk.
 */
export function useVectorMap({ styleUrl, terrainUrl, threeD = true, interactive, scrollZoom = true, initialView, onLoad, onUnavailable }: Options) {
  const containerRef = useRef<HTMLDivElement>(null);
  const mapRef = useRef<MapLibreMap | null>(null);
  const [ready, setReady] = useState(false);
  const [tilted, setTilted] = useState(false);
  // Switching `map.threeD` off drops the tilt state (adjusting state during render, not in an effect).
  if (!threeD && tilted) setTilted(false);

  const latest = useRef({ onLoad, onUnavailable, initialView });
  useEffect(() => {
    latest.current = { onLoad, onUnavailable, initialView };
  });

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    if (!webglAvailable()) {
      latest.current.onUnavailable();
      return;
    }

    let cancelled = false;
    let map: MapLibreMap | null = null;
    let resizeObserver: ResizeObserver | null = null;

    void (async () => {
      let maplibre: MapLibreModule;
      try {
        maplibre = await import("maplibre-gl");
        maplibre.setWorkerUrl(workerUrl);
      } catch {
        if (!cancelled) latest.current.onUnavailable();
        return;
      }
      if (cancelled) return;

      try {
        map = new maplibre.Map({
          container,
          style: styleUrl,
          center: latest.current.initialView?.center ?? [0, 20],
          zoom: latest.current.initialView?.zoom ?? 1,
          interactive,
          scrollZoom,
        });
      } catch {
        latest.current.onUnavailable();
        return;
      }
      const m = map;
      mapRef.current = m;
      let loaded = false;

      m.on("error", () => {
        // Tile, glyph and sprite errors after the style is up are not fatal.
        if (!loaded && !cancelled) latest.current.onUnavailable();
      });
      m.on("load", () => {
        loaded = true;
        addExtrudedBuildings(m);
        latest.current.onLoad(m, maplibre);
        setReady(true);
      });

      if (typeof ResizeObserver !== "undefined") {
        resizeObserver = new ResizeObserver(() => m.resize());
        resizeObserver.observe(container);
      }
    })();

    return () => {
      cancelled = true;
      resizeObserver?.disconnect();
      map?.remove();
      mapRef.current = null;
      setReady(false);
      setTilted(false);
    };
  }, [styleUrl, interactive, scrollZoom]);

  // Terrain follows the "3D" toggle: no DEM tile is requested while it is off.
  const terrainOn = threeD && ready && tilted && !!terrainUrl;
  useEffect(() => {
    const m = mapRef.current;
    if (!ready || !m) return;
    setTerrainEnabled(m, terrainUrl, terrainOn);
  }, [ready, terrainOn, terrainUrl]);

  // Switching `map.threeD` off while the map is tilted levels it again.
  useEffect(() => {
    if (threeD) return;
    mapRef.current?.easeTo({ pitch: 0 });
  }, [threeD]);

  const toggleTilt = useCallback(() => {
    const next = !tilted;
    setTilted(next);
    mapRef.current?.easeTo({ pitch: next ? TILTED_PITCH : 0 });
  }, [tilted]);

  return { containerRef, mapRef, ready, tilted, terrainOn, toggleTilt };
}
