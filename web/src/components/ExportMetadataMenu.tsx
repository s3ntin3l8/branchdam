import { useEffect, useId, useRef, useState } from "react";
import type { AssetQueryParams } from "../api/types";
import { MAX_EXPORT_SELECTION, metadataExportUrl, selectionFitsExport, type MetadataExportFormat } from "../lib/metadataExport";

interface ExportMetadataMenuProps {
  // filterQuery is the asset list's current filter, without paging: the
  // server exports every matching asset, not just the visible page.
  filterQuery: AssetQueryParams;
  // selectedIds is the current page selection. The menu offers it as a
  // second scope; with nothing selected those items are disabled.
  selectedIds: number[];
}

interface ExportItem {
  key: string;
  label: string;
  format: MetadataExportFormat;
  params: AssetQueryParams & { ids?: number[] };
  needsSelection: boolean;
}

const TOO_LARGE_MESSAGE = `At most ${MAX_EXPORT_SELECTION} selected assets can be exported at once; use the current filter for more.`;

// ExportMetadataMenu is the asset list's "Export metadata" menu: the current
// filter or the current selection, as CSV or as a ZIP of standalone XMP
// sidecars (GET /api/v1/export/metadata.csv and .zip). The items are plain
// links so the browser downloads the stream directly instead of the SPA
// buffering it in memory.
export default function ExportMetadataMenu({ filterQuery, selectedIds }: ExportMetadataMenuProps) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuId = useId();

  useEffect(() => {
    if (!open) return;
    const onPointer = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setOpen(false);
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

  const selection = selectedIds.length;
  const hasSelection = selection > 0;
  const tooLarge = hasSelection && !selectionFitsExport(selectedIds);
  const items: ExportItem[] = [
    { key: "filter-csv", label: "CSV — current filter", format: "csv", params: filterQuery, needsSelection: false },
    { key: "filter-zip", label: "XMP ZIP — current filter", format: "zip", params: filterQuery, needsSelection: false },
    {
      key: "selection-csv",
      label: `CSV — selected${hasSelection ? ` (${selection})` : ""}`,
      format: "csv",
      params: { ids: selectedIds },
      needsSelection: true,
    },
    {
      key: "selection-zip",
      label: `XMP ZIP — selected${hasSelection ? ` (${selection})` : ""}`,
      format: "zip",
      params: { ids: selectedIds },
      needsSelection: true,
    },
  ];

  const linkClass =
    "block px-3 py-1.5 text-xs text-neutral-200 hover:bg-neutral-800 focus:bg-neutral-800 focus:outline-none";
  const disabledClass = "block cursor-not-allowed px-3 py-1.5 text-xs text-neutral-500";

  return (
    <div ref={rootRef} className="relative">
      <button
        ref={triggerRef}
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        className="text-xs text-neutral-200 hover:text-neutral-100 border border-neutral-700 rounded px-2.5 py-1 bg-neutral-800 hover:bg-neutral-700"
      >
        Export metadata
      </button>
      {open && (
        <div
          id={menuId}
          role="menu"
          aria-label="Export metadata"
          className="absolute right-0 z-50 mt-1 w-56 overflow-hidden rounded border border-neutral-700 bg-neutral-900 py-1 shadow-lg"
        >
          <div className="px-3 py-1 text-[10px] font-semibold uppercase tracking-wider text-neutral-500">
            Current filter
          </div>
          {items
            .filter((item) => !item.needsSelection)
            .map((item) => (
              <a
                key={item.key}
                role="menuitem"
                href={metadataExportUrl(item.format, item.params)}
                download
                onClick={() => setOpen(false)}
                className={linkClass}
              >
                {item.label}
              </a>
            ))}
          <div className="mt-1 border-t border-neutral-800 px-3 py-1 text-[10px] font-semibold uppercase tracking-wider text-neutral-500">
            Selected assets
          </div>
          {items
            .filter((item) => item.needsSelection)
            .map((item) =>
              hasSelection && !tooLarge ? (
                <a
                  key={item.key}
                  role="menuitem"
                  href={metadataExportUrl(item.format, item.params)}
                  download
                  onClick={() => setOpen(false)}
                  className={linkClass}
                >
                  {item.label}
                </a>
              ) : (
                <span
                  key={item.key}
                  role="menuitem"
                  aria-disabled="true"
                  title={tooLarge ? TOO_LARGE_MESSAGE : "Select assets in the list first"}
                  className={disabledClass}
                >
                  {item.label}
                </span>
              ),
            )}
          {tooLarge && (
            <div className="px-3 py-1 text-[11px] text-neutral-400">{TOO_LARGE_MESSAGE}</div>
          )}
        </div>
      )}
    </div>
  );
}
