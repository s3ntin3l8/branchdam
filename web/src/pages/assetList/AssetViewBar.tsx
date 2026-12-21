import { useFaceClusters, useFaceStatus } from "../../hooks/queries";
import ColumnPicker from "../../components/ColumnPicker";
import AssetViewControls from "../../components/AssetViewControls";
import { SECTION_OPTIONS } from "../../lib/assetSections";
import type { AssetColumn } from "../../lib/assetColumns";
import type { AssetView } from "../../lib/assetView";
import { type useAssetColumns } from "../../hooks/useAssetColumns";
import { SECTION_SORT_HINT, SECTIONS_OFF_HINT, SORT_OPTIONS } from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";

type Filters = ReturnType<typeof useAssetListFilters>;
type Columns = ReturnType<typeof useAssetColumns>;

// AssetViewBar is the Assets page's view row: sort, grouping, stacking,
// view/columns (or row height), Latest ingest and the result count.
export function AssetViewBar({
  filters,
  columns,
  offeredColumns,
  latestIngestPending,
  handleLatestIngest,
  changeSections,
  changeStack,
  changeView,
  changeRowHeight,
}: {
  filters: Filters;
  columns: Columns;
  offeredColumns: AssetColumn[];
  latestIngestPending: boolean;
  handleLatestIngest: () => void;
  changeSections: (next: string) => void;
  changeStack: (on: boolean) => void;
  changeView: (next: AssetView) => void;
  changeRowHeight: (next: number) => void;
}) {
  // The Person sections need face recognition on, or a named, visible person.
  const faceStatus = useFaceStatus();
  const { data: namedPeople } = useFaceClusters({ named: "yes", minAppearances: 0, limit: 1 });
  const peopleSections = faceStatus.data?.enabled === true || (namedPeople?.clusters?.length ?? 0) > 0;
  const {
    sectionSort, sort, changeSort, sortLocked, groupBy, sortOptions, grid, relevanceOrdered,
    sections, stackable, stackOn, view, rowHeight, total,
  } = filters;
  return (
    <section aria-label="View options" className="flex flex-wrap items-end gap-3">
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
      <AssetViewControls view={view} onViewChange={changeView} rowHeight={rowHeight} onRowHeightChange={changeRowHeight} />
      {view === "table" && (
        <ColumnPicker
          columns={offeredColumns}
          visible={columns.visible}
          onChange={columns.setColumnVisible}
          onReset={columns.reset}
        />
      )}
      <button
        type="button"
        disabled={latestIngestPending}
        onClick={handleLatestIngest}
        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
      >
        {latestIngestPending ? "Loading…" : "Latest ingest"}
      </button>
      <p className="ml-auto text-neutral-400">
        {total} result{total === 1 ? "" : "s"}
      </p>
    </section>
  );
}
