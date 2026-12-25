import BulkSelectionBar, { SelectionSummary } from "../../components/BulkSelectionBar";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetRowActions } from "./useAssetRowActions";
import { type useCollectionEdit } from "./useCollectionEdit";

type Filters = ReturnType<typeof useAssetListFilters>;
type Rows = ReturnType<typeof useAssetRowActions>;
type CollectionEdit = ReturnType<typeof useCollectionEdit>;

export function AssetListBulkBar({
  rows,
  filters,
  writableCollection,
  collectionLoading,
}: {
  rows: Rows;
  filters: Filters;
  writableCollection: CollectionEdit["writableCollection"];
  collectionLoading: boolean;
}) {
  const {
    trashView, selectedIds, matchingCount, selectAllMatching, allSelectableSelected, rangeNote,
    selectAllMatchingAssets, batchError, clearSelection, purgeTrash, setPurgeResolveError, setPurgeDialog,
    resolveMatchingIds, setSectionSelection, setBatchResolveError, setBatchDialog, filterKey,
  } = rows;
  const { currentBulkFilter, filterQuery } = filters;
  return trashView ? (
    <div className="flex flex-wrap items-center justify-between gap-4 rounded-lg border border-indigo-800/60 bg-indigo-950/60 px-4 py-2 text-xs">
      <SelectionSummary
        selectedCount={selectedIds.size}
        totalMatching={matchingCount}
        selectAllMatching={selectAllMatching}
        canSelectAllMatching={!selectAllMatching && allSelectableSelected && matchingCount !== undefined && matchingCount > selectedIds.size}
        note={rangeNote}
        onSelectAllMatching={selectAllMatchingAssets}
        countClassName="text-indigo-200"
      />
      <div className="flex items-center gap-3">
        {batchError && (
          <span className="text-red-400">
            {batchError.count} failed to trash: {batchError.message}
          </span>
        )}
        <button
          type="button"
          onClick={clearSelection}
          className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-300 hover:bg-neutral-700"
        >
          Clear
        </button>
        <button
          type="button"
          onClick={() => {
            purgeTrash.reset();
            setPurgeResolveError(null);
            setPurgeDialog({
              mode: "selected",
              selectAllMatching,
              count: selectAllMatching ? matchingCount : selectedIds.size,
              ids: Array.from(selectedIds),
              filterQuery,
            });
          }}
          className="rounded border border-red-800/80 bg-red-950/60 px-2.5 py-1 font-medium text-red-300 hover:bg-red-900/60"
        >
          Delete permanently
        </button>
      </div>
    </div>
  ) : (
    <BulkSelectionBar
      key={filterKey}
      selectedCount={selectedIds.size}
      totalMatching={matchingCount}
      selectAllMatching={selectAllMatching}
      selectedIds={Array.from(selectedIds)}
      currentFilter={currentBulkFilter}
      collectionLoading={collectionLoading}
      resolveMatchingIds={resolveMatchingIds}
      writableCollection={writableCollection}
      onRemoveFromCollection={() => {
        clearSelection();
        setSectionSelection({ key: "", ids: new Map() });
      }}
      note={rangeNote}
      batchError={batchError}
      onSelectAllMatching={selectAllMatchingAssets}
      onClearSelection={clearSelection}
      onTrashSelected={() => {
        setBatchResolveError(null);
        setBatchDialog({
          selectAllMatching,
          count: selectAllMatching ? matchingCount : selectedIds.size,
          ids: Array.from(selectedIds),
          filterQuery,
        });
      }}
    />
  );
}
