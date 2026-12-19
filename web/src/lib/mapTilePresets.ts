import type { MapConfig } from "../api/types";
import type { ThemeResolved } from "../hooks/useTheme";

// A built-in raster tile provider the Map settings can fill `map.tileUrl`
// (and `map.attribution`) from. Hosts with a "{s}" subdomain are allowed by
// the server's validator; its CSP expands "{s}" to a-d.
export interface MapTilePreset {
  id: string;
  label: string;
  url: string;
  attribution: string;
  // One line on the provider's usage terms, shown next to the picker.
  terms: string;
}

export const CUSTOM_PRESET_ID = "custom";

export const MAP_TILE_PRESETS: readonly MapTilePreset[] = [
  {
    id: "osm",
    label: "OpenStreetMap standard",
    url: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
    attribution: "© OpenStreetMap contributors",
    terms:
      "Free for light use under the OpenStreetMap tile usage policy (no bulk downloading, a valid Referer is required). Attribution required.",
  },
  {
    id: "carto-positron",
    label: "CARTO Positron (light)",
    url: "https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png",
    attribution: "© OpenStreetMap contributors © CARTO",
    terms:
      "CARTO basemaps are free for non-commercial use with attribution; commercial use needs a CARTO licence.",
  },
  {
    id: "carto-voyager",
    label: "CARTO Voyager",
    url: "https://{s}.basemaps.cartocdn.com/rastertiles/voyager/{z}/{x}/{y}.png",
    attribution: "© OpenStreetMap contributors © CARTO",
    terms:
      "CARTO basemaps are free for non-commercial use with attribution; commercial use needs a CARTO licence.",
  },
  {
    id: "carto-dark-matter",
    label: "CARTO Dark Matter",
    url: "https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}.png",
    attribution: "© OpenStreetMap contributors © CARTO",
    terms:
      "CARTO basemaps are free for non-commercial use with attribution; commercial use needs a CARTO licence.",
  },
  {
    id: "opentopomap",
    label: "OpenTopoMap",
    url: "https://{s}.tile.opentopomap.org/{z}/{x}/{y}.png",
    attribution: "Map data © OpenStreetMap contributors, SRTM | Map style © OpenTopoMap (CC-BY-SA)",
    terms:
      "Free under CC-BY-SA with attribution; the service asks for moderate use and has no tiles beyond zoom 17.",
  },
];

// The preset whose URL is `tileUrl`, or Custom when none matches.
export function presetForUrl(tileUrl: string): MapTilePreset | null {
  return MAP_TILE_PRESETS.find((p) => p.url === tileUrl) ?? null;
}

// The tile URL for the active theme: the dark URL only in dark theme and
// only when one is set.
export function tileUrlForTheme(map: Pick<MapConfig, "tileUrl" | "tileUrlDark"> | undefined, theme: ThemeResolved): string {
  if (!map) return "";
  return theme === "dark" && map.tileUrlDark ? map.tileUrlDark : map.tileUrl;
}
