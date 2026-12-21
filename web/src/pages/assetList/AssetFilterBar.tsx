import { usePeople } from "../../hooks/queries";
import LocationSelect from "../../components/LocationSelect";
import { DURATION_FIELDS, MEDIA_TYPE_OPTIONS } from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

// AssetFilterBar is the Assets page's filter row: search, Type, the date
// ranges, Location, Person, the More filters toggle and the active-filter
// chips. The page and the sticky toolbar's dropdown each render one with a
// different idPrefix, so every id stays unique across both instances.
export function AssetFilterBar({
  idPrefix,
  search,
  filters,
  showMoreFiltersToggle = true,
  regionLabel = "Filters",
  searchLabel = "Filter search",
  chipsLabel = "Active filters",
}: {
  idPrefix: string;
  search: SearchBox;
  filters: Filters;
  showMoreFiltersToggle?: boolean;
  regionLabel?: string;
  searchLabel?: string;
  chipsLabel?: string;
}) {
  const { data: peopleData } = usePeople();
  const {
    mode, searchInput, showModeToggle, commitSearch, onSearchChange, switchMode,
  } = search;
  const {
    mediaType, updateFilters, showDurationFilters, invalidRange, invalidMin, invalidMax, minLength, maxLength,
    invalidDuration, capturedFrom, capturedTo, addedFromDay, addedToDay, location, person,
    panelOpen, setPanelOpen, panelFilterCount, hasActiveFilters, activeFilters, removeFilter, clearFilters,
  } = filters;
  const searchId = `${idPrefix}asset-search`;
  const typeLabelId = `${idPrefix}media-type-label`;
  const durationErrorId = `${idPrefix}duration-filter-error`;
  return (
    <section aria-label={regionLabel} className="space-y-4">
      <div className="flex flex-wrap items-end gap-3">
        {/* Server-side filename search (?q=) over the whole library. */}
        <form
          role="search"
          aria-label={searchLabel}
          className="min-w-[16rem] flex-[2_1_20rem]"
          onSubmit={(e) => {
            e.preventDefault();
            commitSearch(searchInput);
          }}
        >
          <label htmlFor={searchId} className="block text-neutral-400 mb-1">Search</label>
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
              id={searchId}
              type="search"
              value={searchInput}
              onChange={(e) => onSearchChange(e.target.value)}
              placeholder={mode === "smart" ? "Describe what it shows, e.g. sunset over the sea…" : "Search by filename, keyword, tag, place…"}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
            />
          </div>
        </form>
        <div className="min-w-0">
          <div id={typeLabelId} className="mb-1 text-neutral-400">Type</div>
          <div role="group" aria-labelledby={typeLabelId} className="inline-flex max-w-full flex-wrap rounded border border-neutral-700 bg-neutral-800 p-0.5">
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
              <label htmlFor={`${idPrefix}${key}`} className="block text-neutral-400 mb-1">{label}</label>
              <input
                id={`${idPrefix}${key}`}
                type="text"
                placeholder={isMin ? "e.g. 30s" : "e.g. 1:30"}
                value={isMin ? minLength : maxLength}
                onChange={(e) => updateFilters({ [key]: e.target.value })}
                aria-invalid={invalid || undefined}
                aria-describedby={invalid ? durationErrorId : undefined}
                className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
              />
            </div>
          );
        })}
        {invalidDuration && (
          <p id={durationErrorId} role="status" className="w-full text-sm text-red-400">
            {invalidRange ? "Max length must be greater than min length." : "Enter a length like 30s, 2m or 1:30."}
          </p>
        )}
        {/* Capture date range: whole days, both ends inclusive. */}
        <div>
          <label htmlFor={`${idPrefix}captured-from-filter`} className="block text-neutral-400 mb-1">Captured from</label>
          <input
            id={`${idPrefix}captured-from-filter`}
            type="date"
            value={capturedFrom}
            max={capturedTo || undefined}
            onChange={(e) => updateFilters({ capturedFrom: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>
        <div>
          <label htmlFor={`${idPrefix}captured-to-filter`} className="block text-neutral-400 mb-1">Captured to</label>
          <input
            id={`${idPrefix}captured-to-filter`}
            type="date"
            value={capturedTo}
            min={capturedFrom || undefined}
            onChange={(e) => updateFilters({ capturedTo: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>
        {/* Added date range: whole days, both ends inclusive. */}
        <div>
          <label htmlFor={`${idPrefix}added-from-filter`} className="block text-neutral-400 mb-1">Added from</label>
          <input
            id={`${idPrefix}added-from-filter`}
            type="date"
            value={addedFromDay}
            max={addedToDay || undefined}
            onChange={(e) => updateFilters({ addedFrom: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>
        <div>
          <label htmlFor={`${idPrefix}added-to-filter`} className="block text-neutral-400 mb-1">Added to</label>
          <input
            id={`${idPrefix}added-to-filter`}
            type="date"
            value={addedToDay}
            min={addedFromDay || undefined}
            onChange={(e) => updateFilters({ addedTo: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>

        <div className="w-44">
          <label htmlFor={`${idPrefix}location-filter`} className="block text-neutral-400 mb-1">Location</label>
          <LocationSelect
            id={`${idPrefix}location-filter`}
            value={location}
            onChange={(value) => updateFilters({ location: value })}
          />
        </div>

        {/* Person */}
        <div className="w-44">
          <label htmlFor={`${idPrefix}person-filter`} className="block text-neutral-400 mb-1">Person</label>
          <select id={`${idPrefix}person-filter`} value={person} onChange={(e) => updateFilters({ person: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500">
            <option value="">All people</option>
            {person && !(peopleData?.people ?? []).some((p) => p.name === person) && <option value={person}>{person}</option>}
            {(peopleData?.people ?? []).map((p) => <option key={p.name} value={p.name}>{p.name} ({p.count})</option>)}
          </select>
        </div>

        {showMoreFiltersToggle && (
          <button
            type="button"
            onClick={() => setPanelOpen((open) => !open)}
            aria-expanded={panelOpen}
            aria-controls={panelOpen ? `${idPrefix}more-filters` : undefined}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
          >
            More filters{panelFilterCount > 0 ? ` (${panelFilterCount})` : ""}
          </button>
        )}
      </div>
      {hasActiveFilters && (
        <div role="group" className="flex flex-wrap items-center gap-2" aria-label={chipsLabel}>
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
    </section>
  );
}
