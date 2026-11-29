import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { useQuery } from "@tanstack/react-query";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import { api } from "../api/client";
import { useConfig } from "../hooks/queries";

interface Viewport {
  bbox: string;
  zoom: number;
}

function wrapLon(lon: number): number {
  if (lon === 180) return 180;
  return ((((lon + 180) % 360) + 360) % 360) - 180;
}

function formatBoundsBBox(bounds: L.LatLngBounds): string {
  const south = Math.max(-90, bounds.getSouth());
  const north = Math.min(90, bounds.getNorth());
  const west = bounds.getWest();
  const east = bounds.getEast();
  const minLon = east - west >= 360 ? -180 : wrapLon(west);
  const maxLon = east - west >= 360 ? 180 : wrapLon(east);
  return `${minLon.toFixed(5)},${south.toFixed(5)},${maxLon.toFixed(5)},${north.toFixed(5)}`;
}

export default function MapPage() {
  const navigate = useNavigate();
  const {
    data: config,
    isLoading: configLoading,
    isError: configIsError,
    error: configError,
  } = useConfig();
  const mapConfig = config?.map;
  const mapEnabled = mapConfig?.enabled === true;

  const containerRef = useRef<HTMLDivElement | null>(null);
  const mapRef = useRef<L.Map | null>(null);
  const layerGroupRef = useRef<L.LayerGroup | null>(null);
  const [viewport, setViewport] = useState<Viewport | null>(null);

  const {
    data: points,
    isPending: pointsLoading,
    isError,
    error,
  } = useQuery({
    queryKey: ["location-points", viewport?.bbox, viewport?.zoom],
    queryFn: () => api.getLocationPoints(viewport!.bbox, viewport!.zoom),
    enabled: mapEnabled && viewport !== null,
  });

  useEffect(() => {
    if (!mapEnabled || !mapConfig?.tileUrl || !containerRef.current) {
      return;
    }

    const map = L.map(containerRef.current, {
      center: [20, 0],
      zoom: 2,
      worldCopyJump: true,
    });
    L.tileLayer(mapConfig.tileUrl, {
      attribution: mapConfig.attribution,
      maxZoom: 19,
    }).addTo(map);
    const layerGroup = L.layerGroup().addTo(map);

    mapRef.current = map;
    layerGroupRef.current = layerGroup;

    const syncViewport = () => {
      setViewport({
        bbox: formatBoundsBBox(map.getBounds()),
        zoom: Math.round(map.getZoom()),
      });
    };

    let debounceTimer: ReturnType<typeof setTimeout> | null = null;
    const onMoveOrZoom = () => {
      if (debounceTimer) clearTimeout(debounceTimer);
      debounceTimer = setTimeout(syncViewport, 200);
    };

    map.on("moveend", onMoveOrZoom);
    map.on("zoomend", onMoveOrZoom);
    syncViewport();

    return () => {
      if (debounceTimer) clearTimeout(debounceTimer);
      map.off("moveend", onMoveOrZoom);
      map.off("zoomend", onMoveOrZoom);
      map.remove();
      mapRef.current = null;
      layerGroupRef.current = null;
    };
  }, [mapEnabled, mapConfig?.tileUrl, mapConfig?.attribution]);

  useEffect(() => {
    mapRef.current?.invalidateSize();
  }, [configIsError, isError]);

  useEffect(() => {
    const map = mapRef.current;
    const layerGroup = layerGroupRef.current;
    if (!map || !layerGroup || !points) {
      return;
    }
    layerGroup.clearLayers();
    for (const pt of points) {
      if (pt.count === 1 && pt.assetId != null) {
        const assetId = pt.assetId;
        const marker = L.circleMarker([pt.lat, pt.lon], {
          radius: 7,
          color: "#0284c7",
          fillColor: "#38bdf8",
          fillOpacity: 0.9,
          weight: 2,
        });
        marker.bindTooltip("View asset", { direction: "top" });
        marker.on("click", () => {
          void navigate(`/assets/${assetId}`);
        });
        marker.addTo(layerGroup);
      } else {
        const marker = L.circleMarker([pt.lat, pt.lon], {
          radius: Math.min(24, 10 + Math.log2(pt.count) * 3),
          color: "#0369a1",
          fillColor: "#0ea5e9",
          fillOpacity: 0.85,
          weight: 2,
        });
        marker.bindTooltip(String(pt.count), {
          permanent: true,
          direction: "center",
        });
        marker.on("click", () => {
          map.setView([pt.lat, pt.lon], Math.min(map.getZoom() + 2, 18));
        });
        marker.addTo(layerGroup);
      }
    }
  }, [points, navigate]);

  if (configLoading) {
    return <div className="p-6 text-neutral-400">Loading map configuration…</div>;
  }

  if (configIsError && !config) {
    return (
      <div className="p-6">
        <h1 className="mb-2 text-xl font-semibold text-neutral-100">Map</h1>
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to load map configuration: {String(configError)}
        </div>
      </div>
    );
  }

  if (!mapEnabled) {
    return (
      <div className="p-6">
        <h1 className="mb-2 text-xl font-semibold text-neutral-100">Map</h1>
        <p className="text-sm text-neutral-400">Map view is disabled in server configuration.</p>
      </div>
    );
  }

  const totalAssets = points?.reduce((sum, p) => sum + p.count, 0) ?? 0;

  return (
    <div className="flex h-full flex-col gap-4 p-6">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h1 className="text-xl font-semibold text-neutral-100">Map</h1>
        <span className="text-xs text-neutral-400">
          {points
            ? `${totalAssets} located asset${totalAssets === 1 ? "" : "s"} in view`
            : pointsLoading
              ? "Loading points…"
              : null}
        </span>
      </div>
      {configIsError && (
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to refresh map configuration: {String(configError)}
        </div>
      )}
      {isError && (
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to load map points: {String(error)}
        </div>
      )}
      <div
        ref={containerRef}
        role="region"
        aria-label="Asset locations map"
        className="min-h-0 flex-1 rounded-lg border border-neutral-800 bg-neutral-900"
      />
    </div>
  );
}
