import { useState } from "react";
import { useFaceClusters, useFaceStatus } from "../../hooks/queries";
import { useIsPhone } from "../../hooks/useIsPhone";
import ColumnPicker from "../../components/ColumnPicker";
import Dialog from "../../components/Dialog";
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
// view/columns (or row height), Latest ingest and the result count. On phones
// it collapses to a View button that opens a bottom sheet with the same
// controls, next to the result count.
type AssetViewBarProps = {
  filters: Filters;
  columns: Columns;
  offeredColumns: AssetColumn[];
  latestIngestPending: boolean;
  handleLatestIngest: () => void;
  changeSections: (next: string) => void;
  changeStack: (on: boolean) => void;
  changeView: (next: AssetView) => void;
  changeRowHeight: (next: number) => void;
};

// The bar remounts when the layout crosses the sm breakpoint, so the View
// sheet closes instead of reappearing on rotation back.
export function AssetViewBar(props: AssetViewBarProps) {
  const isPhone = useIsPhone();
  return <AssetViewBarContent key={isPhone ? "phone" : "desktop"} isPhone={isPhone} {...props} />;
}

function AssetViewBarContent({
  filters,
  columns,
  offeredColumns,
  latestIngestPending,
  handleLatestIngest,
  changeSections,
  changeStack,
  changeView,
  changeRowHeight,
  isPhone,
}: AssetViewBarProps & { isPhone: boolean }) {
  // The Person sections need face recognition on, or a named, visible person.
  const faceStatus = useFaceStatus();
  const { data: namedPeople } = useFaceClusters({ named: "yes", minAppearances: 0, limit: 1 });
  const [viewSheetOpen, setViewSheetOpen] = useState(false);
  const peopleSections = faceStatus.data?.enabled === true || (namedPeople?.clusters?.length ?? 0) > 0;
  const {
    sectionSort, sort, changeSort, sortLocked, groupBy, sortOptions, grid, relevanceOrdered,
    sections, stackable, stackOn, view, rowHeight, total,
  } = filters;

  const sortControl = (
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
  );
  const sectionsControl = grid && (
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
  );
  const stackControl = stackable && (
    <label className="flex items-center gap-2 py-1.5 text-neutral-300">
      <input
        type="checkbox"
        checked={stackOn}
        onChange={(e) => changeStack(e.target.checked)}
        className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
      />
      Stack versions
    </label>
  );
  const viewControls = (
    <AssetViewControls view={view} onViewChange={changeView} rowHeight={rowHeight} onRowHeightChange={changeRowHeight} />
  );
  const latestIngestButton = (
    <button
      type="button"
      disabled={latestIngestPending}
      onClick={handleLatestIngest}
      className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
    >
      {latestIngestPending ? "Loading…" : "Latest ingest"}
    </button>
  );
  const resultCount = (
    <p className="ml-auto text-neutral-400">
      {total} result{total === 1 ? "" : "s"}
    </p>
  );

  if (isPhone) {
    return (
      <section aria-label="View options" className="flex items-center gap-3">
        <button
          type="button"
          aria-haspopup="dialog"
          aria-expanded={viewSheetOpen}
          onClick={() => setViewSheetOpen(true)}
          className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
        >
          View
        </button>
        {resultCount}
        {viewSheetOpen && (
          <Dialog
            variant="bottom"
            title="View"
            onClose={() => setViewSheetOpen(false)}
            headerAction={
              <button
                type="button"
                aria-label="Close view"
                onClick={() => setViewSheetOpen(false)}
                className="rounded p-1 text-lg leading-none text-neutral-400 hover:text-neutral-100"
              >
                ×
              </button>
            }
          >
            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-4 text-xs">
              {sortControl}
              {sectionsControl}
              {stackControl}
              {viewControls}
              {view === "table" && (
                <ColumnPicker
                  columns={offeredColumns}
                  visible={columns.visible}
                  onChange={columns.setColumnVisible}
                  onReset={columns.reset}
                />
              )}
              {latestIngestButton}
            </div>
          </Dialog>
        )}
      </section>
    );
  }

  return (
    <section aria-label="View options" className="flex flex-wrap items-end gap-3">
      {sortControl}
      {sectionsControl}
      {stackControl}
      {viewControls}
      {view === "table" && (
        <ColumnPicker
          columns={offeredColumns}
          visible={columns.visible}
          onChange={columns.setColumnVisible}
          onReset={columns.reset}
        />
      )}
      {latestIngestButton}
      {resultCount}
    </section>
  );
}
