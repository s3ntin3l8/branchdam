import { useEffect, useRef } from "react";
import { CHIP_EDITOR_LABELS } from "./filterItems";
import { FilterField } from "./FilterField";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

// FilterChipEditor is the popover a chip opens for one filter. Esc closes it
// and returns focus to the chip, an outside click closes it, and the chip's
// own ✕ removes the filter. The controls themselves live in FilterField so
// the phone filter sheet can list the same editors inline.
export function FilterChipEditor({
  idPrefix,
  editorKey,
  anchorId,
  filters,
  search,
  onTypeChange,
  onClose,
}: {
  idPrefix: string;
  editorKey: string;
  anchorId: string;
  filters: Filters;
  search: SearchBox;
  onTypeChange: (value: string) => void;
  onClose: (returnFocus: boolean) => void;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const label = CHIP_EDITOR_LABELS[editorKey] ?? editorKey;

  useEffect(() => {
    // Child pickers auto-focus their search input in passive effects, which run
    // before the parent's effect; leave focus inside the dialog if already there.
    if (!dialogRef.current?.contains(document.activeElement)) {
      dialogRef.current?.focus();
    }
  }, []);

  useEffect(() => {
    const onPointer = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (!target) return;
      if (dialogRef.current?.contains(target)) return;
      const anchor = document.getElementById(anchorId);
      if (anchor?.contains(target)) return;
      onClose(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        // The sticky toolbar also closes on Escape; this one stops here.
        event.stopPropagation();
        onClose(true);
      }
    };
    document.addEventListener("mousedown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [anchorId, onClose]);

  return (
    <div
      ref={dialogRef}
      role="dialog"
      aria-label={`${label} filter`}
      tabIndex={-1}
      className="absolute left-0 top-full z-50 mt-1 w-64 rounded border border-neutral-700 bg-neutral-900 p-3 text-xs shadow-lg focus:outline-none"
    >
      <FilterField
        idPrefix={idPrefix}
        editorKey={editorKey}
        filters={filters}
        search={search}
        onTypeChange={onTypeChange}
        onClose={onClose}
      />
    </div>
  );
}
