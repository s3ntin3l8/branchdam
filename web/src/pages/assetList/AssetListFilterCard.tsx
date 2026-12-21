import type { RefObject } from "react";
import { useFaceClusters, useFaceStatus, usePeople } from "../../hooks/queries";
import LocationSelect from "../../components/LocationSelect";
import ColumnPicker from "../../components/ColumnPicker";
import AssetViewControls from "../../components/AssetViewControls";
import { SECTION_OPTIONS } from "../../lib/assetSections";
import type { AssetColumn } from "../../lib/assetColumns";
import type { AssetView } from "../../lib/assetView";
import { type useAssetColumns } from "../../hooks/useAssetColumns";
import { DURATION_FIELDS, MEDIA_TYPE_OPTIONS, SORT_OPTIONS } from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";
import { AssetListMoreFilters } from "./AssetListMoreFilters";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;
type Columns = ReturnType<typeof useAssetColumns>;

export const SECTION_SORT_HINT = "Each section is ordered newest capture first";
export const SECTIONS_OFF_HINT = "Sections are off while results are ordered by relevance";

export function AssetListFilterCard({
  filterCardRef,
  search,
  filters,
  myUserID,
  columns,
  offeredColumns,
  latestIngestPending,
  handleLatestIngest,
  changeSections,
  changeStack,
  changeView,
  changeRowHeight,
}: {
  filterCardRef: RefObject<HTMLDivElement | null>;
  search: SearchBox;
  filters: Filters;
  myUserID: number;
  columns: Columns;
  offeredColumns: AssetColumn[];
  latestIngestPending: boolean;
  handleLatestIngest: () => void;
  changeSections: (next: string) => void;
  changeStack: (on: boolean) => void;
  changeView: (next: AssetView) => void;
  changeRowHeight: (next: number) => void;
}) {
  const { data: peopleData } = usePeople();
  // The Person sections need face recognition on, or a named, visible person.
  const faceStatus = useFaceStatus();
  const { data: namedPeople } = useFaceClusters({ named: "yes", minAppearances: 0, limit: 1 });
  const peopleSections = faceStatus.data?.enabled === true || (namedPeople?.clusters?.length ?? 0) > 0;
  const {
    mode, searchInput, showModeToggle, commitSearch, onSearchChange, switchMode,
  } = search;
  const {
    mediaType, updateFilters, showDurationFilters, invalidRange, invalidMin, invalidMax, minLength, maxLength,
    invalidDuration, capturedFrom, capturedTo, addedFromDay, addedToDay, location, person, sectionSort, sort,
    changeSort, sortLocked, groupBy, sortOptions, grid, relevanceOrdered, sections, stackable, stackOn, view,
    rowHeight, panelOpen, setPanelOpen, panelFilterCount, hasActiveFilters, activeFilters, removeFilter,
    clearFilters,
  } = filters;
  // FILTERS: the primary row, then everything else under "More filters".
  return (
    <div ref={filterCardRef} className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 space-y-4 text-xs">
      <div className="flex flex-wrap items-end gap-3">
        {/* Server-side filename search (?q=) over the whole library. */}
        <form
          role="search"
          className="min-w-[16rem] flex-[2_1_20rem]"
          onSubmit={(e) => {
            e.preventDefault();
            commitSearch(searchInput);
          }}
        >
          <label htmlFor="asset-search" className="block text-neutral-400 mb-1">Search</label>
          <div className="flex gap-2">
            {showModeToggle && (
              <div role="group" aria-label="Search mode" className="inline-flex shrink-0 overflow-hidden rounded border border-neutral-700">
                {(
                  [
                    ["words", "Words"],
                    ["smart", "Describe it"],
                  ] as const
                ).map(([value, text]) => (
                  <button
                    key={value}
                    type="button"
                    aria-pressed={mode === value}
                    onClick={() => switchMode(value)}
                    className={
                      mode === value
                        ? "bg-indigo-950/60 px-2.5 py-1.5 font-medium text-indigo-300"
                        : "bg-neutral-800 px-2.5 py-1.5 text-neutral-400 hover:text-neutral-300"
                    }
                  >
                    {text}
                  </button>
                ))}
              </div>
            )}
            <input
              id="asset-search"
              type="search"
              value={searchInput}
              onChange={(e) => onSearchChange(e.target.value)}
              placeholder={mode === "smart" ? "Describe what it shows, e.g. sunset over the sea…" : "Search by filename, keyword, tag, place…"}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
            />
          </div>
        </form>
        <div className="min-w-0">
          <div id="media-type-label" className="mb-1 text-neutral-400">Type</div>
          <div role="group" aria-labelledby="media-type-label" className="inline-flex max-w-full flex-wrap rounded border border-neutral-700 bg-neutral-800 p-0.5">
            {MEDIA_TYPE_OPTIONS.map(({ value, label }) => {
              const active = (mediaType ?? "") === value;
              return (
                <button
                  key={label}
                  type="button"
                  aria-pressed={active}
                  onClick={() => updateFilters(
                    value === "video" || value === "audio"
                      ? { mediaType: value }
                      : { mediaType: value, minDuration: null, maxDuration: null },
                  )}
                  className={`rounded px-2 py-1 focus-visible:outline focus-visible:outline-indigo-400 ${
                    active ? "bg-indigo-950 text-indigo-300" : "text-neutral-300 hover:bg-neutral-700"
                  }`}
                >
                  {label}
                </button>
              );
            })}
          </div>
        </div>
        {showDurationFilters && DURATION_FIELDS.map(({ key, label }) => {
          const isMin = key === "minDuration";
          const invalid = invalidRange || (isMin ? invalidMin : invalidMax);
          return (
            <div key={key} className="w-28">
              <label htmlFor={key} className="block text-neutral-400 mb-1">{label}</label>
              <input
                id={key}
                type="text"
                placeholder={isMin ? "e.g. 30s" : "e.g. 1:30"}
                value={isMin ? minLength : maxLength}
                onChange={(e) => updateFilters({ [key]: e.target.value })}
                aria-invalid={invalid || undefined}
                aria-describedby={invalid ? "duration-filter-error" : undefined}
                className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
              />
            </div>
          );
        })}
        {invalidDuration && (
          <p id="duration-filter-error" role="status" className="w-full text-sm text-red-400">
            {invalidRange ? "Max length must be greater than min length." : "Enter a length like 30s, 2m or 1:30."}
          </p>
        )}
        {/* Capture date range: whole days, both ends inclusive. */}
        <div>
          <label htmlFor="captured-from-filter" className="block text-neutral-400 mb-1">Captured from</label>
          <input
            id="captured-from-filter"
            type="date"
            value={capturedFrom}
            max={capturedTo || undefined}
            onChange={(e) => updateFilters({ capturedFrom: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>
        <div>
          <label htmlFor="captured-to-filter" className="block text-neutral-400 mb-1">Captured to</label>
          <input
            id="captured-to-filter"
            type="date"
            value={capturedTo}
            min={capturedFrom || undefined}
            onChange={(e) => updateFilters({ capturedTo: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>
        {/* Added date range: whole days, both ends inclusive. */}
        <div>
          <label htmlFor="added-from-filter" className="block text-neutral-400 mb-1">Added from</label>
          <input
            id="added-from-filter"
            type="date"
            value={addedFromDay}
            max={addedToDay || undefined}
            onChange={(e) => updateFilters({ addedFrom: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>
        <div>
          <label htmlFor="added-to-filter" className="block text-neutral-400 mb-1">Added to</label>
          <input
            id="added-to-filter"
            type="date"
            value={addedToDay}
            min={addedFromDay || undefined}
            onChange={(e) => updateFilters({ addedTo: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>

        <div className="w-44">
          <label htmlFor="location-filter" className="block text-neutral-400 mb-1">Location</label>
          <LocationSelect
            id="location-filter"
            value={location}
            onChange={(value) => updateFilters({ location: value })}
          />
        </div>

        {/* Person */}
        <div className="w-44">
          <label htmlFor="person-filter" className="block text-neutral-400 mb-1">Person</label>
          <select id="person-filter" value={person} onChange={(e) => updateFilters({ person: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500">
            <option value="">All people</option>
            {person && !(peopleData?.people ?? []).some((p) => p.name === person) && <option value={person}>{person}</option>}
            {(peopleData?.people ?? []).map((p) => <option key={p.name} value={p.name}>{p.name} ({p.count})</option>)}
          </select>
        </div>

        <div className="flex flex-wrap items-end gap-2">
          <div className="w-44">
            <label htmlFor="asset-sort" className="block text-neutral-400 mb-1">Sort</label>
            <select
              id="asset-sort"
              value={sectionSort ?? sort}
              // Picking a capture order by name keeps it: without ?sort=,
              // a ?q= search would go back to relevance.
              onChange={(e) => changeSort(e.target.value)}
              disabled={sortLocked}
              aria-describedby={sortLocked ? "asset-sort-hint" : undefined}
              title={sortLocked ? SECTION_SORT_HINT : undefined}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500 disabled:opacity-50"
            >
              {(groupBy ? SORT_OPTIONS.filter((o) => o.value === "captured_desc" || o.value === "captured_asc") : sortOptions).map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
            {(sortLocked) && (
              <span id="asset-sort-hint" className="sr-only">{SECTION_SORT_HINT}</span>
            )}
          </div>
          {grid && (
            <div className="w-28" title={relevanceOrdered ? SECTIONS_OFF_HINT : undefined}>
              <label htmlFor="asset-sections" className="block text-neutral-400 mb-1">Sections</label>
              <select
                id="asset-sections"
                value={relevanceOrdered ? "none" : sections}
                onChange={(e) => changeSections(e.target.value)}
                disabled={relevanceOrdered}
                aria-describedby={relevanceOrdered ? "asset-sections-hint" : undefined}
                className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500 disabled:opacity-50"
              >
                {SECTION_OPTIONS.filter((o) => o.value !== "person" || peopleSections || sections === "person").map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
              {relevanceOrdered && (
                <span id="asset-sections-hint" className="sr-only">{SECTIONS_OFF_HINT}</span>
              )}
            </div>
          )}
          {stackable && (
            <label className="flex items-center gap-2 py-1.5 text-neutral-300">
              <input
                type="checkbox"
                checked={stackOn}
                onChange={(e) => changeStack(e.target.checked)}
                className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
              />
              Stack versions
            </label>
          )}
          <ColumnPicker
            columns={offeredColumns}
            visible={columns.visible}
            onChange={columns.setColumnVisible}
            onReset={columns.reset}
          />
          <AssetViewControls view={view} onViewChange={changeView} rowHeight={rowHeight} onRowHeightChange={changeRowHeight} />
        </div>
        <button
          type="button"
          disabled={latestIngestPending}
          onClick={handleLatestIngest}
          className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          {latestIngestPending ? "Loading…" : "Latest ingest"}
        </button>
        <button
          type="button"
          onClick={() => setPanelOpen((open) => !open)}
          aria-expanded={panelOpen}
          aria-controls={panelOpen ? "more-filters" : undefined}
          className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
        >
          More filters{panelFilterCount > 0 ? ` (${panelFilterCount})` : ""}
        </button>
      </div>
      {hasActiveFilters && (
        <div role="group" className="flex flex-wrap items-center gap-2" aria-label="Active filters">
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
      {panelOpen && (
        <section id="more-filters" aria-label="More filters" className="space-y-4 border-t border-neutral-800 pt-4">
          <AssetListMoreFilters idPrefix="" myUserID={myUserID} filters={filters} />
        </section>
      )}
    </div>
  );
}
