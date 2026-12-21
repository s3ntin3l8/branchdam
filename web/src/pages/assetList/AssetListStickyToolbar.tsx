import type { Dispatch, RefObject, SetStateAction } from "react";
import type { AssetView } from "../../lib/assetView";
import { SORT_OPTIONS } from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";
import { AssetListMoreFilters } from "./AssetListMoreFilters";
import { SECTION_SORT_HINT } from "./AssetListFilterCard";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

const MAX_TOOLBAR_CHIPS = 2;

export function AssetListStickyToolbar({
  toolbarRef,
  search,
  filters,
  myUserID,
  changeView,
  toolbarFiltersOpen,
  setToolbarFiltersOpen,
}: {
  toolbarRef: RefObject<HTMLDivElement | null>;
  search: SearchBox;
  filters: Filters;
  myUserID: number;
  changeView: (next: AssetView) => void;
  toolbarFiltersOpen: boolean;
  setToolbarFiltersOpen: Dispatch<SetStateAction<boolean>>;
}) {
  const { mode, searchInput, commitSearch, onSearchChange } = search;
  const {
    hasActiveFilters, activeFilters, removeFilter, sectionSort, sort, changeSort, sortLocked, groupBy,
    sortOptions, view, clearFilters,
  } = filters;
  return (
    <div
      ref={toolbarRef}
      role="region"
      aria-label="Filter toolbar"
      className="relative flex items-center gap-2 rounded-lg border border-neutral-800 bg-neutral-900/95 px-3 py-2 text-xs backdrop-blur-sm"
    >
      <form
        role="search"
        aria-label="Toolbar search"
        className="min-w-0 flex-1 sm:max-w-xs"
        onSubmit={(e) => {
          e.preventDefault();
          commitSearch(searchInput);
        }}
      >
        <label htmlFor="toolbar-asset-search" className="sr-only">
          Search
        </label>
        <input
          id="toolbar-asset-search"
          type="search"
          value={searchInput}
          onChange={(e) => onSearchChange(e.target.value)}
          placeholder={mode === "smart" ? "Describe what it shows…" : "Search…"}
          className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 placeholder-neutral-500 focus:border-neutral-500 focus:outline-none"
        />
      </form>

      {hasActiveFilters && (
        <div
          role="group"
          aria-label="Active filters"
          className="hidden min-w-0 flex-1 items-center gap-1.5 overflow-hidden sm:flex"
        >
          {activeFilters.slice(0, MAX_TOOLBAR_CHIPS).map((filter) => (
            <span
              key={filter.name}
              className="inline-flex max-w-[11rem] shrink-0 items-center gap-1 rounded-full border border-neutral-700 bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300"
            >
              <span className="truncate">{filter.text}</span>
              <button
                type="button"
                onClick={() => removeFilter(filter)}
                aria-label={`Remove ${filter.name} filter`}
                className="shrink-0 text-neutral-400 hover:text-neutral-200"
              >
                ×
              </button>
            </span>
          ))}
          {activeFilters.length > MAX_TOOLBAR_CHIPS && (() => {
            const hiddenCount = activeFilters.length - MAX_TOOLBAR_CHIPS;
            return (
              <button
                type="button"
                onClick={() => setToolbarFiltersOpen(true)}
                aria-label={`${hiddenCount} more active ${hiddenCount === 1 ? "filter" : "filters"}`}
                className="shrink-0 rounded-full border border-neutral-700 bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300 hover:bg-neutral-700"
              >
                +{hiddenCount}
              </button>
            );
          })()}
        </div>
      )}

      <div className="ml-auto flex shrink-0 items-center gap-2">
        <div className="hidden sm:block">
          <label htmlFor="toolbar-asset-sort" className="sr-only">
            Sort
          </label>
          <select
            id="toolbar-asset-sort"
            value={sectionSort ?? sort}
            onChange={(e) => changeSort(e.target.value)}
            disabled={sortLocked}
            title={sortLocked ? SECTION_SORT_HINT : undefined}
            className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-200 focus:border-neutral-500 focus:outline-none disabled:opacity-50"
          >
            {(groupBy ? SORT_OPTIONS.filter((o) => o.value === "captured_desc" || o.value === "captured_asc") : sortOptions).map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>

        <div role="group" aria-label="View" className="hidden rounded border border-neutral-700 bg-neutral-800 p-0.5 sm:inline-flex">
          {(
            [
              ["table", "Table"],
              ["grid", "Grid"],
            ] as const
          ).map(([value, label]) => (
            <button
              key={value}
              type="button"
              aria-pressed={view === value}
              onClick={() => changeView(value)}
              className={`rounded px-2 py-0.5 focus-visible:outline focus-visible:outline-indigo-400 ${
                view === value ? "bg-indigo-950 text-indigo-300" : "text-neutral-300 hover:bg-neutral-700"
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        <button
          type="button"
          onClick={() => setToolbarFiltersOpen((open) => !open)}
          aria-expanded={toolbarFiltersOpen}
          aria-controls={toolbarFiltersOpen ? "toolbar-more-filters" : undefined}
          className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700"
        >
          Filters{activeFilters.length > 0 ? ` (${activeFilters.length})` : ""}
        </button>
      </div>

      {toolbarFiltersOpen && (
        <section
          id="toolbar-more-filters"
          aria-label="More filters"
          className="absolute inset-x-0 top-full z-20 mt-1 max-h-[70vh] space-y-4 overflow-y-auto rounded-lg border border-neutral-800 bg-neutral-900 p-4 shadow-xl"
        >
          {hasActiveFilters && (
            <div role="group" className="flex flex-wrap items-center gap-2 border-b border-neutral-800 pb-3" aria-label="All active filters">
              {activeFilters.map((filter) => (
                <span
                  key={filter.name}
                  className="inline-flex max-w-full items-center gap-1.5 rounded-full border border-neutral-700 bg-neutral-800 px-2.5 py-0.5 text-xs text-neutral-300"
                >
                  <span className="truncate">{filter.text}</span>
                  <button
                    type="button"
                    onClick={() => removeFilter(filter)}
                    aria-label={`Remove ${filter.name} filter`}
                    className="text-neutral-400 hover:text-neutral-200"
                  >
                    ×
                  </button>
                </span>
              ))}
              {activeFilters.length > 1 && (
                <button type="button" onClick={clearFilters} className="text-xs text-neutral-400 hover:underline">
                  Clear all
                </button>
              )}
            </div>
          )}
          <AssetListMoreFilters idPrefix="toolbar-" myUserID={myUserID} filters={filters} />
        </section>
      )}
    </div>
  );
}
