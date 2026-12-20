// The Settings page list: one entry per route under /settings/<id>, in sidebar
// order. internal/settings/web_groups_test.go parses the two literals below
// out of this file, so keep them literal.

export interface SettingsCategory {
  id: string;
  label: string;
  // The sidebar group the page sits under.
  section: string;
}

export const SETTINGS_SECTIONS = ["Personal", "Library", "Intelligence", "Display defaults", "System"] as const;

// The only page a non-admin can use (the theme is per-browser).
export const PERSONAL_PAGE_ID = "appearance";

export const CATEGORIES: SettingsCategory[] = [
  { id: "appearance", label: "Appearance", section: "Personal" },
  { id: "ingest", label: "Ingest & naming", section: "Library" },
  { id: "cameras", label: "Cameras & time", section: "Library" },
  { id: "metadata", label: "Metadata & lineage", section: "Library" },
  { id: "places", label: "Places", section: "Library" },
  { id: "tag-rules", label: "Tag rules", section: "Library" },
  { id: "intelligence", label: "Overview", section: "Intelligence" },
  { id: "faces", label: "Faces", section: "Intelligence" },
  { id: "smart-search", label: "Smart search", section: "Intelligence" },
  { id: "transcription", label: "Transcription", section: "Intelligence" },
  { id: "ocr", label: "On-screen text", section: "Intelligence" },
  { id: "llm", label: "LLM & summaries", section: "Intelligence" },
  { id: "asset-list", label: "Asset list", section: "Display defaults" },
  { id: "map", label: "Map", section: "Display defaults" },
  { id: "server", label: "Server", section: "System" },
  { id: "access", label: "Access & security", section: "System" },
  { id: "connections", label: "Connections", section: "System" },
  { id: "processing", label: "Processing & performance", section: "System" },
  { id: "retention", label: "Storage & retention", section: "System" },
];

// Each registry group name and the page that renders it. A group missing
// here falls back to the "server" page and logs a warning.
export const GROUP_TO_CATEGORY: Record<string, string> = {
  Naming: "ingest",
  "Cameras & time": "cameras",
  "Metadata & lineage": "metadata",
  Faces: "faces",
  "Smart search": "smart-search",
  Transcription: "transcription",
  OCR: "ocr",
  LLM: "llm",
  "Asset list": "asset-list",
  Map: "map",
  Server: "server",
  HTTP: "server",
  Authorization: "access",
  Agent: "access",
  Immich: "connections",
  "Path Resolution": "connections",
  "Hashing & indexing": "processing",
  Thumbnails: "processing",
  "Trash & Retention": "retention",
  Pruning: "retention",
};

export const FALLBACK_PAGE_ID = "server";

// Old single-page anchors (/settings#<id>) and the page that now holds them.
export const LEGACY_HASH_TO_PAGE: Record<string, string> = {
  server: "server",
  workers: "cameras",
  integrations: "connections",
  security: "access",
  places: "places",
  "tag-rules": "tag-rules",
  maintenance: "ingest",
  appearance: "appearance",
};

// Registry keys with a dedicated editor; they never render as a plain field
// row in their group card.
export const DEDICATED_KEYS = new Set(["pathRewrites", "cameraClockOffsets", "cameraTimezones", "cameraNames"]);

// Registry keys MapSettings renders by hand, with no `field-row-<key>` row.
const HAND_RENDERED_KEYS = new Set(["map.enabled", "map.renderer", "map.threeD", "map.mapboxToken", "map.mapboxStyleUrl"]);

// hasFieldRow reports whether a registry key renders a `field-row-<key>` row
// that the filter can scroll to and focus.
export function hasFieldRow(key: string): boolean {
  return !DEDICATED_KEYS.has(key) && !HAND_RENDERED_KEYS.has(key);
}
