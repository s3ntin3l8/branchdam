import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useNavigationType, useSearchParams } from "react-router";
import { api } from "../api/client";
import { useMe } from "../hooks/queries";
import ConfirmDialog from "../components/ConfirmDialog";
import { collectionQueryFromParams } from "../lib/collectionParams";
import { useAssetColumns } from "../hooks/useAssetColumns";
import { KEEP_SCROLL, useListScroll } from "../hooks/useListScroll";
import { ASSET_COLUMNS, FIXED_COLUMNS_MIN_WIDTH, type AssetCellContext } from "../lib/assetColumns";
import { TAG_SUGGESTIONS_ID } from "../components/AssetRowEditors";
import { Toast } from "../components/faces";
import type { AssetSort } from "../api/types";
import ExportMetadataMenu from "../components/ExportMetadataMenu";
import { revealFrom } from "../hooks/useReveal";
import PeekProvider from "../components/PeekProvider";
import { storeAssetListQuery, storeAssetView, storeRowHeight, type AssetView } from "../lib/assetView";
import { LIST_PAGE_SIZE } from "../lib/listContext";
import { ListedAssetsContext, type ListedAssets } from "../hooks/useAssetLink";
import PublishConfirmDialog from "../components/PublishConfirmDialog";
import SaveCollectionDialog from "./assetList/SaveCollectionDialog";
import { useAssetListFilters, useAssetListToolbar } from "./assetList/useAssetListFilters";
import { useAssetSearchBox } from "./assetList/useAssetSearchBox";
import { useCollectionEdit } from "./assetList/useCollectionEdit";
import { useAssetRowActions } from "./assetList/useAssetRowActions";
import { AssetListFilterCard } from "./assetList/AssetListFilterCard";
import { AssetListStickyToolbar } from "./assetList/AssetListStickyToolbar";
import { AssetListBulkBar } from "./assetList/AssetListBulkBar";
import { AssetListResults } from "./assetList/AssetListResults";
import { errorMessage } from "../lib/errorMessage";

const PAGE_SIZE = LIST_PAGE_SIZE;
const SEARCH_DEBOUNCE_MS = 300;

export default function AssetListPage() {
  return <AssetList />;
}


function AssetList() {
  const [searchParams, setSearchParams] = useSearchParams();
  const searchString = searchParams.toString();
  const hasEditParam = searchParams.has("edit");
  useEffect(() => {
    if (!hasEditParam) {
      storeAssetListQuery(searchString);
    }
  }, [searchString, hasEditParam]);

  const { data: meData, isPending: mePending } = useMe();
  const myUserID = meData?.attributionUserId ?? 0;
  const [versionUploaderIds, setVersionUploaderIds] = useState<number[]>([]);
  const forgetCollectionRef = useRef<(params: URLSearchParams) => void>(() => {});
  const searchBox = useAssetSearchBox({
    searchParams,
    setSearchParams,
    SEARCH_DEBOUNCE_MS,
    forgetCollection: (params) => forgetCollectionRef.current(params),
  });
  const collectionEdit = useCollectionEdit({
    searchParams,
    setSearchParams,
    myUserID,
    mePending,
    searchInput: searchBox.searchInput,
    setSearchInput: searchBox.setSearchInput,
    searchKey: searchBox.searchKey,
    searchTimerRef: searchBox.searchTimer,
    commitSearch: searchBox.commitSearch,
  });
  useEffect(() => {
    forgetCollectionRef.current = collectionEdit.forgetCollection;
  }, [collectionEdit.forgetCollection]);
  const filters = useAssetListFilters({
    searchParams,
    setSearchParams,
    PAGE_SIZE,
    myUserID,
    meData,
    editing: collectionEdit.editing,
    collectionsData: collectionEdit.collectionsData,
    collectionsFetching: collectionEdit.collectionsFetching,
    openCollection: collectionEdit.openCollection,
    forgetCollection: collectionEdit.forgetCollection,
    searchTimerRef: searchBox.searchTimer,
    versionUploaderIds,
  });
  const rows = useAssetRowActions({
    searchParams,
    myUserID,
    meData,
    filterQuery: filters.filterQuery,
    assets: filters.assets,
    listedAssets: filters.listedAssets,
    lifecycleState: filters.lifecycleState,
    invalidDuration: filters.invalidDuration,
    listTotal: filters.listTotal,
    stacked: filters.stacked,
    grid: filters.grid,
    groupBy: filters.groupBy,
    sectionParams: filters.sectionParams,
    groupsParams: filters.groupsParams,
    sectioned: filters.sectioned,
    groupList: filters.groupList,
    versionUploaderIds,
    setVersionUploaderIds,
  });
  const toolbar = useAssetListToolbar(rows.someSelected, filters.isLoading);

  const {
    collectionsPending, collectionsFetching, openCollection, writableCollection, editing,
    saving, setSaving, myUploadsPending, removeCollectionChip, updateCollection, leaveEditMode, publishConfirm,
    savesNoFilters, saveToCollection,
  } = collectionEdit;
  // canSaveTo aliases the writer check so the save buttons narrow writableCollection.
  const canSaveTo = writableCollection?.queryValid === true && collectionEdit.canSaveTo;
  const {
    invalidDuration, collectionId, q, smart, smartStatus, sort, offset, grid, setRowHeight, sections,
    awaitingDefaults, groupBy, byPerson, stacked, filterQuery, mapEnabled, showOnMapTo, paged,
    groupList, sectionParams, sectionAssets, assets, total, isLoading, error, isError, smartUnavailable,
    tagCounts, formatUploadedBy, hasActiveFilters, hasNonLifecycleFilters, updateFilters, changeSort,
    clearFilters,
  } = filters;
  const {
    deleteAsset, restoreAsset, purgeTrash, trashView, isAdmin, purgeDialog, setPurgeDialog,
    purgeResolving, purgeResolveError, setPurgeResolveError, purgeNotice, archiveTarget, setArchiveTarget,
    openArchiveDialog, closeArchiveDialog, handleRestore, restoreTargetId, selectedIds, someSelected,
    batchDialog, setBatchDialog, batchPending, batchProgress, batchResolveError, setBatchResolveError,
    sectionError, filterKey, runBatchArchive, runPurge,
  } = rows;
  const {
    filterCardRef, toolbarRef, belowToolbarRef, toolbarVisible, toolbarFiltersOpen, setToolbarFiltersOpen,
  } = toolbar;

  const columns = useAssetColumns();
  const offeredColumns = ASSET_COLUMNS.filter((c) => !c.needsSmartSearch || smartStatus?.enabled === true);
  const shownColumns = offeredColumns.filter((c) => columns.visible.has(c.id));
  const qualityColumnShown = shownColumns.some((c) => c.id === "quality");
  const tableMinWidth = shownColumns.reduce((sum, c) => sum + c.minWidth, FIXED_COLUMNS_MIN_WIDTH);
  const { key: historyKey, state: historyState } = useLocation();
  // "Back to list" names the asset it came from, once per navigation: Back and
  // Forward to the entry restore the saved position instead.
  const navigationType = useNavigationType();
  const [revealedKey, setRevealedKey] = useState<string>();
  const markRevealed = useCallback(() => setRevealedKey(historyKey), [historyKey]);
  const reveal = useMemo(
    () => (navigationType === "POP" || revealedKey === historyKey ? undefined : revealFrom(historyState)),
    [navigationType, historyKey, historyState, revealedKey],
  );
  // then is it known whether the id is still sent.
  const collectionLoading = collectionId !== undefined && (collectionsPending || (collectionsFetching && !openCollection));

  const [editError, setEditError] = useState("");
  const cellContext: AssetCellContext = {
    formatUploadedBy,
    onRestore: handleRestore,
    onTrash: openArchiveDialog,
    restorePending: restoreAsset.isPending,
    restoreTargetId,
    restoreError: restoreAsset.isError ? restoreAsset.error : null,
    // The server's rule for these writes: any signed-in person.
    canEdit: meData?.kind === "user" && meData.authenticated,
    onEditError: setEditError,
  };
  const pendingSortFocus = useRef<AssetSort | null>(null);
  const sortFromHeader = (value: AssetSort, button: HTMLButtonElement) => {
    pendingSortFocus.current = document.activeElement === button ? value : null;
    changeSort(value);
  };

  const changeStack = (on: boolean) => {
    const nextParams = new URLSearchParams(searchParams);
    if (on) nextParams.delete("stack");
    else nextParams.set("stack", "false");
    nextParams.set("page", "1");
    setSearchParams(nextParams);
  };
  // Changing the view keeps the page, the collection and the selection.
  const changeView = (next: AssetView) => {
    storeAssetView(next);
    const nextParams = new URLSearchParams(searchParams);
    nextParams.set("view", next);
    setSearchParams(nextParams, { state: KEEP_SCROLL });
  };
  // Like the view, a choice of sections keeps the collection and selection.
  const changeSections = (next: string) => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.set("sections", next);
    setSearchParams(nextParams);
  };
  const changeRowHeight = (next: number) => {
    storeRowHeight(next);
    setRowHeight(next);
  };

  const pageRef = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (isLoading || pendingSortFocus.current === null) return;
    const restoreFocus = pendingSortFocus.current === sort && document.activeElement === document.body;
    pendingSortFocus.current = null;
    // An uncached sort briefly replaces the table with the loading state.
    if (restoreFocus) pageRef.current?.querySelector<HTMLButtonElement>("thead th[aria-sort] > button")?.focus();
  }, [isLoading, sort]);
  const listKey = `${filterKey}|${sort}|${sections}`;
  useListScroll(pageRef, {
    grid,
    ready: !awaitingDefaults && paged.data !== undefined,
  });

  const handlePageChange = (newPage: number) => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.set("page", String(newPage));
    setSearchParams(nextParams);
  };
  // "Empty trash" deletes every trashed asset the caller may delete, with
  // no filters: offer it only on the unfiltered trash view, so the count
  // the dialog confirms is the count it deletes. A filtered trash view
  // deletes by selection instead.
  const canEmptyTrash = trashView && !hasNonLifecycleFilters && !collectionId && total > 0;
  // Selects or deselects every asset of one section, loaded or not.
  const [latestIngestPending, setLatestIngestPending] = useState(false);
  const handleLatestIngest = async () => {
    setLatestIngestPending(true);
    setEditError("");
    try {
      const res = await api.latestIngest();
      if (res.count > 0 && res.from && res.to) {
        updateFilters({ addedFrom: res.from, addedTo: res.to });
      }
    } catch (err) {
      setEditError(`Could not load latest ingest: ${errorMessage(err)}`);
    } finally {
      setLatestIngestPending(false);
    }
  };
  // Each listed asset's position in the whole list, for its link's list
  // context. Every view reads the same list, so the detail page can step
  // through it in pages of the table's size.
  const positions = new Map<number, number>();
  // The person sections have no list to step through: an asset is in several.
  if (byPerson) {
    // No positions: the detail page then shows no previous and next.
  } else if (groupBy) for (const [position, a] of sectionAssets) positions.set(a.id, position);
  else assets.forEach((a, i) => positions.set(a.id, grid ? i : offset + i));
  const listed: ListedAssets = {
    search: searchParams.toString(),
    params: (groupBy && !byPerson ? sectionParams : filterQuery) ?? filterQuery,
    positions,
  };


  const content = (
    <div ref={pageRef} className="p-6 space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">Assets</h1>
          <p className="text-xs text-neutral-400 mt-0.5">
            {stacked
              ? `${total} row${total === 1 ? "" : "s"}, versions stacked`
              : `${total} total asset${total === 1 ? "" : "s"} indexed`}
          </p>
        </div>

        <div className="flex items-center gap-2">
          {canEmptyTrash && (
            <button
              type="button"
              onClick={() => {
                purgeTrash.reset();
                setPurgeResolveError(null);
                setPurgeDialog({ mode: "all", total });
              }}
              className="text-xs font-medium text-red-300 hover:bg-red-900/60 border border-red-800/80 rounded px-2.5 py-1 bg-red-950/60"
            >
              Empty trash
            </button>
          )}
          {!invalidDuration && <ExportMetadataMenu filterQuery={filterQuery} selectedIds={Array.from(selectedIds)} />}
          {mapEnabled && !invalidDuration && (hasActiveFilters || Boolean(collectionId)) && (
            <Link
              to={showOnMapTo}
              className="text-xs text-neutral-200 hover:text-neutral-100 border border-neutral-700 rounded px-2.5 py-1 bg-neutral-800 hover:bg-neutral-700"
            >
              Show on map
            </Link>
          )}
          {hasActiveFilters && (
            <button
              type="button"
              onClick={() => setSaving(true)}
              disabled={myUploadsPending || invalidDuration}
              className="disabled:opacity-50 text-xs text-neutral-200 hover:text-neutral-100 border border-neutral-700 rounded px-2.5 py-1 bg-neutral-800 hover:bg-neutral-700"
            >
              Save as collection
            </button>
          )}
          {hasActiveFilters && (
            <button
              onClick={clearFilters}
              className="text-xs text-amber-300 hover:bg-amber-900/60 border border-amber-800/60 rounded px-2.5 py-1 bg-amber-950/40"
            >
              Clear Filters
            </button>
          )}
        </div>
      </div>

      {collectionId && (
        <div className="flex flex-wrap items-center gap-2" aria-label="Open collection">
          <span className="inline-flex items-center gap-1.5 rounded-full border border-indigo-800/60 bg-indigo-950/40 px-2.5 py-0.5 text-xs text-indigo-300">
            Collection: {openCollection?.name ?? `#${collectionId}`}
            {!editing && (
              <button
                type="button"
                onClick={removeCollectionChip}
                aria-label="Remove collection"
                className="text-indigo-400 hover:text-indigo-300"
              >
                ×
              </button>
            )}
          </span>
          {editing && canSaveTo && (
            <>
              <button
                type="button"
                onClick={saveToCollection}
                disabled={myUploadsPending || updateCollection.isPending || invalidDuration}
                className="rounded bg-indigo-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {updateCollection.isPending ? "Saving…" : `Save to ${writableCollection.name}`}
              </button>
              <button
                type="button"
                onClick={() => leaveEditMode(writableCollection.id, writableCollection.query)}
                disabled={updateCollection.isPending}
                className="text-xs text-neutral-400 hover:underline disabled:opacity-50"
              >
                Cancel editing
              </button>
              {savesNoFilters && (
                <p role="note" className="text-xs text-neutral-400">
                  Without filters, the collection holds only its hand-picked assets.
                </p>
              )}
            </>
          )}
          {editing && !publishConfirm && updateCollection.isError && (
            <p role="alert" className="text-xs text-red-400">
              Could not save: {updateCollection.error.message}
            </p>
          )}
        </div>
      )}

      {publishConfirm && writableCollection && (
        <PublishConfirmDialog
          title={`Save filters of “${writableCollection.name}”?`}
          change={publishConfirm.change}
          confirmLabel="Save filters"
          onApply={publishConfirm.apply}
          onClose={publishConfirm.close}
        >
          <p>This collection publishes to Immich.</p>
        </PublishConfirmDialog>
      )}
      {saving && (
        <SaveCollectionDialog
          query={collectionQueryFromParams(searchParams, myUserID)}
          filtersPending={myUploadsPending || invalidDuration}
          onClose={() => setSaving(false)}
          onSaved={(id) => {
            setSaving(false);
            const nextParams = new URLSearchParams(searchParams);
            nextParams.set("collection", String(id));
            nextParams.delete("edit");
            setSearchParams(nextParams);
          }}
        />
      )}

      <AssetListFilterCard
        filterCardRef={filterCardRef}
        search={searchBox}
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

      {(toolbarVisible || someSelected) && (
        <div data-sticky-top className="sticky top-0 z-10 space-y-2">
          {toolbarVisible && (
            <AssetListStickyToolbar
              toolbarRef={toolbarRef}
              search={searchBox}
              filters={filters}
              changeView={changeView}
              toolbarFiltersOpen={toolbarFiltersOpen}
              setToolbarFiltersOpen={setToolbarFiltersOpen}
            />
          )}
          {someSelected && (
            <AssetListBulkBar
              rows={rows}
              filters={filters}
              writableCollection={writableCollection}
              collectionLoading={collectionLoading}
            />
          )}
        </div>
      )}

      <div ref={belowToolbarRef} className="space-y-6">
        {purgeNotice && (
        <p role="status" className="text-xs text-neutral-300">
          {purgeNotice}
        </p>
      )}

      {sectionError && (
        <p role="alert" className="text-xs text-red-400">
          {sectionError}
        </p>
      )}

      {editError && (
        <div className="fixed bottom-4 right-4 z-50 max-w-md">
          <Toast tone="error" message={editError} onDismiss={() => setEditError("")} />
        </div>
      )}
      <datalist id={TAG_SUGGESTIONS_ID}>
        {tagCounts.map((row) => (
          <option key={row.tag} value={row.tag} />
        ))}
      </datalist>

      {invalidDuration ? null : awaitingDefaults || isLoading ? (
        <div className="p-6 text-neutral-400">Loading assets…</div>
      ) : smartUnavailable ? (
        <div role="alert" className="rounded-lg border border-amber-800/60 bg-amber-950/40 p-4 text-sm text-amber-300">
          <p className="font-medium">Smart search engine unreachable</p>
          <p className="mt-1 text-xs text-neutral-400">{errorMessage(error)}</p>
        </div>
      ) : isError ? (
        <div className="p-6 text-red-400">Failed to load assets: {errorMessage(error)}</div>
      ) : (groupBy ? groupList?.length === 0 : assets.length === 0) ? (
        <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-8 text-center text-neutral-500">
          {smart ? (
            <>No footage matches &ldquo;{smart}&rdquo; with the selected filters.</>
          ) : q ? (
            <>No assets match &ldquo;{q}&rdquo; with the selected filters.</>
          ) : (
            "No assets match the selected filters."
          )}
        </div>
      ) : (
        <AssetListResults
          filters={filters}
          rows={rows}
          shownColumns={shownColumns}
          qualityColumnShown={qualityColumnShown}
          tableMinWidth={tableMinWidth}
          cellContext={cellContext}
          sortFromHeader={sortFromHeader}
          listKey={listKey}
          historyKey={historyKey}
          reveal={reveal}
          markRevealed={markRevealed}
          handlePageChange={handlePageChange}
        />
      )}
      </div>

      {archiveTarget && (
        <ConfirmDialog
          titleId="archive-asset-title"
          title="Trash Asset"
          body={
            <>
              Move <strong className="text-amber-300">{archiveTarget.fileName}</strong> to{" "}
              <code className="text-amber-300">.trash/</code>? The media node and any linked Tier-2 export copies
              will be removed from their original locations, marked{" "}
              <code className="text-amber-300">TRASHED</code>, and auto-purged after 30 days unless restored.
            </>
          }
          confirmLabel="Confirm Trash"
          pendingLabel="Trashing…"
          isPending={deleteAsset.isPending}
          error={deleteAsset.isError ? deleteAsset.error : undefined}
          errorLabel="Failed to trash"
          onConfirm={() => {
            deleteAsset.mutate(archiveTarget.id, {
              onSuccess: () => setArchiveTarget(null),
            });
          }}
          onCancel={closeArchiveDialog}
        />
      )}

      {batchDialog && (
        <ConfirmDialog
          titleId="batch-archive-title"
          title="Trash Selected Assets"
          body={
            batchPending && batchProgress
              ? `Trashing ${batchProgress.done}/${batchProgress.total}…`
              : batchDialog.selectAllMatching
                ? batchDialog.count === undefined
                  ? "Are you sure you want to trash all matching assets? Each will be moved to .trash/, marked TRASHED, and auto-purged after 30 days unless restored."
                  : `Are you sure you want to trash all ${batchDialog.count} matching asset${batchDialog.count === 1 ? "" : "s"}? Each will be moved to .trash/, marked TRASHED, and auto-purged after 30 days unless restored.`
                : `Are you sure you want to trash ${batchDialog.ids.length} asset${batchDialog.ids.length === 1 ? "" : "s"}? Each will be moved to .trash/, marked TRASHED, and auto-purged after 30 days unless restored.`
          }
          confirmLabel="Confirm Trash"
          pendingLabel="Trashing…"
          isPending={batchPending}
          error={batchResolveError ?? undefined}
          errorLabel="Failed to trash"
          onConfirm={() => {
            void runBatchArchive();
          }}
          onCancel={() => {
            setBatchDialog(null);
            setBatchResolveError(null);
          }}
        />
      )}

      {purgeDialog && (
        <ConfirmDialog
          titleId="purge-trash-title"
          title={purgeDialog.mode === "all" ? "Empty Trash" : "Delete Permanently"}
          body={
            <>
              <p>
                {purgeDialog.mode === "all"
                  ? isAdmin
                    ? `Permanently delete all ${purgeDialog.total} trashed asset${purgeDialog.total === 1 ? "" : "s"}?`
                    : "Permanently delete every trashed asset you uploaded?"
                  : purgeDialog.selectAllMatching
                    ? purgeDialog.count === undefined
                      ? "Permanently delete all matching trashed assets?"
                      : `Permanently delete all ${purgeDialog.count} matching trashed asset${purgeDialog.count === 1 ? "" : "s"}?`
                    : `Permanently delete ${purgeDialog.ids.length} trashed asset${purgeDialog.ids.length === 1 ? "" : "s"}?`}
              </p>
              <p className="mt-2">
                Their files are removed from disk, including originals in the master archive, and they can no longer be
                restored. This cannot be undone.
              </p>
            </>
          }
          confirmLabel="Delete permanently"
          pendingLabel="Deleting…"
          isPending={purgeResolving || purgeTrash.isPending}
          error={purgeResolveError ?? (purgeTrash.isError ? purgeTrash.error : undefined)}
          errorLabel="Failed to delete"
          onConfirm={() => {
            void runPurge();
          }}
          onCancel={() => {
            setPurgeDialog(null);
            setPurgeResolveError(null);
          }}
        />
      )}
    </div>
  );

  // PeekProvider sits inside, so the peek's own link has the context too.
  return (
    <ListedAssetsContext.Provider value={listed}>
      <PeekProvider>{content}</PeekProvider>
    </ListedAssetsContext.Provider>
  );
}
