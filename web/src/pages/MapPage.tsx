import { lazy, Suspense, type ComponentType, useCallback, useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import L from "leaflet";
import { api } from "../api/client";
import TrackMap from "../components/TrackMap";
import type { VectorMapProps } from "../components/VectorMap";
import { formatBoundsBBox, type Viewport } from "../lib/mapViewport";
import { vectorChoice } from "../hooks/useMapRenderer";
import { useEffectiveTheme } from "../hooks/useEffectiveTheme";
import { tileUrlForTheme } from "../lib/mapTilePresets";
import { collectionSearchParams } from "../lib/collectionParams";
import { useAssetTrack, useCollections, useConfig } from "../hooks/queries";
import {
  assetFilterQuery,
  clearAssetFilterParams,
  countAssetFilters,
  parseAssetFilterParams,
} from "../lib/assetQuery";
import { errorMessage } from "../lib/errorMessage";

// maplibre-gl is large, so the vector map is a separate chunk that only the
// vector renderer loads. A chunk that fails to load degrades to the Leaflet map.
const VectorMap = lazy<ComponentType<VectorMapProps>>(() =>
  import("../components/VectorMap").catch(() => ({ default: VectorMapLoadFailed })),
);

function VectorMapLoadFailed({ onUnavailable }: { onUnavailable: () => void }) {
  useEffect(() => {
    onUnavailable();
  }, [onUnavailable]);
  return null;
}

export default function MapPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const rawAssetId = searchParams.get("assetId");
  const parsedAssetId = rawAssetId ? Number(rawAssetId) : NaN;
  const selectedAssetId = Number.isInteger(parsedAssetId) && parsedAssetId > 0 ? parsedAssetId : null;

  const filters = parseAssetFilterParams(searchParams);
  const filterSearchKey = assetFilterQuery(filters).toString();
  const filterCount = countAssetFilters(filters);
  const collectionId = filters.collection;
  const hasFilters = collectionId !== undefined || filterCount > 0;
  const {
    data: config,
    isLoading: configLoading,
    isError: configIsError,
    error: configError,
  } = useConfig();
  const mapConfig = config?.map;
  const mapEnabled = mapConfig?.enabled === true;

  const {
    data: collectionsData,
    isLoading: collectionsLoading,
    isError: collectionsError,
  } = useCollections({ enabled: mapEnabled });
  const collectionName =
    collectionId !== undefined
      ? (collectionsData?.collections.find((c) => c.id === collectionId)?.name ?? `Collection #${collectionId}`)
      : undefined;
  const pickerCollections = collectionsData?.collections ?? [];
  // A collection that is not in the list (deleted, or not visible to this
  // user) shows as "All assets"; its filter params stay in the URL.
  const pickerValue =
    collectionId !== undefined && pickerCollections.some((c) => c.id === collectionId) ? String(collectionId) : "";
  const handleCollectionChange = (value: string) => {
    if (value === "") {
      setSearchParams((prev) => clearAssetFilterParams(prev));
      return;
    }
    const picked = pickerCollections.find((c) => c.id === Number(value));
    if (!picked || !picked.queryValid) return;
    const next = collectionSearchParams(picked.id, picked.query);
    if (selectedAssetId !== null) next.set("assetId", String(selectedAssetId));
    setSearchParams(next);
  };

  const effectiveTheme = useEffectiveTheme();
  const tileUrl = tileUrlForTheme(mapConfig, effectiveTheme);
  const attribution = mapConfig?.attribution;
  const vector = vectorChoice(mapConfig);
  const wantsVector = !!vector.styleUrl;
  const [vectorFailed, setVectorFailed] = useState(false);
  const [noticeDismissed, setNoticeDismissed] = useState(false);
  const useVector = wantsVector && !vectorFailed;
  const handleVectorUnavailable = useCallback(() => setVectorFailed(true), []);
  const handleSelectAsset = useCallback(
    (assetId: number) => {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        next.set("assetId", String(assetId));
        return next;
      });
    },
    [setSearchParams],
  );
  const mapLayersRef = useRef<{ map: L.Map; pointsLayer: L.LayerGroup } | null>(null);
  const [viewport, setViewport] = useState<Viewport | null>(null);

  const {
    data: points,
    isPending: pointsLoading,
    isError,
    error,
  } = useQuery({
    queryKey: ["location-points", viewport?.bbox, viewport?.zoom, filterSearchKey],
    queryFn: () => api.getLocationPoints(viewport!.bbox, viewport!.zoom, hasFilters ? filters : undefined),
    enabled: mapEnabled && viewport !== null,
  });

  const {
    data: trackData,
    isFetching: trackLoading,
    isError: trackIsError,
    error: trackError,
  } = useAssetTrack(mapEnabled ? selectedAssetId : null);

  const handleMapReady = useCallback((map: L.Map) => {
    mapLayersRef.current = { map, pointsLayer: L.layerGroup().addTo(map) };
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
      mapLayersRef.current = null;
      setViewport(null);
    };
  }, []);

  useEffect(() => {
    mapLayersRef.current?.map.invalidateSize();
  }, [configIsError, isError, trackIsError, selectedAssetId, hasFilters]);

  useEffect(() => {
    if (!mapLayersRef.current || !points) return;

    const { map, pointsLayer } = mapLayersRef.current;
    pointsLayer.clearLayers();
    for (const pt of points) {
      if (pt.count === 1 && pt.assetId != null) {
        const assetId = pt.assetId;
        const isSelected = assetId === selectedAssetId;
        const marker = L.circleMarker([pt.lat, pt.lon], {
          radius: isSelected || pt.hasTrack ? 9 : 7,
          color: isSelected ? "#ea580c" : "#0284c7",
          fillColor: isSelected ? "#fb923c" : "#38bdf8",
          fillOpacity: 0.9,
          weight: pt.hasTrack ? 3 : 2,
          dashArray: pt.hasTrack ? "6 4" : undefined,
          lineCap: pt.hasTrack ? "butt" : "round",
        });
        const tooltip = isSelected ? `Asset #${assetId}` : "Select asset";
        marker.bindTooltip(pt.hasTrack ? `${tooltip} · Flight path` : tooltip, { direction: "top" });
        marker.on("click", () => {
          setSearchParams((prev) => {
            const next = new URLSearchParams(prev);
            next.set("assetId", String(assetId));
            return next;
          });
        });
        marker.addTo(pointsLayer);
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
        marker.addTo(pointsLayer);
      }
    }
  }, [mapEnabled, tileUrl, attribution, points, selectedAssetId, setSearchParams]);

  if (configLoading) {
    return <div className="p-6 text-neutral-400">Loading map configuration…</div>;
  }

  if (configIsError && !config) {
    return (
      <div className="p-6">
        <h1 className="mb-2 text-xl font-semibold text-neutral-100">Map</h1>
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to load map configuration: {errorMessage(configError)}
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
  const filterChipLabel =
    collectionName !== undefined
      ? filterCount > 0
        ? `Filtered: ${collectionName} + ${filterCount} ${filterCount === 1 ? "filter" : "filters"}`
        : `Filtered: ${collectionName}`
      : `Filtered: ${filterCount} ${filterCount === 1 ? "filter" : "filters"}`;

  return (
    <div className="flex h-full flex-col gap-4 p-6">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-3">
          <h1 className="text-xl font-semibold text-neutral-100">Map</h1>
          {hasFilters && (
            <span className="inline-flex items-center gap-1.5 rounded-full border border-sky-800/60 bg-sky-950/40 px-2.5 py-0.5 text-xs text-sky-300">
              <span>{filterChipLabel}</span>
              <button
                type="button"
                onClick={() => setSearchParams((prev) => clearAssetFilterParams(prev))}
                aria-label="Clear map filters"
                className="text-sky-300 hover:text-sky-400"
              >
                ✕
              </button>
            </span>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {!collectionsError && (
            <label className="flex items-center gap-1.5 text-xs text-neutral-400">
              Collection
              <select
                value={pickerValue}
                disabled={collectionsLoading}
                onChange={(e) => handleCollectionChange(e.target.value)}
                className="max-w-56 rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-200 focus:outline-none focus:border-neutral-500 disabled:opacity-50"
              >
                <option value="">All assets</option>
                {pickerCollections.map((c) => (
                  <option key={c.id} value={c.id} disabled={!c.queryValid}>
                    {c.queryValid ? c.name : `${c.name} (filters no longer valid)`}
                  </option>
                ))}
              </select>
            </label>
          )}
          <span className="text-xs text-neutral-400">
          {points
            ? `${totalAssets} located asset${totalAssets === 1 ? "" : "s"} in view`
            : pointsLoading
              ? "Loading points…"
              : null}
          </span>
        </div>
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
              onClick={() =>
                setSearchParams((prev) => {
                  const next = new URLSearchParams(prev);
                  next.delete("assetId");
                  return next;
                })
              }
              className="text-neutral-400 hover:text-neutral-200"
            >
              Clear
            </button>
          </div>
        </div>
      )}
      {configIsError && (
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to refresh map configuration: {errorMessage(configError)}
        </div>
      )}
      {isError && (
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to load map points: {errorMessage(error)}
        </div>
      )}
      {trackIsError && (
        <div role="alert" className="rounded border border-red-800 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          Failed to load flight track: {errorMessage(trackError)}
        </div>
      )}
      {wantsVector && vectorFailed && !noticeDismissed && (
        <div
          role="status"
          className="flex items-center justify-between gap-2 rounded border border-amber-800 bg-amber-950/40 px-3 py-2 text-sm text-amber-300"
        >
          <span>Vector map unavailable — showing the standard map.</span>
          <button
            type="button"
            onClick={() => setNoticeDismissed(true)}
            aria-label="Dismiss notice"
            className="text-amber-300 hover:text-amber-400"
          >
            ✕
          </button>
        </div>
      )}
      {useVector ? (
        <Suspense
          fallback={
            <div className="min-h-0 flex-1 rounded-lg border border-neutral-800 bg-neutral-900 p-6 text-sm text-neutral-400">
              Loading vector map…
            </div>
          }
        >
          <VectorMap
            styleUrl={vector.styleUrl!}
            terrainUrl={vector.terrainUrl}
            threeD={mapConfig!.threeD !== false}
            points={points}
            selectedAssetId={selectedAssetId}
            track={trackData}
            label="Asset locations map"
            className="min-h-0 flex-1 rounded-lg border border-neutral-800 bg-neutral-900"
            onViewportChange={setViewport}
            onSelectAsset={handleSelectAsset}
            onUnavailable={handleVectorUnavailable}
          />
        </Suspense>
      ) : (
      <TrackMap
        tileUrl={tileUrl}
        attribution={attribution}
        track={trackData}
        label="Asset locations map"
        className="min-h-0 flex-1 rounded-lg border border-neutral-800 bg-neutral-900"
        interactive
        onReady={handleMapReady}
      />
      )}
    </div>
  );
}
