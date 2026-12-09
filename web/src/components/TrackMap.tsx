import { useEffect, useRef } from "react";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import type { AssetTrackGeoJSON } from "../api/types";

interface TrackMapProps {
  tileUrl: string;
  attribution?: string;
  track?: AssetTrackGeoJSON;
  label: string;
  className: string;
  interactive?: boolean;
  onReady?: (map: L.Map) => () => void;
}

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

export default function TrackMap({
  tileUrl,
  attribution,
  track,
  label,
  className,
  interactive = false,
  onReady,
}: TrackMapProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const mapRef = useRef<L.Map | null>(null);

  useEffect(() => {
    if (!tileUrl || !containerRef.current) return;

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
    L.tileLayer(tileUrl, {
      attribution,
      maxZoom: 19,
      // OpenStreetMap requires a Referer. Send the site origin while
      // preserving the app's no-referrer policy for other requests.
      referrerPolicy: "origin",
    }).addTo(map);
    mapRef.current = map;
    const cleanup = onReady?.(map);

    return () => {
      cleanup?.();
      map.remove();
      mapRef.current = null;
    };
  }, [tileUrl, attribution, interactive, onReady]);

  useEffect(() => {
    const map = mapRef.current;
    if (!map || !track?.features.length) return;

    const layer = L.layerGroup().addTo(map);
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
    return () => {
      layer.remove();
    };
  }, [track, tileUrl, attribution, interactive, onReady]);

  return <div ref={containerRef} role="region" aria-label={label} className={className} />;
}
