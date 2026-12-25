import { type useAssetListFilters } from "./useAssetListFilters";

type Filters = ReturnType<typeof useAssetListFilters>;

export type MenuItem = {
  key: string;
  label: string;
  meta?: string;
  boolean?: boolean;
  disabled?: boolean;
  active?: boolean;
  apply?: () => void;
};

export type MenuGroup = {
  label: string;
  items: MenuItem[];
};

// buildFilterMenuGroups is the "+ Filter" menu's content, shared with the
// phone filter sheet, which renders the same groups as collapsible sections.
export function buildFilterMenuGroups(filters: Filters): MenuGroup[] {
  const {
    mediaType, smartAvailable, hasAltitude, myUserID, tag, tagCounts, facetsData, updateFilters,
    myUploads, effectiveMyUploads, hasMetadataConflicts, editedNotExported, editOutdated, unlinkedOnly, undescribed,
  } = filters;
  const toggle = (key: "myUploads" | "hasMetadataConflicts" | "editedNotExported" | "editOutdated" | "undescribed", active: boolean, value: string | null) => {
    updateFilters({ [key]: active ? null : value });
  };
  const videoGroupOffered = (mediaType ?? "") !== "photo" && (mediaType ?? "") !== "audio" && (mediaType ?? "") !== "panorama";
  const flagOptions = facetsData?.flag ?? [];
  const pickCount = flagOptions.find((o) => o.value === "pick")?.count ?? 0;
  const rejectCount = flagOptions.find((o) => o.value === "reject")?.count ?? 0;
  const pickMeta =
    flagOptions.length > 0
      ? `${pickCount.toLocaleString()} picked · ${rejectCount.toLocaleString()} rejected`
      : undefined;

  return [
    {
      label: "Curation",
      items: [
        { key: "pick", label: "Pick/reject flag", meta: pickMeta },
        { key: "minRating", label: "Rating" },
        { key: "label", label: "Colour label" },
        { key: "published", label: "Publish state" },
        ...(smartAvailable ? [{ key: "minQuality", label: "Minimum quality" }] : []),
      ],
    },
    {
      label: "Camera",
      items: [
        { key: "cameraMake", label: "Camera make" },
        { key: "cameraModel", label: "Camera model" },
      ],
    },
    ...(videoGroupOffered
      ? [{
          label: "Video",
          items: [
            { key: "fps", label: "Frame rate" },
            { key: "hdr", label: "Dynamic range" },
            { key: "colorProfile", label: "Colour profile" },
          ],
        }]
      : []),
    ...(hasAltitude
      ? [{
          label: "Place",
          items: [{ key: "altitude", label: "Altitude range" }],
        }]
      : []),
    {
      label: "Library",
      items: [
        { key: "storageLocationId", label: "Storage location" },
        { key: "origin", label: "Origin" },
        { key: "device", label: "Device" },
        { key: "lifecycleState", label: "Lifecycle state" },
        { key: "graphStatus", label: "Graph status" },
        {
          key: "myUploads",
          label: "My uploads",
          boolean: true,
          disabled: myUserID === 0,
          active: effectiveMyUploads,
          apply: () => {
            if (myUserID === 0) return;
            updateFilters({ myUploads: myUploads ? null : "true" });
          },
        },
        // The old tag chip row lived in More filters; it stays reachable
        // from the menu while tags exist.
        ...(tagCounts.length > 0 || tag ? [{ key: "tag", label: "Tag" }] : []),
      ],
    },
    {
      label: "Needs attention",
      items: [
        {
          key: "hasMetadataConflicts",
          label: "Has metadata conflicts",
          boolean: true,
          active: hasMetadataConflicts,
          apply: () => toggle("hasMetadataConflicts", hasMetadataConflicts, "true"),
        },
        {
          key: "editedNotExported",
          label: "Edited not exported",
          boolean: true,
          active: editedNotExported,
          apply: () => toggle("editedNotExported", editedNotExported, "true"),
        },
        {
          key: "editOutdated",
          label: "Export outdated",
          boolean: true,
          active: editOutdated,
          apply: () => toggle("editOutdated", editOutdated, "true"),
        },
        {
          key: "unlinkedOnly",
          label: "Unlinked only",
          boolean: true,
          active: unlinkedOnly,
          apply: () => updateFilters(unlinkedOnly ? { unlinkedOnly: null } : { unlinkedOnly: "true", graphStatus: null }),
        },
        {
          key: "undescribed",
          label: "Undescribed only",
          boolean: true,
          active: undescribed,
          apply: () => toggle("undescribed", undescribed, "true"),
        },
      ],
    },
  ];
}
