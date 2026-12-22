export type FilterKey =
  | "q"
  | "smart"
  | "mediaType"
  | "minDuration"
  | "maxDuration"
  | "captured"
  | "added"
  | "location"
  | "person"
  | "orientation"
  | "tag"
  | "minRating"
  | "label"
  | "minQuality"
  | "cameraMake"
  | "cameraModel"
  | "fps"
  | "hdr"
  | "colorProfile"
  | "altitude"
  | "storageLocationId"
  | "lifecycleState"
  | "graphStatus"
  | "myUploads"
  | "hasMetadataConflicts"
  | "editedNotExported"
  | "unlinkedOnly"
  | "undescribed"
  | "includeCompanions"
  | "uploadedByUserId";

export interface FilterMenuItem {
  key: FilterKey;
  label: string;
  chipLabel: string;
  isBoolean: boolean;
  /** URL params set to "true" when a boolean item is chosen from + Filter. */
  applyUpdates?: Record<string, string | null>;
}

export interface FilterMenuGroup {
  name: string;
  items: FilterMenuItem[];
}

export const VIDEO_TYPES = new Set(["", "video", "timelapse"]);

export function isVideoType(mediaType: string | undefined): boolean {
  return VIDEO_TYPES.has(mediaType ?? "");
}

export function buildFilterGroups({
  mediaType,
  hasAltitude,
  smartAvailable,
  minQuality,
}: {
  mediaType: string | undefined;
  hasAltitude: boolean;
  smartAvailable: boolean;
  minQuality: number | undefined;
}): FilterMenuGroup[] {
  const curation: FilterMenuItem[] = [
    { key: "tag", label: "Pick/reject flag", chipLabel: "Flag", isBoolean: false },
    { key: "minRating", label: "Rating (at least N stars)", chipLabel: "Rating", isBoolean: false },
    { key: "label", label: "Colour label", chipLabel: "Colour label", isBoolean: false },
  ];
  if (smartAvailable || minQuality !== undefined) {
    curation.push({ key: "minQuality", label: "Minimum quality", chipLabel: "Quality", isBoolean: false });
  }

  const groups: FilterMenuGroup[] = [
    { name: "Curation", items: curation },
    {
      name: "Camera",
      items: [
        { key: "cameraMake", label: "Camera make", chipLabel: "Make", isBoolean: false },
        { key: "cameraModel", label: "Camera model", chipLabel: "Camera", isBoolean: false },
      ],
    },
  ];

  if (isVideoType(mediaType)) {
    groups.push({
      name: "Video",
      items: [
        { key: "fps", label: "Frame rate", chipLabel: "Frame rate", isBoolean: false },
        { key: "hdr", label: "Dynamic range", chipLabel: "Dynamic range", isBoolean: false },
        { key: "colorProfile", label: "Colour profile", chipLabel: "Colour profile", isBoolean: false },
      ],
    });
  }

  if (hasAltitude) {
    groups.push({
      name: "Place",
      items: [
        { key: "altitude", label: "Altitude range (min/max metres)", chipLabel: "Altitude", isBoolean: false },
      ],
    });
  }

  groups.push(
    {
      name: "Library",
      items: [
        { key: "storageLocationId", label: "Storage location", chipLabel: "Storage", isBoolean: false },
        { key: "lifecycleState", label: "Lifecycle state", chipLabel: "Lifecycle", isBoolean: false },
        { key: "graphStatus", label: "Graph status", chipLabel: "Graph status", isBoolean: false },
        {
          key: "myUploads",
          label: "My uploads",
          chipLabel: "My uploads",
          isBoolean: true,
          applyUpdates: { myUploads: "true" },
        },
      ],
    },
    {
      name: "Needs attention",
      items: [
        {
          key: "hasMetadataConflicts",
          label: "Has metadata conflicts",
          chipLabel: "Has metadata conflicts",
          isBoolean: true,
          applyUpdates: { hasMetadataConflicts: "true" },
        },
        {
          key: "editedNotExported",
          label: "Edited not exported",
          chipLabel: "Edited, not exported",
          isBoolean: true,
          applyUpdates: { editedNotExported: "true" },
        },
        {
          key: "unlinkedOnly",
          label: "Unlinked only",
          chipLabel: "Unlinked only",
          isBoolean: true,
          applyUpdates: { unlinkedOnly: "true", graphStatus: null },
        },
        {
          key: "undescribed",
          label: "Undescribed only",
          chipLabel: "Undescribed",
          isBoolean: true,
          applyUpdates: { undescribed: "true" },
        },
      ],
    },
  );

  return groups;
}

export function chipLabelForKey(key: FilterKey, groups: FilterMenuGroup[]): string {
  for (const group of groups) {
    for (const item of group.items) {
      if (item.key === key) return item.chipLabel;
    }
  }
  return key;
}
