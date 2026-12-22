import { useState } from "react";
import { FacetPicker } from "../../components/FacetPicker";
import { useIsPhone } from "../../hooks/useIsPhone";
import { AddFilterMenu } from "./AddFilterMenu";
import { DateFilter } from "./DateFilter";
import { FilterChipEditor } from "./FilterChipEditor";
import { MobileFilterSheet } from "./MobileFilterSheet";
import SaveFilterDialog from "./SaveFilterDialog";
import { SavedFiltersMenu } from "./SavedFiltersMenu";
import { CHIP_EDITOR_LABELS, DATE_CHIP_KEYS, filterChipOrder, hasChipEditor, isEditableChip } from "./filterItems";
import { DURATION_FIELDS, MEDIA_TYPE_OPTIONS, type ActiveFilter } from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

// AssetFilterBar is the Assets page's filter row: search, Type, the date
// ranges, Location, Person, the + Filter menu and the active-filter chips.
// Below sm it collapses to the search field, a Filters (N) button that opens
// the phone filter sheet, and a horizontally scrolling chips row. The page
// and the sticky toolbar's dropdown each render one with a different
// idPrefix, so every id stays unique across both instances.
type AssetFilterBarProps = {
  idPrefix: string;
  search: SearchBox;
  filters: Filters;
  // The sticky toolbar's dropdown keeps the full desktop-like controls even
  // on a phone, so it never nests a second collapsed bar inside itself.
  desktopLayout?: boolean;
  regionLabel?: string;
  searchLabel?: string;
  chipsLabel?: string;
};

// The bar remounts when the layout crosses the sm breakpoint, so the sheet
// (and any open chip editor) closes instead of reappearing on rotation back.
export function AssetFilterBar(props: AssetFilterBarProps) {
  const isPhone = useIsPhone();
  return <AssetFilterBarContent key={isPhone ? "phone" : "desktop"} isPhone={isPhone} {...props} />;
}

function AssetFilterBarContent({
  idPrefix,
  search,
  filters,
  desktopLayout = false,
  regionLabel = "Filters",
  searchLabel = "Filter search",
  chipsLabel = "Active filters",
  isPhone,
}: AssetFilterBarProps & { isPhone: boolean }) {
  const mobile = isPhone && !desktopLayout;
  const {
    mode, searchInput, showModeToggle, commitSearch, onSearchChange, switchMode,
  } = search;
  const {
    mediaType, updateFilters, showDurationFilters, invalidRange, invalidMin, invalidMax, minLength, maxLength,
    invalidDuration, capturedFrom, capturedTo, addedFromDay, addedToDay, locationValues, personValues,
    addedFromRaw, addedToRaw, hasActiveFilters, activeFilters, removeFilter, clearFilters,
    fps, hdr, colorProfile, facetsData,
  } = filters;
  const [openEditorKey, setOpenEditorKey] = useState<string | null>(null);
  const [videoRemoved, setVideoRemoved] = useState(false);
  const [dateOpenRequest, setDateOpenRequest] = useState(0);
  const [mobileFiltersOpen, setMobileFiltersOpen] = useState(false);
  const [saveFilterOpen, setSaveFilterOpen] = useState(false);
  const searchId = `${idPrefix}asset-search`;
  const typeLabelId = `${idPrefix}media-type-label`;
  const durationErrorId = `${idPrefix}duration-filter-error`;

  const changeType = (value: string) => {
    const updates: Record<string, string | null> =
      value === "video" || value === "audio"
        ? { mediaType: value }
        : { mediaType: value, minDuration: null, maxDuration: null };
    // The Video group is offered only for All, Videos and Timelapses;
    // switching to Photos, Audio or Panoramas removes active video filters.
    const offersVideoFilters = value === "" || value === "video" || value === "timelapse";
    if (!offersVideoFilters) {
      const removed = Boolean(fps || hdr || colorProfile);
      updates.fps = null;
      updates.hdr = null;
      updates.colorProfile = null;
      if (removed) {
        setOpenEditorKey((key) => (key === "fps" || key === "hdr" || key === "colorProfile" ? null : key));
      }
      setVideoRemoved(removed);
    } else {
      setVideoRemoved(false);
    }
    updateFilters(updates);
  };

  const closeEditor = (returnFocus: boolean, editorKey: string) => {
    // A draft chip has no active filter yet and unmounts with the editor;
    // focus + Filter instead of an element that is about to be removed.
    const hasActiveChip = activeFilters.some((filter) => filter.key === editorKey);
    setOpenEditorKey(null);
    if (!returnFocus) return;
    const target = hasActiveChip
      ? document.getElementById(`${idPrefix}chip-${editorKey}`) ?? document.getElementById(`${idPrefix}add-filter-button`)
      : document.getElementById(`${idPrefix}add-filter-button`);
    target?.focus();
  };

  const draftKey =
    openEditorKey && hasChipEditor(openEditorKey) && !activeFilters.some((filter) => filter.key === openEditorKey)
      ? openEditorKey
      : null;
  const draftLabel = draftKey ? CHIP_EDITOR_LABELS[draftKey] ?? draftKey : "";
  const chipEntries: { key: string; name: string; text: string; filter?: ActiveFilter }[] = activeFilters.map(
    (filter) => ({ key: filter.key, name: filter.name, text: filter.text, filter }),
  );
  if (draftKey) {
    chipEntries.push({ key: draftKey, name: draftLabel.toLowerCase(), text: draftLabel });
  }
  chipEntries.sort((a, b) => filterChipOrder(a.key) - filterChipOrder(b.key));

  const searchForm = (
    /* Server-side filename search (?q=) over the whole library. */
    <form
      role="search"
      aria-label={searchLabel}
      className={mobile ? "min-w-0 flex-1" : "min-w-[16rem] flex-[2_1_20rem]"}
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
  );

  const chipsRow = (hasActiveFilters || draftKey) && (
    <div
      role="group"
      className={mobile ? "flex items-center gap-2 overflow-x-auto pb-1" : "flex flex-wrap items-center gap-2"}
      aria-label={chipsLabel}
    >
      {chipEntries.map((chip) => {
        const editable = isEditableChip(chip.key);
        const isDateChip = DATE_CHIP_KEYS.has(chip.key);
        const editorOpen = !mobile && openEditorKey === chip.key && hasChipEditor(chip.key);
        const chipId = `${idPrefix}chip-${chip.key}`;
        return (
          <span key={chip.key} className={mobile ? "relative inline-flex shrink-0 max-w-full" : "relative inline-flex max-w-full"}>
            <span className="inline-flex max-w-full items-center gap-1.5 rounded-full border border-neutral-700 bg-neutral-800 px-2.5 py-0.5 text-xs text-neutral-300">
              {editable ? (
                <button
                  id={chipId}
                  type="button"
                  aria-haspopup="dialog"
                  aria-expanded={mobile ? undefined : isDateChip ? undefined : editorOpen}
                  onClick={() => {
                    if (mobile) {
                      // Search/smart chips edit the bar's search field, which
                      // the sheet does not repeat.
                      if (chip.key === "search" || chip.key === "smart") {
                        document.getElementById(searchId)?.focus();
                        return;
                      }
                      if (chip.filter) setMobileFiltersOpen(true);
                      return;
                    }
                    if (!chip.filter) {
                      setOpenEditorKey(null);
                    } else if (isDateChip) {
                      setOpenEditorKey(null);
                      setDateOpenRequest((n) => n + 1);
                    } else {
                      setOpenEditorKey((key) => (key === chip.key ? null : chip.key));
                    }
                  }}
                  className="truncate text-left hover:text-neutral-100"
                >
                  {chip.text}
                </button>
              ) : (
                <span id={chipId} className="truncate">{chip.text}</span>
              )}
              <button
                type="button"
                onClick={() => {
                  if (!chip.filter) {
                    setOpenEditorKey(null);
                    return;
                  }
                  if (openEditorKey === chip.key) setOpenEditorKey(null);
                  removeFilter(chip.filter);
                }}
                aria-label={`Remove ${chip.name} filter`}
                className="text-neutral-400 hover:text-neutral-200"
              >
                ×
              </button>
            </span>
            {editorOpen && (
              <FilterChipEditor
                key={chip.key}
                idPrefix={idPrefix}
                editorKey={chip.key}
                anchorId={chipId}
                filters={filters}
                search={search}
                onTypeChange={changeType}
                onClose={(returnFocus) => closeEditor(returnFocus, chip.key)}
              />
            )}
          </span>
        );
      })}
      {hasActiveFilters && (
        <button
          type="button"
          onClick={() => setSaveFilterOpen(true)}
          className={mobile ? "shrink-0 text-xs text-indigo-300 hover:underline" : "text-xs text-indigo-300 hover:underline"}
        >
          Save
        </button>
      )}
      {activeFilters.length > 1 && (
        <button type="button" onClick={clearFilters} className={mobile ? "shrink-0 text-xs text-neutral-400 hover:underline" : "text-xs text-neutral-400 hover:underline"}>
          Clear all
        </button>
      )}
    </div>
  );

  const saveDialog = saveFilterOpen && (
    <SaveFilterDialog
      query={filters.filterQueryString}
      onClose={() => setSaveFilterOpen(false)}
    />
  );

  if (mobile) {
    return (
      <section aria-label={regionLabel} className="space-y-3">
        {searchForm}
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            aria-haspopup="dialog"
            aria-expanded={mobileFiltersOpen}
            onClick={() => setMobileFiltersOpen(true)}
            className="shrink-0 whitespace-nowrap rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
          >
            Filters ({activeFilters.length})
          </button>
          <SavedFiltersMenu idPrefix={idPrefix} filters={filters} align="right" />
        </div>
        {videoRemoved && !mobileFiltersOpen && (
          <p role="status" className="text-xs text-neutral-400">Video filters removed</p>
        )}
        {chipsRow}
        {saveDialog}
        {mobileFiltersOpen && (
          <MobileFilterSheet
            search={search}
            filters={filters}
            onTypeChange={changeType}
            videoRemoved={videoRemoved}
            onClose={() => setMobileFiltersOpen(false)}
          />
        )}
      </section>
    );
  }

  return (
    <section aria-label={regionLabel} className="space-y-4">
      <div className="flex flex-wrap items-end gap-3">
        {searchForm}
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
                  onClick={() => changeType(value)}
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
          openRequest={dateOpenRequest}
          updateFilters={updateFilters}
        />

        <FacetPicker
          id={`${idPrefix}location-filter`}
          label="Place"
          placeholder="Any place"
          searchPlaceholder="Search places…"
          options={facetsData?.location ?? []}
          selected={locationValues}
          onChange={(next) => updateFilters({ location: next })}
          className="w-44"
        />

        <FacetPicker
          id={`${idPrefix}person-filter`}
          label="Person"
          placeholder="All people"
          searchPlaceholder="Search people…"
          options={facetsData?.person ?? []}
          selected={personValues}
          onChange={(next) => updateFilters({ person: next })}
          className="w-44"
        />

        <AddFilterMenu idPrefix={idPrefix} filters={filters} onChoose={(key) => setOpenEditorKey(key)} />
        <SavedFiltersMenu idPrefix={idPrefix} filters={filters} />
      </div>
      {videoRemoved && (
        <p role="status" className="text-xs text-neutral-400">Video filters removed</p>
      )}
      {chipsRow}
      {saveDialog}
    </section>
  );
}
