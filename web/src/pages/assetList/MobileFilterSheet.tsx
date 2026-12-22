import Dialog from "../../components/Dialog";
import { DateFilter } from "./DateFilter";
import { FilterField } from "./FilterField";
import { buildFilterMenuGroups } from "./filterMenuGroups";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

// MobileFilterSheet is the phone filter editor. It opens from the collapsed
// bar's Filters (N) button and lists Type, Date, Person and Place first, then
// the "+ Filter" groups as collapsible sections with every filter's editor
// inline. Every change writes the URL immediately; Clear all and Show N
// results stay pinned at the bottom.
export function MobileFilterSheet({
  search,
  filters,
  onTypeChange,
  videoRemoved,
  onClose,
}: {
  search: SearchBox;
  filters: Filters;
  onTypeChange: (value: string) => void;
  videoRemoved: boolean;
  onClose: () => void;
}) {
  const {
    showDurationFilters, invalidDuration, invalidRange, capturedFrom, capturedTo, addedFromDay, addedToDay,
    addedFromRaw, addedToRaw, updateFilters, clearFilters, total, hasActiveFilters,
  } = filters;
  const groups = buildFilterMenuGroups(filters);
  const durationErrorId = "mobile-duration-filter-error";
  const fieldProps = {
    idPrefix: "mobile-",
    filters,
    search,
    onTypeChange,
    durationErrorId,
  };

  return (
    <Dialog
      variant="bottom"
      title="Filters"
      onClose={onClose}
      headerAction={
        <button
          type="button"
          aria-label="Close filters"
          onClick={onClose}
          className="rounded p-1 text-lg leading-none text-neutral-400 hover:text-neutral-100"
        >
          ×
        </button>
      }
    >
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-4 text-xs">
        {videoRemoved && <p role="status" className="text-neutral-400">Video filters removed</p>}
        <div role="group" aria-label="Type and date">
          <div className="space-y-2">
            <FilterField {...fieldProps} editorKey="mediaType" />
            {showDurationFilters && (
              <div className="flex gap-2">
                <div className="min-w-0 flex-1">
                  <FilterField {...fieldProps} editorKey="minDuration" />
                </div>
                <div className="min-w-0 flex-1">
                  <FilterField {...fieldProps} editorKey="maxDuration" />
                </div>
              </div>
            )}
          </div>
          {invalidDuration && (
            <p id={durationErrorId} role="status" className="mt-2 text-sm text-red-400">
              {invalidRange ? "Max length must be greater than min length." : "Enter a length like 30s, 2m or 1:30."}
            </p>
          )}
        </div>
        <DateFilter
          idPrefix="mobile-"
          capturedFrom={capturedFrom}
          capturedTo={capturedTo}
          addedFromDay={addedFromDay}
          addedToDay={addedToDay}
          addedFromRaw={addedFromRaw}
          addedToRaw={addedToRaw}
          inline
          updateFilters={updateFilters}
        />
        <FilterField {...fieldProps} editorKey="person" />
        <FilterField {...fieldProps} editorKey="location" locationLabel="Place" />
        <div className="space-y-2">
          {groups.map((group) => (
            <details key={group.label} open className="rounded border border-neutral-800 bg-neutral-900/60">
              <summary className="cursor-pointer px-3 py-2 font-medium text-neutral-200">
                {group.label}
              </summary>
              <div className="space-y-3 border-t border-neutral-800 p-3">
                {group.items.map((item) =>
                  item.boolean ? (
                    <label
                      key={item.key}
                      className={`flex items-center gap-2 ${item.disabled ? "text-neutral-500" : "text-neutral-200"}`}
                      title={item.disabled ? "Attribution isn't wired for this request" : undefined}
                    >
                      <input
                        type="checkbox"
                        checked={Boolean(item.active)}
                        disabled={item.disabled}
                        onChange={() => item.apply?.()}
                        className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
                      />
                      {item.label}
                    </label>
                  ) : (
                    <div key={item.key}>
                      <FilterField {...fieldProps} editorKey={item.key} />
                    </div>
                  ),
                )}
              </div>
            </details>
          ))}
        </div>
      </div>
      <div className="shrink-0 border-t border-neutral-800 bg-neutral-900 p-4">
        <div className="flex gap-2 text-xs">
          <button
            type="button"
            onClick={clearFilters}
            disabled={!hasActiveFilters}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-2 text-neutral-200 hover:bg-neutral-700 disabled:opacity-40"
          >
            Clear all
          </button>
          <button
            type="button"
            onClick={onClose}
            className="flex-1 rounded bg-indigo-600 px-3 py-2 font-medium text-white hover:bg-indigo-500"
          >
            Show {total} result{total === 1 ? "" : "s"}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
