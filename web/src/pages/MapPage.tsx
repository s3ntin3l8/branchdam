import { useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router";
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
  const [searchParams, setSearchParams] = useSearchParams();
  const rawAssetId = searchParams.get("assetId");
  const parsedAssetId = rawAssetId ? Number(rawAssetId) : NaN;
  const selectedAssetId = Number.isInteger(parsedAssetId) && parsedAssetId > 0 ? parsedAssetId : null;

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
  const trackLayerRef = useRef<L.LayerGroup | null>(null);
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

  const {
    data: trackData,
    isFetching: trackLoading,
    isError: trackIsError,
    error: trackError,
  } = useQuery({
    queryKey: ["asset-track", selectedAssetId],
    queryFn: () => api.getAssetTrack(selectedAssetId!),
    enabled: mapEnabled && selectedAssetId !== null,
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
      // The app sends Referrer-Policy: no-referrer, but OpenStreetMap's tile
      // usage policy requires a Referer and may answer requests without one
      // with a 403 "Access blocked" image. Send only the origin (never a path
      // or query) to the tile host.
      referrerPolicy: "origin",
    }).addTo(map);
    const layerGroup = L.layerGroup().addTo(map);
    const trackLayer = L.layerGroup().addTo(map);

    mapRef.current = map;
    layerGroupRef.current = layerGroup;
    trackLayerRef.current = trackLayer;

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
      trackLayerRef.current = null;
    };
  }, [mapEnabled, mapConfig?.tileUrl, mapConfig?.attribution]);

  useEffect(() => {
    mapRef.current?.invalidateSize();
  }, [configIsError, isError, trackIsError, selectedAssetId]);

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
        const isSelected = assetId === selectedAssetId;
        const marker = L.circleMarker([pt.lat, pt.lon], {
          radius: isSelected ? 9 : 7,
          color: isSelected ? "#ea580c" : "#0284c7",
          fillColor: isSelected ? "#fb923c" : "#38bdf8",
          fillOpacity: 0.9,
          weight: 2,
        });
        marker.bindTooltip(isSelected ? `Asset #${assetId}` : "Select asset", { direction: "top" });
        marker.on("click", () => {
          setSearchParams({ assetId: String(assetId) });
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
  }, [points, selectedAssetId, setSearchParams]);

  useEffect(() => {
    const map = mapRef.current;
    const trackLayer = trackLayerRef.current;
    if (!map || !trackLayer) {
      return;
    }
    trackLayer.clearLayers();
    if (selectedAssetId === null || !trackData?.features?.length) {
      return;
    }
    for (const feat of trackData.features) {
      if (feat.geometry.type === "LineString") {
        const latLngs = feat.geometry.coordinates.map(([lon, lat]) => [lat, lon] as [number, number]);
        L.polyline(latLngs, {
          color: "#f97316",
          weight: 3,
          opacity: 0.9,
        }).addTo(trackLayer);
      } else if (feat.geometry.type === "Point") {
        const [lon, lat] = feat.geometry.coordinates;
        L.circleMarker([lat, lon], {
          radius: 8,
          color: "#ea580c",
          fillColor: "#fb923c",
          fillOpacity: 0.9,
          weight: 2,
        }).addTo(trackLayer);
      }
    }
    if (trackData.bbox && trackData.bbox.length === 4) {
      const [minLon, minLat, maxLon, maxLat] = trackData.bbox;
      map.fitBounds(
        [
          [minLat, minLon],
          [maxLat, maxLon],
        ],
        { padding: [32, 32], maxZoom: 17 },
      );
    }
  }, [selectedAssetId, trackData]);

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
  const trackFeature = trackData?.features?.[0];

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
      {selectedAssetId !== null && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-neutral-800 bg-neutral-900 px-3 py-2 text-xs text-neutral-300">
          <div className="flex flex-wrap items-center gap-3">
            <span className="font-medium text-neutral-100">Asset #{selectedAssetId}</span>
            {trackLoading && <span className="text-neutral-400">Loading flight track…</span>}
            {!trackLoading && trackFeature && (
              <span>
                {trackFeature.properties.pointCount} track pts
                {trackFeature.properties.maxAltRel != null
                  ? ` · Max alt ${trackFeature.properties.maxAltRel.toFixed(1)} m`
                  : ""}
                {` · ${trackFeature.properties.distanceM.toFixed(0)} m`}
              </span>
            )}
            {!trackLoading && trackData && trackData.features.length === 0 && (
              <span className="text-neutral-400">No flight track</span>
            )}
          </div>
          <div className="flex items-center gap-3">
            <Link to={`/assets/${selectedAssetId}`} className="text-sky-400 hover:underline">
              View asset
            </Link>
            <button
              type="button"
              onClick={() => setSearchParams({})}
              className="text-neutral-400 hover:text-neutral-200"
            >
              Clear
            </button>
          </div>
        </div>
      )}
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
      {trackIsError && (
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to load flight track: {String(trackError)}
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
