import { useEffect, useRef } from "react";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import { addTileLayer } from "../lib/mapTiles";

interface LocationMapProps {
  tileUrl: string;
  attribution?: string;
  lat?: number | null;
  lon?: number | null;
  editable?: boolean;
  onPick?: (lat: number, lon: number) => void;
  /** Accessible name of the map region. */
  label: string;
  className: string;
  zoom?: number;
}

const WORLD_CENTER: L.LatLngTuple = [20, 0];
const WORLD_ZOOM = 2;
const PIN_ZOOM = 13;

function hasPosition(lat?: number | null, lon?: number | null): lat is number {
  return typeof lat === "number" && typeof lon === "number" && Number.isFinite(lat) && Number.isFinite(lon);
}

// Dragging or clicking past the antimeridian yields longitudes outside ±180.
function normalize(lat: number, lon: number): [number, number] {
  return [Math.max(-90, Math.min(90, lat)), ((((lon + 180) % 360) + 360) % 360) - 180];
}

function createPinIcon(): L.DivIcon {
  return L.divIcon({
    className: "",
    iconSize: [28, 36],
    iconAnchor: [14, 36],
    html: `<svg aria-hidden="true" width="28" height="36" viewBox="0 0 28 36" fill="none"><path d="M14 1C7 1 2 6.2 2 12.8 2 21.5 14 35 14 35s12-13.5 12-22.2C26 6.2 21 1 14 1Z" fill="#f97316" stroke="#9a3412" stroke-width="2"/><circle cx="14" cy="13" r="4.5" fill="#fff7ed"/></svg>`,
  });
}

export default function LocationMap({
  tileUrl,
  attribution,
  lat,
  lon,
  editable = false,
  onPick,
  label,
  className,
  zoom = PIN_ZOOM,
}: LocationMapProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const mapRef = useRef<L.Map | null>(null);
  const markerRef = useRef<L.Marker | null>(null);
  const onPickRef = useRef(onPick);
  const positionRef = useRef<[number, number] | null>(null);
  const zoomRef = useRef(zoom);
  // Declared before the map effect so it reads the current values when the map is created;
  // later position changes move only the pin.
  useEffect(() => {
    onPickRef.current = onPick;
    zoomRef.current = zoom;
    positionRef.current = hasPosition(lat, lon) ? [lat, lon as number] : null;
  }, [onPick, zoom, lat, lon]);

  useEffect(() => {
    if (!tileUrl || !containerRef.current) return;

    const start = positionRef.current;
    const map = L.map(containerRef.current, {
      center: start ?? WORLD_CENTER,
      zoom: start ? zoomRef.current : WORLD_ZOOM,
      worldCopyJump: editable,
      ...(!editable && {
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
  }, [tileUrl, attribution, editable]);

  const hasPin = hasPosition(lat, lon);
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !hasPin) return;
    const latLng: L.LatLngTuple = [lat as number, lon as number];

    let marker = markerRef.current;
    if (!marker) {
      marker = L.marker(latLng, {
        icon: createPinIcon(),
        draggable: editable,
        interactive: editable,
        keyboard: editable,
        title: editable ? "Location pin (drag to move)" : undefined,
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
  }, [hasPin, lat, lon, editable, tileUrl, attribution]);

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
      <div
        ref={containerRef}
        role="region"
        aria-label={label}
        className={`h-full w-full ${editable ? "cursor-crosshair" : ""}`}
      />
    </div>
  );
}
