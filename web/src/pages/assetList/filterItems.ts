// Filter keys whose chip opens an editor popover (FilterChipEditor.tsx).
// Date chips open the DateFilter popover instead; boolean filters have no
// editor and are applied straight from the + Filter menu.
export const CHIP_EDITOR_LABELS: Record<string, string> = {
  pick: "Pick/reject flag",
  published: "Publish state",
  origin: "Origin",
  device: "Device",
  minRating: "Rating",
  label: "Colour label",
  minQuality: "Minimum quality",
  cameraMake: "Camera make",
  cameraModel: "Camera model",
  fps: "Frame rate",
  hdr: "Dynamic range",
  colorProfile: "Colour profile",
  altitude: "Altitude range",
  storageLocationId: "Storage location",
  lifecycleState: "Lifecycle state",
  graphStatus: "Graph status",
  tag: "Tag",
  mediaType: "Type",
  minDuration: "Min length",
  maxDuration: "Max length",
  location: "Place",
  person: "Person",
  search: "Search",
  smart: "Describe it",
};

const CHIP_EDITOR_KEYS = new Set(Object.keys(CHIP_EDITOR_LABELS));
export const DATE_CHIP_KEYS = new Set(["captured", "added"]);

export function hasChipEditor(key: string): boolean {
  return CHIP_EDITOR_KEYS.has(key);
}

export function isEditableChip(key: string): boolean {
  return CHIP_EDITOR_KEYS.has(key) || DATE_CHIP_KEYS.has(key);
}

// Canonical chip order, matching the order useAssetListFilters builds its
// activeFilters in. A draft chip (opened from + Filter before any value is
// set) is placed at its final position, so the first value that turns it
// active updates the same mounted chip and editor instead of remounting them.
export const FILTER_CHIP_ORDER = [
  "search",
  "smart",
  "mediaType",
  "minDuration",
  "maxDuration",
  "captured",
  "added",
  "location",
  "person",
  "tag",
  "cameraMake",
  "cameraModel",
  "graphStatus",
  "lifecycleState",
  "storageLocationId",
  "pick",
  "published",
  "origin",
  "device",
  "minRating",
  "label",
  "fps",
  "hdr",
  "colorProfile",
  "orientation",
  "minQuality",
  "altitude",
  "hasMetadataConflicts",
  "editedNotExported",
  "final",
  "editOutdated",
  "unlinkedOnly",
  "includeCompanions",
  "undescribed",
  "myUploads",
  "uploadedByUserId",
] as const;

const chipOrder = new Map<string, number>(FILTER_CHIP_ORDER.map((key, index) => [key, index]));

export function filterChipOrder(key: string): number {
  return chipOrder.get(key) ?? FILTER_CHIP_ORDER.length;
}
