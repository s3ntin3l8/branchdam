import L from "leaflet";

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

// Shared tile layer for every Leaflet map in the SPA (TrackMap, LocationMap).
export function addTileLayer(map: L.Map, tileUrl: string, attribution?: string): L.TileLayer {
  return L.tileLayer(tileUrl, {
    attribution: attribution === undefined ? undefined : escapeHtml(attribution),
    maxZoom: 19,
    // OpenStreetMap requires a Referer. Send the site origin while
    // preserving the app's no-referrer policy for other requests.
    referrerPolicy: "origin",
  }).addTo(map);
}
