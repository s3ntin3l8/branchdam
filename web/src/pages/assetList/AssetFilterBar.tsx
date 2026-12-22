import { useEffect, useMemo, useRef, useState } from "react";
import { usePeople } from "../../hooks/queries";
import LocationSelect from "../../components/LocationSelect";
import { AddFilterMenu } from "./AddFilterMenu";
import { DateFilter } from "./DateFilter";
import { FilterChipEditor } from "./FilterChipEditor";
import {
  buildFilterGroups,
  chipLabelForKey,
  isVideoType,
  type FilterKey,
  type FilterMenuItem,
} from "./filterDefs";
import { DURATION_FIELDS, MEDIA_TYPE_OPTIONS } from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

// AssetFilterBar is the Assets page's filter row: search, Type, Date,
// Location, Person, the grouped "+ Filter" menu, and the editable active-filter
// chips. The page and the sticky toolbar's dropdown each render one with a
// different idPrefix, so every id stays unique across both instances.
export function AssetFilterBar({
  idPrefix,
  search,
  filters,
  regionLabel = "Filters",
  searchLabel = "Filter search",
  chipsLabel = "Active filters",
}: {
  idPrefix: string;
  search: SearchBox;
  filters: Filters;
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
    addedFromRaw, addedToRaw, hasActiveFilters, activeFilters, removeFilter, clearFilters,
    hasAltitude, smartAvailable, minQuality, myUserID, fps, hdr, colorProfile,
  } = filters;
  const searchId = `${idPrefix}asset-search`;
  const typeLabelId = `${idPrefix}media-type-label`;
  const durationErrorId = `${idPrefix}duration-filter-error`;

  const [openEditorKey, setOpenEditorKey] = useState<FilterKey | null>(null);
  const [draftFilterKey, setDraftFilterKey] = useState<FilterKey | null>(null);
  const [videoFiltersRemoved, setVideoFiltersRemoved] = useState(false);
  const chipsContainerRef = useRef<HTMLDivElement>(null);

  const filterGroups = useMemo(
    () => buildFilterGroups({ mediaType, hasAltitude, smartAvailable, minQuality }),
    [mediaType, hasAltitude, smartAvailable, minQuality],
  );

  const hasVideoFilter = Boolean(fps || hdr || colorProfile);

  const effectiveDraftKey =
    draftFilterKey !== null && !activeFilters.some((f) => f.key === draftFilterKey)
      ? draftFilterKey
      : null;

  useEffect(() => {
    if (!openEditorKey) return;
    const onPointerDown = (e: PointerEvent) => {
      if (chipsContainerRef.current && e.target instanceof Node && !chipsContainerRef.current.contains(e.target)) {
        setOpenEditorKey(null);
        setDraftFilterKey(null);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        setOpenEditorKey(null);
        setDraftFilterKey(null);
      }
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [openEditorKey]);

  const handleSelectMediaType = (value: string) => {
    const updates: Record<string, string | null> =
      value === "video" || value === "audio"
        ? { mediaType: value }
        : { mediaType: value, minDuration: null, maxDuration: null };

    if (!isVideoType(value) && hasVideoFilter) {
      updates.fps = null;
      updates.hdr = null;
      updates.colorProfile = null;
      setVideoFiltersRemoved(true);
    } else if (isVideoType(value)) {
      setVideoFiltersRemoved(false);
    }
    updateFilters(updates);
  };

  const handleAddFilter = (item: FilterMenuItem) => {
    if (item.key === "fps" || item.key === "hdr" || item.key === "colorProfile") {
      setVideoFiltersRemoved(false);
    }
    if (item.isBoolean && item.applyUpdates) {
      updateFilters(item.applyUpdates);
      return;
    }
    if (!activeFilters.some((f) => f.key === item.key)) {
      setDraftFilterKey(item.key);
    }
    setOpenEditorKey(item.key);
  };

  const closeEditor = () => {
    setOpenEditorKey(null);
    setDraftFilterKey(null);
  };

  const showDraftChip = effectiveDraftKey !== null;
  const showChipsRow = hasActiveFilters || showDraftChip;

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
                  onClick={() => handleSelectMediaType(value)}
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
        <DateFilter
          idPrefix={idPrefix}
          capturedFrom={capturedFrom}
          capturedTo={capturedTo}
          addedFromDay={addedFromDay}
          addedToDay={addedToDay}
          addedFromRaw={addedFromRaw}
          addedToRaw={addedToRaw}
          updateFilters={updateFilters}
        />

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

        <AddFilterMenu
          idPrefix={idPrefix}
          groups={filterGroups}
          myUserID={myUserID}
          onSelect={handleAddFilter}
        />
      </div>

      {videoFiltersRemoved && (
        <p role="status" className="text-xs text-neutral-400">
          Video filters removed
        </p>
      )}

      {showChipsRow && (
        <div ref={chipsContainerRef} role="group" className="flex flex-wrap items-center gap-2" aria-label={chipsLabel}>
          {activeFilters.map((filter) => {
            const isOpen = openEditorKey === filter.key;
            const editable = filter.editable !== false;
            return (
              <span
                key={filter.key}
                className="relative inline-flex max-w-full items-center gap-1.5 rounded-full border border-neutral-700 bg-neutral-800 px-2.5 py-0.5 text-xs text-neutral-300"
              >
                {editable ? (
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    onClick={() => setOpenEditorKey(isOpen ? null : filter.key)}
                    className="truncate text-left hover:text-neutral-100 focus-visible:outline focus-visible:outline-indigo-400"
                  >
                    {filter.text}
                  </button>
                ) : (
                  <span className="truncate">{filter.text}</span>
                )}
                <button
                  type="button"
                  onClick={() => {
                    if (isOpen) closeEditor();
                    removeFilter(filter);
                  }}
                  aria-label={`Remove ${filter.name} filter`}
                  className="text-neutral-400 hover:text-neutral-200"
                >
                  ×
                </button>
                {editable && isOpen && (
                  <FilterChipEditor
                    idPrefix={idPrefix}
                    filterKey={filter.key}
                    filters={filters}
                    onSelectMediaType={handleSelectMediaType}
                    onClose={closeEditor}
                  />
                )}
              </span>
            );
          })}
          {showDraftChip && effectiveDraftKey && (
            <span
              key={`draft-${effectiveDraftKey}`}
              className="relative inline-flex max-w-full items-center gap-1.5 rounded-full border border-indigo-700 bg-indigo-950/60 px-2.5 py-0.5 text-xs text-indigo-300"
            >
              <button
                type="button"
                aria-expanded={openEditorKey === effectiveDraftKey}
                onClick={() => setOpenEditorKey(openEditorKey === effectiveDraftKey ? null : effectiveDraftKey)}
                className="truncate text-left focus-visible:outline focus-visible:outline-indigo-400"
              >
                {chipLabelForKey(effectiveDraftKey, filterGroups)}
              </button>
              <button
                type="button"
                onClick={closeEditor}
                aria-label={`Remove ${chipLabelForKey(effectiveDraftKey, filterGroups).toLowerCase()} filter`}
                className="text-indigo-300 hover:text-indigo-200"
              >
                ×
              </button>
              {openEditorKey === effectiveDraftKey && (
                <FilterChipEditor
                  idPrefix={idPrefix}
                  filterKey={effectiveDraftKey}
                  filters={filters}
                  onSelectMediaType={handleSelectMediaType}
                  onClose={closeEditor}
                />
              )}
            </span>
          )}
          {activeFilters.length > 1 && (
            <button
              type="button"
              onClick={() => {
                closeEditor();
                setVideoFiltersRemoved(false);
                clearFilters();
              }}
              className="text-xs text-neutral-400 hover:underline"
            >
              Clear all
            </button>
          )}
        </div>
      )}
    </section>
  );
}
