import { Fragment } from "react";
import { Link, type LinkProps } from "react-router";
import type { Asset, AssetSort } from "../../api/types";
import { ListedQualityBadge } from "../../components/AssetQuality";
import PublishStateBadge from "../../components/PublishStateBadge";
import FrameSetBadge from "../../components/FrameSetBadge";
import { formatMediaTime, logColorProfileLabel } from "../../lib/videoMetadata";
import AssetGrid from "../../components/AssetGrid";
import VersionRows from "../../components/VersionRows";
import { PeekRow, PeekThumbnail } from "../../components/PeekTable";
import AssetSectionGrid from "../../components/AssetSectionGrid";
import { isVideo } from "../../lib/assetView";
import { useAssetLink } from "../../hooks/useAssetLink";
import type { AssetCellContext, AssetColumn, AssetColumnSort } from "../../lib/assetColumns";
import type { Reveal } from "../../hooks/useReveal";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetRowActions } from "./useAssetRowActions";

type Filters = ReturnType<typeof useAssetListFilters>;
type Rows = ReturnType<typeof useAssetRowActions>;

function AssetColumnHeader({ label, order, sort, onSort }: {
  label: string;
  order?: AssetColumnSort;
  sort: AssetSort;
  onSort: (value: AssetSort, button: HTMLButtonElement) => void;
}) {
  const active = order?.includes(sort);
  const direction = sort.endsWith("_asc") ? "ascending" : "descending";
  const next = order && sort === order[0] ? order[1] : order?.[0];
  return (
    <th scope="col" className="py-2 pr-4" aria-sort={active ? direction : undefined}>
      {order ? (
        <button
          type="button"
          aria-disabled={!next || undefined}
          title={!next ? "Quality is always ordered best first" : undefined}
          className={`relative rounded-sm bg-neutral-800 text-neutral-300 ring-4 ring-neutral-800 focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-sky-400${next ? " cursor-pointer hover:bg-neutral-700 hover:text-neutral-100 hover:ring-neutral-700" : ""}${active ? " -mr-3 pr-3" : ""}`}
          onClick={(event) => { if (next) onSort(next, event.currentTarget); }}
        >
          {label}
          {active && (
            <span aria-hidden="true" className="absolute right-0 top-0">
              {direction === "ascending" ? "↑" : "↓"}
            </span>
          )}
        </button>
      ) : label}
    </th>
  );
}

// AssetRowLink is a link to a listed asset. It is its own component so it can
// read the list context the list provides around its rows.
function AssetRowLink({ id, startMs, ...props }: { id: number; startMs?: number } & Omit<LinkProps, "to" | "state" | "id">) {
  const assetLink = useAssetLink();
  return <Link {...props} {...assetLink(id, startMs === undefined ? undefined : { startMs: String(startMs) })} />;
}

export function AssetListResults({
  filters,
  rows,
  shownColumns,
  qualityColumnShown,
  tableMinWidth,
  cellContext,
  sortFromHeader,
  listKey,
  historyKey,
  reveal,
  markRevealed,
  handlePageChange,
}: {
  filters: Filters;
  rows: Rows;
  shownColumns: AssetColumn[];
  qualityColumnShown: boolean;
  tableMinWidth: number;
  cellContext: AssetCellContext;
  sortFromHeader: (value: AssetSort, button: HTMLButtonElement) => void;
  listKey: string;
  historyKey: string;
  reveal: Reveal | undefined;
  markRevealed: () => void;
  handlePageChange: (newPage: number) => void;
}) {
  const {
    groupBy, groupList, groups, sectioned, grid, rowHeight, filterQuery, sort, offset, page, assets, total,
    totalPages, stacked, infinite, loadMore, setVisibleAssets, onScroll, smartStatus,
  } = filters;
  const {
    folded, gridStackView, selectedIds, selectAllMatching, canSelect, toggleRow, selectRange, clearSelection,
    selectAllMatchingAssets, foldedSectionIds, busySection, selectSection, expanded, toggleExpanded,
    onVersionRows, displayAssets, selectAllRef, allSelectableSelected, selectableIds, toggleSelectAll, trashView,
  } = rows;

  // One table row; version marks a row expanded under its original.
  const renderRow = (a: Asset, version: boolean) => (
    <PeekRow asset={a} className={`border-b border-neutral-900 hover:bg-neutral-900 ${version ? "bg-neutral-900/40" : ""}`} data-version={version || undefined}>
      <td className="py-2 pr-4">
        <input
          type="checkbox"
          aria-label={`Select ${a.fileName}`}
          checked={selectAllMatching ? canSelect(a) : selectedIds.has(a.id)}
          disabled={!canSelect(a) || selectAllMatching}
          title={selectAllMatching ? "Clear 'select all matching' to deselect individual assets" : undefined}
          onChange={() => toggleRow(a.id)}
          className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0 disabled:opacity-40"
        />
      </td>
      <td className="py-2 pr-4">
        <PeekThumbnail asset={a} />
      </td>
      <td className={`py-2 pr-4 ${version ? "pl-8" : ""}`}>
        {version && (
          <span aria-hidden="true" className="mr-1.5 text-xs text-neutral-400">
            ↳
          </span>
        )}
        <AssetRowLink id={a.id} className="text-sky-400 hover:underline font-mono text-xs">
          {a.filePath}
        </AssetRowLink>
        {smartStatus?.enabled && !qualityColumnShown && <ListedQualityBadge score={a.qualityScore} className="ml-2" />}
        {a.frameSet && <FrameSetBadge frameSet={a.frameSet} className="ml-2" />}
        <PublishStateBadge state={a.publishState} className="ml-2" />
        {a.cameraPair && (
          <span className="ml-2 inline-flex items-center rounded border border-neutral-700 bg-neutral-900 px-1.5 py-0.5 text-[10px] font-medium text-neutral-100">
            RAW+JPEG
          </span>
        )}
        {logColorProfileLabel(a.colorProfile) && (
          <span className="ml-2 inline-flex items-center rounded border border-neutral-700 bg-neutral-900 px-1.5 py-0.5 text-[10px] font-medium text-neutral-100">
            {logColorProfileLabel(a.colorProfile)}
          </span>
        )}
        {!version && (a.stackCount ?? 0) > 0 && (
          <button
            type="button"
            aria-expanded={expanded.has(a.id)}
            aria-label={`+${a.stackCount} version${a.stackCount === 1 ? "" : "s"} of ${a.fileName}`}
            onClick={() => toggleExpanded(a.id)}
            className="ml-2 rounded-full border border-neutral-700 bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300 hover:bg-neutral-700"
          >
            +{a.stackCount} version{a.stackCount === 1 ? "" : "s"}
          </button>
        )}
        {a.smartMatch && isVideo(a) && (
          <div className="mt-0.5 text-xs text-neutral-300" data-testid={`smart-match-${a.id}`}>
            match at {formatMediaTime(a.smartMatch.frameMs)}
          </div>
        )}
        {a.transcriptMatch && (
          <AssetRowLink
            id={a.id}
            startMs={a.transcriptMatch.startMs}
            className="mt-1 line-clamp-2 max-w-[56ch] break-words text-xs text-sky-400 hover:underline"
          >
            At {formatMediaTime(a.transcriptMatch.startMs)} · “{a.transcriptMatch.text}”
          </AssetRowLink>
        )}
      </td>
      {shownColumns.map((c) => (
        <td key={c.id} className={`py-2 pr-4 text-xs ${c.cellClassName ?? ""}`}>
          {c.cell(a, cellContext)}
        </td>
      ))}
    </PeekRow>
  );

  return groupBy ? (
    <AssetSectionGrid
      // A different list starts over: its layout has nothing to keep.
      key={listKey}
      groupBy={groupBy}
      groups={folded ? folded.groups : (groupList ?? [])}
      truncated={groups.data?.truncated === true}
      assets={folded ? folded.assets : sectioned.assets}
      onWant={(ranges) =>
        sectioned.want(
          folded
            ? ranges.map((r) => ({
                start: folded.serverPosition(r.start),
                end: folded.serverPosition(r.end - 1) + 1,
                first: folded.serverPosition(r.first),
                last: folded.serverPosition(r.last),
              }))
            : ranges,
        )
      }
      loadFailed={sectioned.failed}
      onRetry={sectioned.retry}
      rowHeight={rowHeight}
      restoreKey={historyKey}
      reveal={reveal}
      onRevealed={markRevealed}
      selectedIds={selectedIds}
      selectAllMatching={selectAllMatching}
      canSelect={canSelect}
      onToggle={toggleRow}
      onSelectRange={selectRange}
      onClearSelection={clearSelection}
      onSelectAllMatching={trashView ? undefined : selectAllMatchingAssets}
      sectionIds={foldedSectionIds}
      busySection={busySection}
      onSelectSection={(group, select) => void selectSection(folded?.original(group.key) ?? group, select)}
      stacks={gridStackView}
    />
  ) : grid ? (
    <AssetGrid
      // As below. It also restores this entry's position on mounting.
      key={listKey}
      assets={displayAssets}
      stacks={gridStackView}
      rowHeight={rowHeight}
      restoreKey={historyKey}
      reveal={reveal}
      onRevealed={markRevealed}
      selectedIds={selectedIds}
      selectAllMatching={selectAllMatching}
      canSelect={canSelect}
      onToggle={toggleRow}
      onSelectRange={selectRange}
      onClearSelection={clearSelection}
      onSelectAllMatching={trashView ? undefined : selectAllMatchingAssets}
      hasMore={infinite.hasNextPage}
      busy={infinite.isFetchingNextPage}
      loadFailed={infinite.isFetchNextPageError}
      onLoadMore={loadMore}
      onVisibleChange={setVisibleAssets}
      onScroll={onScroll}
    />
  ) : (
    <>
      <div className="overflow-x-auto" data-peek-list>
      <table className="w-full text-left text-sm" style={{ minWidth: tableMinWidth }}>
        <thead className="border-b border-neutral-800 text-neutral-400">
          <tr>
            <th className="py-2 pr-4">
              <input
                ref={selectAllRef}
                type="checkbox"
                aria-label="Select all on this page"
                checked={allSelectableSelected}
                disabled={selectableIds.length === 0 || selectAllMatching}
                title={selectAllMatching ? "Clear 'select all matching' to deselect individual assets" : undefined}
                onChange={toggleSelectAll}
                className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0 disabled:opacity-40"
              />
            </th>
            <th className="py-2 pr-4"></th>
            <AssetColumnHeader label="File name" order={["name_asc", "name_desc"]} sort={sort} onSort={sortFromHeader} />
            {shownColumns.map((c) => (
              <AssetColumnHeader key={c.id} label={c.label} order={c.sort} sort={sort} onSort={sortFromHeader} />
            ))}
          </tr>
        </thead>
        <tbody>
          {assets.map((a) => (
            <Fragment key={a.id}>
              {renderRow(a, false)}
              {stacked && (a.stackCount ?? 0) > 0 && expanded.has(a.id) && (
                <VersionRows
                  assetId={a.id}
                  params={filterQuery}
                  columnCount={shownColumns.length + 3}
                  onRows={onVersionRows}
                  renderRow={(v) => <Fragment key={v.id}>{renderRow(v, true)}</Fragment>}
                />
              )}
            </Fragment>
          ))}
        </tbody>
      </table>
      </div>

      {/* PAGINATION CONTROLS */}
      <div className="flex items-center justify-between pt-4 border-t border-neutral-800 text-xs text-neutral-400">
        <div>
          Showing {Math.min(offset + 1, total)} to {Math.min(offset + assets.length, total)} of {total} items
        </div>
        <div className="flex items-center space-x-2">
          <button
            aria-label="Previous page"
            disabled={page <= 1}
            onClick={() => handlePageChange(page - 1)}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
          >
            Previous
          </button>
          <span className="px-2 font-mono">
            Page {page} of {totalPages}
          </span>
          <button
            aria-label="Next page"
            disabled={page >= totalPages}
            onClick={() => handlePageChange(page + 1)}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
          >
            Next
          </button>
        </div>
      </div>
    </>
  );
}
