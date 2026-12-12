import { useEffect, useId, useRef, useState } from "react";
import type { AssetColumn } from "../lib/assetColumns";

interface ColumnPickerProps {
  // The optional columns on offer, in table order.
  columns: AssetColumn[];
  visible: Set<string>;
  onChange: (id: string, show: boolean) => void;
  onReset: () => void;
}

// ColumnPicker is the asset list's "Columns" button and its checklist.
export default function ColumnPicker({ columns, visible, onChange, onReset }: ColumnPickerProps) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const panelId = useId();

  useEffect(() => {
    if (!open) return;
    const onPointer = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false);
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

  return (
    <div ref={rootRef} className="relative shrink-0">
      <button
        ref={triggerRef}
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700 hover:text-neutral-100"
      >
        Columns
      </button>
      {open && (
        <div
          id={panelId}
          role="group"
          aria-label="Visible columns"
          className="absolute right-0 z-50 mt-1 w-44 rounded border border-neutral-700 bg-neutral-900 py-1 shadow-lg"
        >
          {columns.map((c) => (
            <label key={c.id} className="flex cursor-pointer items-center gap-2 px-3 py-1.5 text-neutral-200 hover:bg-neutral-800">
              <input
                type="checkbox"
                checked={visible.has(c.id)}
                onChange={(e) => onChange(c.id, e.target.checked)}
                className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
              />
              {c.label}
            </label>
          ))}
          <div className="mt-1 border-t border-neutral-800 px-3 pt-1">
            <button type="button" onClick={onReset} className="py-1 text-indigo-300 hover:underline">
              Reset to default
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
