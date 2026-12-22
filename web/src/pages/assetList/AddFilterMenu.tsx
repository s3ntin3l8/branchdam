import { useEffect, useRef, useState } from "react";
import { type useAssetListFilters } from "./useAssetListFilters";

type Filters = ReturnType<typeof useAssetListFilters>;

type MenuItem = {
  key: string;
  label: string;
  boolean?: boolean;
  disabled?: boolean;
  active?: boolean;
  apply?: () => void;
};

type MenuGroup = {
  label: string;
  items: MenuItem[];
};

// AddFilterMenu is the "+ Filter" button and its searchable, grouped menu.
// Editable items hand their key to the caller, which adds/opens the chip's
// editor; boolean items apply at once with no editor.
export function AddFilterMenu({
  idPrefix,
  filters,
  onChoose,
}: {
  idPrefix: string;
  filters: Filters;
  onChoose: (key: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);

  const close = (returnFocus: boolean) => {
    setOpen(false);
    setQuery("");
    if (returnFocus) triggerRef.current?.focus();
  };

  useEffect(() => {
    if (!open) return;
    searchRef.current?.focus();
    const onPointer = (event: MouseEvent) => {
      if (rootRef.current && event.target instanceof Node && !rootRef.current.contains(event.target)) {
        setOpen(false);
        setQuery("");
      }
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        // The sticky toolbar also closes on Escape; this menu stops it first.
        event.stopPropagation();
        setOpen(false);
        setQuery("");
        triggerRef.current?.focus();
      }
    };
    document.addEventListener("mousedown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const {
    mediaType, smartAvailable, hasAltitude, myUserID, tag, tagCounts, updateFilters,
    myUploads, effectiveMyUploads, hasMetadataConflicts, editedNotExported, unlinkedOnly, undescribed,
  } = filters;
  const toggle = (key: "myUploads" | "hasMetadataConflicts" | "editedNotExported" | "undescribed", active: boolean, value: string | null) => {
    updateFilters({ [key]: active ? null : value });
  };
  const videoGroupOffered = (mediaType ?? "") !== "photo" && (mediaType ?? "") !== "audio" && (mediaType ?? "") !== "panorama";

  const groups: MenuGroup[] = [
    {
      label: "Curation",
      items: [
        // Pick/reject is not a list filter yet (no pick/reject query parameter
        // on the assets route); it joins Curation once that API exists.
        { key: "minRating", label: "Rating" },
        { key: "label", label: "Colour label" },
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

  const needle = query.trim().toLowerCase();
  const visibleGroups = groups
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => !needle || item.label.toLowerCase().includes(needle)),
    }))
    .filter((group) => group.items.length > 0);

  const chooseItem = (item: MenuItem) => {
    if (item.disabled) return;
    if (item.boolean) item.apply?.();
    else onChoose(item.key);
    close(false);
  };

  const onMenuKeyDown = (event: React.KeyboardEvent) => {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp" && event.key !== "Home" && event.key !== "End") return;
    const items = Array.from(
      menuRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not([disabled])') ?? [],
    );
    if (items.length === 0) return;
    event.preventDefault();
    if (event.key === "Home") {
      items[0].focus();
      return;
    }
    if (event.key === "End") {
      items[items.length - 1].focus();
      return;
    }
    const index = items.indexOf(document.activeElement as HTMLButtonElement);
    let next: number;
    if (index === -1) {
      next = event.key === "ArrowDown" ? 0 : items.length - 1;
    } else if (event.key === "ArrowDown") {
      next = (index + 1) % items.length;
    } else {
      next = (index - 1 + items.length) % items.length;
    }
    items[next].focus();
  };

  return (
    <div ref={rootRef} className="relative">
      <button
        ref={triggerRef}
        id={`${idPrefix}add-filter-button`}
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => {
          if (open) close(false);
          else setOpen(true);
        }}
        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
      >
        + Filter
      </button>
      {open && (
        <div
          id={`${idPrefix}add-filter-popover`}
          className="absolute left-0 z-50 mt-1 w-72 rounded border border-neutral-700 bg-neutral-900 p-2 text-xs shadow-lg"
          onKeyDown={onMenuKeyDown}
        >
          <input
            ref={searchRef}
            id={`${idPrefix}add-filter-search`}
            type="search"
            aria-label="Search filters"
            placeholder="Search filters…"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                const first = menuRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]:not([disabled])');
                if (first) first.click();
              }
            }}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:border-neutral-500 focus:outline-none"
          />
          {visibleGroups.length === 0 ? (
            <p className="px-2 py-3 text-neutral-500">No filters match.</p>
          ) : (
            <div ref={menuRef} role="menu" aria-label="Add filter" className="mt-2 max-h-80 overflow-y-auto">
              {visibleGroups.map((group) => (
                <div key={group.label} role="group" aria-label={group.label} className="mb-2 last:mb-0">
                  <div aria-hidden="true" className="px-2 pb-1 text-[11px] uppercase tracking-wide text-neutral-500">
                    {group.label}
                  </div>
                  {group.items.map((item) => (
                    <button
                      key={item.key}
                      type="button"
                      role="menuitem"
                      disabled={item.disabled}
                      title={item.disabled ? "Attribution isn't wired for this request" : undefined}
                      onClick={() => chooseItem(item)}
                      className="flex w-full items-center justify-between rounded px-2 py-1 text-left text-neutral-200 hover:bg-neutral-800 focus:bg-neutral-800 focus:outline-none disabled:cursor-not-allowed disabled:opacity-40"
                    >
                      <span>{item.label}</span>
                      {item.active && <span aria-hidden="true" className="text-indigo-300">✓</span>}
                    </button>
                  ))}
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
