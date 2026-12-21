// Filter keys whose chip opens an editor popover (FilterChipEditor.tsx).
// Date chips open the DateFilter popover instead; boolean filters have no
// editor and are applied straight from the + Filter menu.
export const CHIP_EDITOR_LABELS: Record<string, string> = {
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
  location: "Location",
  person: "Person",
  search: "Search",
  smart: "Describe it",
};

export const CHIP_EDITOR_KEYS = new Set(Object.keys(CHIP_EDITOR_LABELS));
export const DATE_CHIP_KEYS = new Set(["captured", "added"]);

export function hasChipEditor(key: string): boolean {
  return CHIP_EDITOR_KEYS.has(key);
}

export function isEditableChip(key: string): boolean {
  return CHIP_EDITOR_KEYS.has(key) || DATE_CHIP_KEYS.has(key);
}
