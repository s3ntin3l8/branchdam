import type { RefObject } from "react";
import type { AssetColumn } from "../../lib/assetColumns";
import type { AssetView } from "../../lib/assetView";
import { type useAssetColumns } from "../../hooks/useAssetColumns";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";
import { AssetListMoreFilters } from "./AssetListMoreFilters";
import { AssetFilterBar } from "./AssetFilterBar";
import { AssetViewBar } from "./AssetViewBar";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;
type Columns = ReturnType<typeof useAssetColumns>;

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
  const { panelOpen } = filters;
  return (
    <div ref={filterCardRef} className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 space-y-4 text-xs">
      <AssetFilterBar idPrefix="" search={search} filters={filters} />
      <div className="border-t border-neutral-800 pt-4">
        <AssetViewBar
          filters={filters}
          columns={columns}
          offeredColumns={offeredColumns}
          latestIngestPending={latestIngestPending}
          handleLatestIngest={handleLatestIngest}
          changeSections={changeSections}
          changeStack={changeStack}
          changeView={changeView}
          changeRowHeight={changeRowHeight}
        />
      </div>
      {panelOpen && (
        <section id="more-filters" aria-label="More filters" className="space-y-4 border-t border-neutral-800 pt-4">
          <AssetListMoreFilters idPrefix="" myUserID={myUserID} filters={filters} />
        </section>
      )}
    </div>
  );
}
