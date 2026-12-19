import { useEffect, useRef } from "react";
import type { Marker } from "maplibre-gl";
import { hasPosition, normalizePick, pinSvg, pinTitle, type PinVariant } from "../lib/locationPin";
import { useVectorMap, type MapLibreModule } from "./useVectorMap";
import VectorTiltButton from "./VectorTiltButton";

export interface VectorLocationCanvasProps {
  styleUrl: string;
  terrainUrl?: string;
  /** `map.threeD`: false hides the "3D" button. Default true. */
  threeD?: boolean;
  /** Shows the "3D" button on a read-only map too (the settings preview). */
  showTilt?: boolean;
  lat?: number | null;
  lon?: number | null;
  editable: boolean;
  onPick?: (lat: number, lon: number) => void;
  variant: PinVariant;
  label: string;
  onUnavailable: () => void;
}

const WORLD_CENTER: [number, number] = [0, 20];
const WORLD_ZOOM = 1;
// MapLibre zoom levels are one below Leaflet's (512 px tiles).
const PIN_ZOOM = 12;

// The location pin on MapLibre: the same pin, click-to-place and drag-to-move
// as the Leaflet map, saved through the same onPick.
export default function VectorLocationCanvas({
  styleUrl,
  terrainUrl,
  threeD = true,
  showTilt = false,
  lat,
  lon,
  editable,
  onPick,
  variant,
  label,
  onUnavailable,
}: VectorLocationCanvasProps) {
  const hasPin = hasPosition(lat, lon);
  const onPickRef = useRef(onPick);
  const modRef = useRef<MapLibreModule | null>(null);
  const markerRef = useRef<Marker | null>(null);
  useEffect(() => {
    onPickRef.current = onPick;
  }, [onPick, lat, lon]);

  const { containerRef, mapRef, ready, tilted, toggleTilt } = useVectorMap({
    styleUrl,
    terrainUrl,
    threeD,
    interactive: editable,
    // Like the Leaflet map, it sits in a scrolling page: the wheel scrolls the page and the zoom control zooms.
    scrollZoom: false,
    initialView: {
      center: hasPin ? [lon as number, lat as number] : WORLD_CENTER,
      zoom: hasPin ? PIN_ZOOM : WORLD_ZOOM,
    },
    onUnavailable,
    onLoad: (m, maplibre) => {
      modRef.current = maplibre;
      if (editable) {
        m.addControl(new maplibre.NavigationControl({ showCompass: false }), "top-right");
        m.on("click", (e) => {
          const [pickLat, pickLon] = normalizePick(e.lngLat.lat, e.lngLat.lng);
          onPickRef.current?.(pickLat, pickLon);
        });
      }
    },
  });

  // The pin follows the position; clearing the coordinates drops it.
  useEffect(() => {
    const m = mapRef.current;
    const maplibre = modRef.current;
    if (!ready || !m || !maplibre) {
      // The map is gone (new style): its markers went with it.
      markerRef.current = null;
      return;
    }
    if (!hasPin) {
      markerRef.current?.remove();
      markerRef.current = null;
      return;
    }
    const lngLat: [number, number] = [lon as number, lat as number];
    let marker = markerRef.current;
    if (!marker) {
      const element = document.createElement("div");
      element.innerHTML = pinSvg(variant);
      if (editable) {
        element.title = pinTitle(variant);
        element.style.cursor = "grab";
      }
      marker = new maplibre.Marker({ element, anchor: "bottom", draggable: editable }).setLngLat(lngLat).addTo(m);
      if (editable) {
        const pinned = marker;
        pinned.on("dragend", () => {
          const p = pinned.getLngLat();
          const [pickLat, pickLon] = normalizePick(p.lat, p.lng);
          onPickRef.current?.(pickLat, pickLon);
        });
      }
      markerRef.current = marker;
    } else {
      marker.setLngLat(lngLat);
    }
    if (!m.getBounds().contains(lngLat)) m.panTo(lngLat);
  }, [ready, hasPin, lat, lon, editable, variant, mapRef]);

  return (
    <>
      <div ref={containerRef} role="region" aria-label={label} className={`h-full w-full ${editable ? "cursor-crosshair" : ""}`} />
      {threeD && (editable || showTilt) && <VectorTiltButton tilted={tilted} disabled={!ready} onToggle={toggleTilt} />}
    </>
  );
}
