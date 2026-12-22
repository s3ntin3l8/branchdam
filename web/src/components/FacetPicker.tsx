import { useEffect, useId, useMemo, useRef, useState } from "react";

export interface FacetPickerOption {
  value: string;
  label: string;
  count?: number;
}

export interface FacetPickerProps {
  id: string;
  label: string;
  placeholder?: string;
  searchPlaceholder?: string;
  options: FacetPickerOption[];
  selected: string[];
  onChange: (next: string[]) => void;
  // Render search input and listbox directly in place (chip editor popover /
  // mobile filter sheet) instead of behind a trigger button.
  inline?: boolean;
  // Focus the search input on mount in inline mode (true for chip editor
  // popovers, false when listed inline inside a sheet).
  autoFocus?: boolean;
  // Called on Escape in inline mode so a wrapping popover can close and
  // return focus to its anchor.
  onClose?: (returnFocus: boolean) => void;
  // Keep 0-count options visible instead of hiding them (used for fixed
  // lifecycle states like ARCHIVED/TRASHED that the server facet omits).
  showZeroCounts?: boolean;
  emptyLabel?: string;
  disabled?: boolean;
  className?: string;
}

const VIRTUALIZE_THRESHOLD = 200;
const ROW_HEIGHT = 28;
const LIST_MAX_HEIGHT = 224;
const OVERSCAN = 6;

// formatFacetValues joins up to two labels and summarises the rest as "+N".
export function formatFacetValues(values: string[], labelFor?: (value: string) => string): string {
  const labels = values.map((v) => (labelFor ? labelFor(v) : v));
  if (labels.length <= 2) return labels.join(", ");
  return `${labels.slice(0, 2).join(", ")} +${labels.length - 2}`;
}

export function FacetPicker({
  id,
  label,
  placeholder,
  searchPlaceholder,
  options,
  selected,
  onChange,
  inline = false,
  autoFocus = true,
  onClose,
  showZeroCounts = false,
  emptyLabel = "No matches",
  disabled = false,
  className = "",
}: FacetPickerProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(-1);
  const [scrollTop, setScrollTop] = useState(0);

  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const optionRefs = useRef<Map<number, HTMLDivElement>>(new Map());
  const reactId = useId();
  const labelId = `${id}-label`;
  const searchId = `${id}-search`;
  const listboxId = `${id}-listbox`;

  const selectedSet = useMemo(() => new Set(selected), [selected]);

  const optionByValue = useMemo(() => {
    const map = new Map<string, FacetPickerOption>();
    for (const opt of options) {
      map.set(opt.value, opt);
    }
    return map;
  }, [options]);

  const visibleOptions = useMemo(() => {
    const needle = query.trim().toLowerCase();
    const matches = (opt: FacetPickerOption) =>
      !needle || opt.label.toLowerCase().includes(needle) || opt.value.toLowerCase().includes(needle);

    const selectedItems: FacetPickerOption[] = [];
    for (const val of selected) {
      const existing = optionByValue.get(val);
      const opt: FacetPickerOption = existing ?? { value: val, label: val, count: 0 };
      if (matches(opt)) {
        selectedItems.push(opt);
      }
    }

    const unselectedItems: FacetPickerOption[] = [];
    for (const opt of options) {
      if (selectedSet.has(opt.value)) continue;
      if (!showZeroCounts && opt.count !== undefined && opt.count <= 0) continue;
      if (matches(opt)) {
        unselectedItems.push(opt);
      }
    }

    return [...selectedItems, ...unselectedItems];
  }, [options, optionByValue, selected, selectedSet, query, showZeroCounts]);

  const virtualized = visibleOptions.length > VIRTUALIZE_THRESHOLD;
  const effectiveActiveIndex =
    visibleOptions.length === 0 ? -1 : activeIndex >= visibleOptions.length ? visibleOptions.length - 1 : activeIndex;

  const closePopover = (returnFocus: boolean) => {
    setOpen(false);
    setQuery("");
    setActiveIndex(-1);
    setScrollTop(0);
    if (returnFocus) triggerRef.current?.focus();
  };

  useEffect(() => {
    if (inline || !open) return;
    searchRef.current?.focus();
    const onPointerDown = (event: MouseEvent) => {
      if (rootRef.current && event.target instanceof Node && !rootRef.current.contains(event.target)) {
        setOpen(false);
        setQuery("");
        setActiveIndex(-1);
        setScrollTop(0);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        closePopover(true);
      }
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [inline, open]);

  useEffect(() => {
    if (!inline || !autoFocus) return;
    searchRef.current?.focus();
  }, [inline, autoFocus]);

  const scrollOptionIntoView = (index: number) => {
    const container = listRef.current;
    if (!container || index < 0) return;
    if (virtualized) {
      const top = index * ROW_HEIGHT;
      const bottom = top + ROW_HEIGHT;
      if (top < container.scrollTop) {
        container.scrollTop = top;
      } else if (bottom > container.scrollTop + LIST_MAX_HEIGHT) {
        container.scrollTop = bottom - LIST_MAX_HEIGHT;
      }
    } else {
      const el = optionRefs.current.get(index);
      if (el && typeof el.scrollIntoView === "function") {
        el.scrollIntoView({ block: "nearest" });
      }
    }
  };

  const toggleValue = (value: string) => {
    if (disabled) return;
    if (selectedSet.has(value)) {
      onChange(selected.filter((v) => v !== value));
    } else {
      onChange([...selected, value]);
    }
  };

  const moveActive = (delta: number, focusOption = false) => {
    if (visibleOptions.length === 0) return;
    const base = effectiveActiveIndex === -1 ? (delta > 0 ? -1 : 0) : effectiveActiveIndex;
    const next = (base + delta + visibleOptions.length) % visibleOptions.length;
    setActiveIndex(next);
    scrollOptionIntoView(next);
    if (focusOption) {
      requestAnimationFrame(() => optionRefs.current.get(next)?.focus());
    }
  };

  const handleEscape = (event: React.KeyboardEvent) => {
    if (inline && !onClose) return;
    event.preventDefault();
    event.stopPropagation();
    if (inline) {
      onClose?.(true);
    } else {
      closePopover(true);
    }
  };

  const onSearchKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      moveActive(1, false);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      moveActive(-1, false);
    } else if (event.key === "Enter") {
      event.preventDefault();
      if (effectiveActiveIndex >= 0 && effectiveActiveIndex < visibleOptions.length) {
        toggleValue(visibleOptions[effectiveActiveIndex].value);
      } else if (visibleOptions.length === 1) {
        toggleValue(visibleOptions[0].value);
      }
    } else if (event.key === "Escape") {
      handleEscape(event);
    }
  };

  const onOptionKeyDown = (event: React.KeyboardEvent<HTMLDivElement>, index: number, value: string) => {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      moveActive(1, true);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      moveActive(-1, true);
    } else if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      setActiveIndex(index);
      toggleValue(value);
    } else if (event.key === "Escape") {
      handleEscape(event);
    }
  };

  const startIndex = virtualized ? Math.max(0, Math.floor(scrollTop / ROW_HEIGHT) - OVERSCAN) : 0;
  const endIndex = virtualized
    ? Math.min(visibleOptions.length, Math.ceil((scrollTop + LIST_MAX_HEIGHT) / ROW_HEIGHT) + OVERSCAN)
    : visibleOptions.length;
  const renderedOptions = visibleOptions.slice(startIndex, endIndex);
  const optionIdFor = (index: number) => `${id}-opt-${reactId}-${index}`;
  const activeOptionId =
    effectiveActiveIndex >= 0 && effectiveActiveIndex < visibleOptions.length
      ? optionIdFor(effectiveActiveIndex)
      : undefined;

  const renderRow = (opt: FacetPickerOption, index: number) => {
    const isSelected = selectedSet.has(opt.value);
    const isActive = index === effectiveActiveIndex;
    return (
      <div
        key={opt.value}
        ref={(el) => {
          if (el) optionRefs.current.set(index, el);
          else optionRefs.current.delete(index);
        }}
        id={optionIdFor(index)}
        role="option"
        aria-selected={isSelected}
        aria-setsize={virtualized ? visibleOptions.length : undefined}
        aria-posinset={virtualized ? index + 1 : undefined}
        tabIndex={-1}
        style={
          virtualized
            ? { position: "absolute", top: index * ROW_HEIGHT, left: 0, right: 0, height: ROW_HEIGHT }
            : { minHeight: ROW_HEIGHT }
        }
        onMouseEnter={() => setActiveIndex(index)}
        onMouseDown={(event) => {
          // Keep focus in the picker so keyboard navigation stays responsive.
          event.preventDefault();
        }}
        onClick={() => {
          setActiveIndex(index);
          toggleValue(opt.value);
        }}
        onKeyDown={(event) => onOptionKeyDown(event, index, opt.value)}
        className={`flex cursor-pointer select-none items-center justify-between gap-2 rounded px-2 text-left text-xs ${
          isActive
            ? "bg-neutral-800 text-neutral-100"
            : isSelected
              ? "bg-indigo-950/60 text-indigo-300"
              : "text-neutral-200 hover:bg-neutral-800"
        }`}
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <span
            aria-hidden="true"
            className={`inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded border text-[10px] leading-none ${
              isSelected
                ? "border-indigo-400 bg-indigo-950 text-indigo-300"
                : "border-neutral-600 bg-neutral-900"
            }`}
          >
            {isSelected ? "✓" : ""}
          </span>
          <span className="truncate" title={opt.label}>
            {opt.label}
          </span>
        </span>
        {opt.count !== undefined && (
          <span className="shrink-0 tabular-nums text-neutral-400">
            · {opt.count.toLocaleString()}
          </span>
        )}
      </div>
    );
  };

  const pickerBody = (
    <>
      <input
        ref={searchRef}
        id={searchId}
        type="search"
        role="combobox"
        aria-autocomplete="list"
        aria-expanded="true"
        aria-controls={listboxId}
        aria-activedescendant={activeOptionId}
        aria-label={searchPlaceholder ?? `Search ${label.toLowerCase()}`}
        placeholder={searchPlaceholder ?? `Search ${label.toLowerCase()}…`}
        value={query}
        disabled={disabled}
        onChange={(event) => {
          setQuery(event.target.value);
          setActiveIndex(0);
          setScrollTop(0);
          if (listRef.current) listRef.current.scrollTop = 0;
        }}
        onKeyDown={onSearchKeyDown}
        className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-xs text-neutral-200 placeholder-neutral-500 focus:border-neutral-500 focus:outline-none disabled:opacity-50"
      />
      <div
        ref={listRef}
        id={listboxId}
        role="listbox"
        aria-multiselectable="true"
        aria-label={label}
        onScroll={(event) => {
          if (virtualized) setScrollTop(event.currentTarget.scrollTop);
        }}
        style={{ maxHeight: LIST_MAX_HEIGHT }}
        className={visibleOptions.length > 0 ? "mt-1.5 overflow-y-auto" : ""}
      >
        {virtualized ? (
          <div role="none" style={{ height: visibleOptions.length * ROW_HEIGHT, position: "relative" }}>
            {renderedOptions.map((opt, i) => renderRow(opt, startIndex + i))}
          </div>
        ) : (
          renderedOptions.map((opt, i) => renderRow(opt, i))
        )}
      </div>
      {visibleOptions.length === 0 && (
        <p className="mt-1.5 px-2 py-2 text-xs text-neutral-500">{emptyLabel}</p>
      )}
    </>
  );

  if (inline) {
    return (
      <div ref={rootRef} className={className}>
        <label htmlFor={searchId} id={labelId} className="mb-1 block text-neutral-400">
          {label}
        </label>
        {pickerBody}
      </div>
    );
  }

  const summary =
    selected.length === 0
      ? (placeholder ?? `Any ${label.toLowerCase()}`)
      : formatFacetValues(selected, (val) => optionByValue.get(val)?.label ?? val);

  return (
    <div ref={rootRef} className={`relative ${className}`}>
      <div id={labelId} className="mb-1 text-neutral-400">
        {label}
      </div>
      <button
        ref={triggerRef}
        id={id}
        type="button"
        disabled={disabled}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? listboxId : undefined}
        aria-labelledby={`${labelId} ${id}`}
        onClick={() => {
          if (disabled) return;
          if (open) closePopover(false);
          else setOpen(true);
        }}
        className="flex w-full items-center justify-between gap-2 rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-left text-neutral-200 hover:bg-neutral-700 focus:outline-none focus:border-neutral-500 disabled:opacity-50"
      >
        <span className="truncate">{summary}</span>
        <span aria-hidden="true" className="shrink-0 text-neutral-400">
          ▾
        </span>
      </button>
      {open && (
        <div
          id={`${id}-popover`}
          className="absolute left-0 top-full z-50 mt-1 w-64 rounded border border-neutral-700 bg-neutral-900 p-2 text-xs shadow-lg"
        >
          {pickerBody}
        </div>
      )}
    </div>
  );
}
