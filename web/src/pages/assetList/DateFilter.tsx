import { useEffect, useRef, useState } from "react";
import {
  DATE_PRESETS,
  dateButtonLabel,
  localDayFromInstant,
  presetRange,
  type DateFilterMode,
  type DatePreset,
} from "./dateRange";

// DateFilter replaces the four date inputs with one Date button and an
// accessible popover: Captured/Added switch, presets, a custom From/To
// range and Clear. The URL keeps its existing capturedFrom/capturedTo or
// addedFrom/addedTo days (YYYY-MM-DD); switching moves the range across.
export function DateFilter({
  idPrefix,
  capturedFrom,
  capturedTo,
  addedFromDay,
  addedToDay,
  addedFromRaw,
  addedToRaw,
  openRequest = 0,
  inline = false,
  updateFilters,
}: {
  idPrefix: string;
  capturedFrom: string;
  capturedTo: string;
  addedFromDay: string;
  addedToDay: string;
  addedFromRaw: string;
  addedToRaw: string;
  openRequest?: number;
  // inline renders the controls directly (phone filter sheet) instead of a
  // Date button + popover.
  inline?: boolean;
  updateFilters: (updates: Record<string, string | null>) => void;
}) {
  const [open, setOpen] = useState(false);
  const [handledRequest, setHandledRequest] = useState(0);
  const [modeOverride, setModeOverride] = useState<DateFilterMode | null>(null);
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);
  const dialogId = `${idPrefix}date-filter-dialog`;
  const fromId = `${idPrefix}date-from-filter`;
  const toId = `${idPrefix}date-to-filter`;

  // A chip click asks this popover to open (the counter lets repeated asks
  // fire even when it was closed in between).
  if (openRequest !== handledRequest) {
    setHandledRequest(openRequest);
    if (openRequest !== 0) setOpen(true);
  }

  // Latest ingest writes instants, not days: keep them representable so the
  // button shows the range and switching can move it to the local day.
  const addedFromValue = addedFromDay || (addedFromRaw ? localDayFromInstant(addedFromRaw) : "");
  const addedToValue = addedToDay || (addedToRaw ? localDayFromInstant(addedToRaw) : "");
  const hasCaptured = Boolean(capturedFrom || capturedTo);
  const hasAdded = Boolean(addedFromRaw || addedToRaw || addedFromDay || addedToDay);
  const mode: DateFilterMode = modeOverride ?? (hasAdded && !hasCaptured ? "added" : "captured");
  const activeFrom = mode === "added" ? addedFromValue : capturedFrom;
  const activeTo = mode === "added" ? addedToValue : capturedTo;
  const display = dateButtonLabel(mode, activeFrom, activeTo);
  const hasAnyDate = hasCaptured || hasAdded;

  const close = (returnFocus: boolean) => {
    setOpen(false);
    setModeOverride(null);
    if (returnFocus) triggerRef.current?.focus();
  };

  useEffect(() => {
    if (!open || inline) return;
    dialogRef.current?.focus();
    const onPointer = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
        setModeOverride(null);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        // The sticky toolbar also closes on Escape; this one stops here.
        e.stopPropagation();
        setOpen(false);
        setModeOverride(null);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener("mousedown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, inline]);

  // One date filter is active at a time: writing the chosen field clears
  // the other pair so both never silently filter the list.
  const setActiveRange = (from: string, to: string) => {
    if (mode === "added") {
      updateFilters({
        capturedFrom: null,
        capturedTo: null,
        addedFrom: from || null,
        addedTo: to || null,
      });
    } else {
      updateFilters({
        addedFrom: null,
        addedTo: null,
        capturedFrom: from || null,
        capturedTo: to || null,
      });
    }
  };

  const switchMode = (next: DateFilterMode) => {
    if (next === mode) return;
    setModeOverride(next);
    if (next === "added") {
      if (capturedFrom || capturedTo) {
        updateFilters({
          capturedFrom: null,
          capturedTo: null,
          addedFrom: capturedFrom || null,
          addedTo: capturedTo || null,
        });
      }
    } else if (addedFromValue || addedToValue) {
      updateFilters({
        addedFrom: null,
        addedTo: null,
        capturedFrom: addedFromValue || null,
        capturedTo: addedToValue || null,
      });
    }
  };

  const applyPreset = (preset: DatePreset) => {
    const { from, to } = presetRange(preset);
    setActiveRange(from, to);
  };

  const clear = () => {
    if (!hasAnyDate) return;
    updateFilters({ capturedFrom: null, capturedTo: null, addedFrom: null, addedTo: null });
  };

  const inputClass =
    "w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500";

  const fields = (
    <>
      <div role="group" aria-label="Date field" className="mb-3 inline-flex rounded border border-neutral-700 bg-neutral-800 p-0.5">
        {(
          [
            ["captured", "Captured"],
            ["added", "Added"],
          ] as const
        ).map(([value, label]) => (
          <button
            key={value}
            type="button"
            aria-pressed={mode === value}
            onClick={() => switchMode(value)}
            className={`rounded px-2.5 py-1 focus-visible:outline focus-visible:outline-indigo-400 ${
              mode === value ? "bg-indigo-950 text-indigo-300" : "text-neutral-300 hover:bg-neutral-700"
            }`}
          >
            {label}
          </button>
        ))}
      </div>
      <div role="group" aria-label="Presets" className="mb-3 grid grid-cols-2 gap-1">
        {DATE_PRESETS.map(({ id, label }) => (
          <button
            key={id}
            type="button"
            onClick={() => applyPreset(id)}
            className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-left text-neutral-200 hover:bg-neutral-700"
          >
            {label}
          </button>
        ))}
      </div>
      <div className="flex gap-2">
        <div className="min-w-0 flex-1">
          <label htmlFor={fromId} className="block text-neutral-400 mb-1">From</label>
          <input
            id={fromId}
            type="date"
            value={activeFrom}
            max={activeTo || undefined}
            onChange={(e) => setActiveRange(e.target.value, activeTo)}
            className={inputClass}
          />
        </div>
        <div className="min-w-0 flex-1">
          <label htmlFor={toId} className="block text-neutral-400 mb-1">To</label>
          <input
            id={toId}
            type="date"
            value={activeTo}
            min={activeFrom || undefined}
            onChange={(e) => setActiveRange(activeFrom, e.target.value)}
            className={inputClass}
          />
        </div>
      </div>
      <div className="mt-3 flex justify-end">
        <button
          type="button"
          onClick={clear}
          className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700"
        >
          Clear
        </button>
      </div>
    </>
  );

  if (inline) {
    return (
      <div role="group" aria-label="Date">
        <div className="mb-1 text-neutral-400">Date</div>
        {fields}
      </div>
    );
  }

  return (
    <div ref={rootRef} className="relative">
      <span className="block text-neutral-400 mb-1">Date</span>
      <button
        ref={triggerRef}
        id={`${idPrefix}date-filter`}
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? dialogId : undefined}
        onClick={() => {
          if (open) close(false);
          else setOpen(true);
        }}
        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
      >
        {display}
      </button>
      {open && (
        <div
          ref={dialogRef}
          id={dialogId}
          role="dialog"
          aria-label="Date filter"
          tabIndex={-1}
          className="absolute left-0 z-50 mt-1 w-72 rounded border border-neutral-700 bg-neutral-900 p-3 shadow-lg focus:outline-none"
        >
          {fields}
        </div>
      )}
    </div>
  );
}
