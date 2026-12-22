import { useEffect, useMemo, useRef, useState } from "react";
import type { FilterMenuGroup, FilterMenuItem } from "./filterDefs";

export function AddFilterMenu({
  idPrefix,
  groups,
  myUserID,
  onSelect,
}: {
  idPrefix: string;
  groups: FilterMenuGroup[];
  myUserID: number;
  onSelect: (item: FilterMenuItem) => void;
}) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const menuId = `${idPrefix}add-filter-menu`;
  const searchId = `${idPrefix}add-filter-search`;

  const filteredGroups = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return groups;
    return groups
      .map((g) => ({
        ...g,
        items: g.items.filter(
          (item) => item.label.toLowerCase().includes(q) || g.name.toLowerCase().includes(q),
        ),
      }))
      .filter((g) => g.items.length > 0);
  }, [groups, search]);

  const flatItems = useMemo(
    () => filteredGroups.flatMap((g) => g.items),
    [filteredGroups],
  );

  const clampedIndex = flatItems.length > 0 ? Math.min(activeIndex, flatItems.length - 1) : -1;

  const close = (returnFocus: boolean) => {
    setOpen(false);
    setSearch("");
    setActiveIndex(0);
    if (returnFocus) triggerRef.current?.focus();
  };

  useEffect(() => {
    if (!open) return;
    searchRef.current?.focus();
    const onPointerDown = (e: PointerEvent) => {
      if (rootRef.current && e.target instanceof Node && !rootRef.current.contains(e.target)) {
        setOpen(false);
        setSearch("");
        setActiveIndex(0);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        setOpen(false);
        setSearch("");
        setActiveIndex(0);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const selectItem = (item: FilterMenuItem) => {
    if (item.key === "myUploads" && myUserID === 0) return;
    setOpen(false);
    setSearch("");
    setActiveIndex(0);
    onSelect(item);
  };

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (flatItems.length === 0) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      const next = (clampedIndex + 1) % flatItems.length;
      setActiveIndex(next);
      itemRefs.current[next]?.focus();
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      const next = (clampedIndex - 1 + flatItems.length) % flatItems.length;
      setActiveIndex(next);
      itemRefs.current[next]?.focus();
    } else if (e.key === "Home") {
      e.preventDefault();
      setActiveIndex(0);
      itemRefs.current[0]?.focus();
    } else if (e.key === "End") {
      e.preventDefault();
      const last = flatItems.length - 1;
      setActiveIndex(last);
      itemRefs.current[last]?.focus();
    } else if (e.key === "Enter" && document.activeElement === searchRef.current && clampedIndex >= 0) {
      e.preventDefault();
      selectItem(flatItems[clampedIndex]);
    }
  };

  let runningIndex = 0;

  return (
    <div ref={rootRef} className="relative">
      <button
        ref={triggerRef}
        id={`${idPrefix}add-filter-button`}
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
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
          className="absolute left-0 z-50 mt-1 w-72 rounded-lg border border-neutral-700 bg-neutral-900 p-2 shadow-xl"
          onKeyDown={handleKeyDown}
        >
          <label htmlFor={searchId} className="sr-only">Search filters</label>
          <input
            ref={searchRef}
            id={searchId}
            type="search"
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setActiveIndex(0);
            }}
            placeholder="Search filters…"
            className="mb-2 w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:border-neutral-500 focus:outline-none"
          />
          <div
            id={menuId}
            role="menu"
            aria-label="Add filter"
            className="max-h-80 space-y-2 overflow-y-auto"
          >
            {filteredGroups.length === 0 ? (
              <p className="px-2 py-3 text-center text-neutral-400">No matching filters</p>
            ) : (
              filteredGroups.map((group) => (
                <div key={group.name} role="group" aria-label={group.name}>
                  <div className="px-2 py-1 text-[11px] font-semibold uppercase tracking-wide text-neutral-400">
                    {group.name}
                  </div>
                  {group.items.map((item) => {
                    const idx = runningIndex++;
                    const disabled = item.key === "myUploads" && myUserID === 0;
                    const highlighted = idx === clampedIndex;
                    return (
                      <button
                        key={item.key}
                        ref={(el) => {
                          itemRefs.current[idx] = el;
                        }}
                        type="button"
                        role="menuitem"
                        disabled={disabled}
                        title={disabled ? "Attribution isn't wired for this request" : undefined}
                        onMouseEnter={() => setActiveIndex(idx)}
                        onClick={() => selectItem(item)}
                        className={`flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-xs ${
                          disabled
                            ? "cursor-not-allowed text-neutral-500"
                            : highlighted
                              ? "bg-indigo-950/60 text-indigo-300"
                              : "text-neutral-200 hover:bg-neutral-800"
                        }`}
                      >
                        <span>{item.label}</span>
                      </button>
                    );
                  })}
                </div>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  );
}
