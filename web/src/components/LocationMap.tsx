import { lazy, Suspense, useEffect, useRef, type ComponentType } from "react";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import { addTileLayer } from "../lib/mapTiles";
import { useVectorChoice } from "../hooks/useMapRenderer";
import {
  contextDotSvg,
  contextPointsKey,
  hasPosition,
  normalizePick as normalize,
  pinSvg,
  pinTitle,
  type ContextPoint,
  type PinVariant,
} from "../lib/locationPin";
import type { VectorLocationCanvasProps } from "./VectorLocationCanvas";

// maplibre-gl is large, so the vector canvas is a separate chunk that only the
// vector renderer loads. A chunk that fails to load degrades to Leaflet.
const VectorLocationCanvas = lazy<ComponentType<VectorLocationCanvasProps>>(() =>
  import("./VectorLocationCanvas").catch(() => ({ default: VectorCanvasLoadFailed })),
);

function VectorCanvasLoadFailed({ onUnavailable }: { onUnavailable: () => void }) {
  useEffect(() => {
    onUnavailable();
  }, [onUnavailable]);
  return null;
}

interface LocationMapProps {
  tileUrl: string;
  attribution?: string;
  /** Draws with MapLibre from this style instead of Leaflet (see useMapRenderer). */
  vectorStyleUrl?: string;
  vectorTerrainUrl?: string;
  /** `map.threeD` (see useMapRenderer): false hides the "3D" button. Default true. */
  vectorThreeD?: boolean;
  /** Shows the "3D" button on a read-only vector map (the Map settings preview). */
  showTilt?: boolean;
  lat?: number | null;
  lon?: number | null;
  editable?: boolean;
  onPick?: (lat: number, lon: number) => void;
  /** "suggested" draws a dashed blue pin, apart from a set location's solid orange one. */
  variant?: PinVariant;
  /** Extra points drawn as dots, with the map fitted to them and the pin (not clickable or draggable). */
  contextPoints?: ContextPoint[];
  /** Accessible name of the map region. */
  label: string;
  className: string;
}

const WORLD_CENTER: L.LatLngTuple = [20, 0];
const WORLD_ZOOM = 2;
const PIN_ZOOM = 13;

function createPinIcon(variant: PinVariant): L.DivIcon {
  return L.divIcon({ className: "", iconSize: [28, 36], iconAnchor: [14, 36], html: pinSvg(variant) });
}

export default function LocationMap({
  tileUrl,
  attribution,
  vectorStyleUrl,
  vectorTerrainUrl,
  vectorThreeD = true,
  showTilt = false,
  lat,
  lon,
  editable = false,
  onPick,
  variant = "set",
  contextPoints,
  label,
  className,
}: LocationMapProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const { useVector, onUnavailable } = useVectorChoice(vectorStyleUrl);
  const mapRef = useRef<L.Map | null>(null);
  const markerRef = useRef<L.Marker | null>(null);
  const onPickRef = useRef(onPick);
  const positionRef = useRef<[number, number] | null>(null);
  // Declared before the map effect so it reads the current values when the map is created;
  // later position changes move only the pin.
  useEffect(() => {
    onPickRef.current = onPick;
    positionRef.current = hasPosition(lat, lon) ? [lat, lon as number] : null;
  }, [onPick, lat, lon]);

  useEffect(() => {
    if (useVector || !tileUrl || !containerRef.current) return;

    const start = positionRef.current;
    const map = L.map(containerRef.current, {
      center: start ?? WORLD_CENTER,
      zoom: start ? PIN_ZOOM : WORLD_ZOOM,
      worldCopyJump: editable,
      // The map sits inside a scrolling page; wheel zoom would trap page scroll (the zoom control remains).
      scrollWheelZoom: false,
      ...(!editable && {
        dragging: false,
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

    const handleClick = (e: L.LeafletMouseEvent) => {
      const [pickLat, pickLon] = normalize(e.latlng.lat, e.latlng.lng);
      onPickRef.current?.(pickLat, pickLon);
    };
    if (editable) map.on("click", handleClick);

    return () => {
      map.off("click", handleClick);
      map.remove();
      mapRef.current = null;
      markerRef.current = null;
    };
  }, [useVector, tileUrl, attribution, editable]);

  const hasPin = hasPosition(lat, lon);
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !hasPin) return;
    const latLng: L.LatLngTuple = [lat as number, lon as number];

    let marker = markerRef.current;
    if (!marker) {
      marker = L.marker(latLng, {
        icon: createPinIcon(variant),
        draggable: editable,
        interactive: editable,
        keyboard: editable,
        title: editable ? pinTitle(variant) : undefined,
        alt: "",
      }).addTo(map);
      if (editable) {
        const pinned = marker;
        pinned.on("dragend", () => {
          const p = pinned.getLatLng();
          const [pickLat, pickLon] = normalize(p.lat, p.lng);
          onPickRef.current?.(pickLat, pickLon);
        });
      }
      markerRef.current = marker;
    } else {
      marker.setLatLng(latLng);
    }
    if (!map.getBounds().contains(latLng)) map.panTo(latLng);
  }, [useVector, hasPin, lat, lon, editable, variant, tileUrl, attribution]);

  // The context dots: drawn once the map exists, with the view fitted to them and the pin.
  const contextKey = contextPointsKey(contextPoints);
  useEffect(() => {
    const map = mapRef.current;
    if (useVector || !map || !contextKey || !hasPin) return;
    const points = contextKey.split(";").map((s) => s.split(",").map(Number) as L.LatLngTuple);
    const dots = points.map((p) =>
      L.marker(p, {
        icon: L.divIcon({ className: "", iconSize: [14, 14], iconAnchor: [7, 7], html: contextDotSvg() }),
        interactive: false,
        keyboard: false,
        alt: "",
      }).addTo(map),
    );
    map.fitBounds(L.latLngBounds([[lat as number, lon as number], ...points]), { padding: [30, 30], maxZoom: PIN_ZOOM });
    return () => dots.forEach((d) => d.remove());
    // The pin position is deliberately not a dependency: dragging it must not refit the view.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [useVector, contextKey, hasPin, tileUrl, attribution, editable]);

  // Removing the pin (cleared coordinates) drops the marker.
  useEffect(() => {
    if (hasPin) return;
    markerRef.current?.remove();
    markerRef.current = null;
  }, [hasPin]);

  return (
    <div
      // Underline the attribution links so axe's link-in-text-block passes (colour alone is not enough).
      className={`relative overflow-hidden [&_.leaflet-control-attribution_a]:underline! ${className}`}
    >
      {useVector ? (
        <Suspense fallback={null}>
          <VectorLocationCanvas
            styleUrl={vectorStyleUrl!}
            terrainUrl={vectorTerrainUrl}
            threeD={vectorThreeD}
            showTilt={showTilt}
            lat={lat}
            lon={lon}
            editable={editable}
            onPick={onPick}
            variant={variant}
            contextPoints={contextPoints}
            label={label}
            onUnavailable={onUnavailable}
          />
        </Suspense>
      ) : (
        <div
          ref={containerRef}
          role="region"
          aria-label={label}
          className={`h-full w-full ${editable ? "cursor-crosshair" : ""}`}
        />
      )}
    </div>
  );
}
