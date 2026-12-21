import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useNavigationType, useSearchParams, type LinkProps } from "react-router";
import { api } from "../api/client";
import { useFaceClusters, useFaceStatus, useMe, usePeople } from "../hooks/queries";
import ConfirmDialog from "../components/ConfirmDialog";
import LocationSelect from "../components/LocationSelect";
import BulkSelectionBar, { SelectionSummary } from "../components/BulkSelectionBar";
import { collectionQueryFromParams } from "../lib/collectionParams";
import { ListedQualityBadge } from "../components/AssetQuality";
import ColumnPicker from "../components/ColumnPicker";
import { useAssetColumns } from "../hooks/useAssetColumns";
import { KEEP_SCROLL, useListScroll } from "../hooks/useListScroll";
import { ASSET_COLUMNS, FIXED_COLUMNS_MIN_WIDTH, type AssetCellContext, type AssetColumnSort } from "../lib/assetColumns";
import { TAG_SUGGESTIONS_ID } from "../components/AssetRowEditors";
import { Toast } from "../components/faces";
import FrameSetBadge from "../components/FrameSetBadge";
import type { Asset, AssetSort } from "../api/types";
import ExportMetadataMenu from "../components/ExportMetadataMenu";
import { formatMediaTime, logColorProfileLabel } from "../lib/videoMetadata";
import AssetGrid from "../components/AssetGrid";
import { revealFrom } from "../hooks/useReveal";
import VersionRows from "../components/VersionRows";
import PeekProvider from "../components/PeekProvider";
import { PeekRow, PeekThumbnail } from "../components/PeekTable";
import AssetViewControls from "../components/AssetViewControls";
import AssetSectionGrid from "../components/AssetSectionGrid";
import { SECTION_OPTIONS } from "../lib/assetSections";
import { isVideo, storeAssetListQuery, storeAssetView, storeRowHeight, type AssetView } from "../lib/assetView";
import { LIST_PAGE_SIZE } from "../lib/listContext";
import { ListedAssetsContext, useAssetLink, type ListedAssets } from "../hooks/useAssetLink";
import {
  COLOR_PROFILE_OPTIONS,
  DURATION_FIELDS,
  FPS_OPTIONS,
  HDR_OPTIONS,
  LABEL_OPTIONS,
  MEDIA_TYPE_OPTIONS,
  QUALITY_THRESHOLDS,
  SORT_OPTIONS,
} from "./assetList/options";
import SaveCollectionDialog from "./assetList/SaveCollectionDialog";
import { useAssetListFilters, useAssetListToolbar } from "./assetList/useAssetListFilters";
import { useAssetSearchBox } from "./assetList/useAssetSearchBox";
import { useCollectionEdit } from "./assetList/useCollectionEdit";
import { useAssetRowActions } from "./assetList/useAssetRowActions";

const PAGE_SIZE = LIST_PAGE_SIZE;
const SEARCH_DEBOUNCE_MS = 300;
const MAX_TOOLBAR_CHIPS = 2;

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

const SECTION_SORT_HINT = "Each section is ordered newest capture first";
const SECTIONS_OFF_HINT = "Sections are off while results are ordered by relevance";

// AssetRowLink is a link to a listed asset. It is its own component so it can
// read the list context the list provides around its rows.
function AssetRowLink({ id, startMs, ...props }: { id: number; startMs?: number } & Omit<LinkProps, "to" | "state" | "id">) {
  const assetLink = useAssetLink();
  return <Link {...props} {...assetLink(id, startMs === undefined ? undefined : { startMs: String(startMs) })} />;
}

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
    mode, searchInput, showModeToggle, commitSearch, onSearchChange, switchMode,
  } = searchBox;
  const {
    collectionsPending, collectionsFetching, openCollection, ownedCollection, editing,
    saving, setSaving, myUploadsPending, removeCollectionChip, updateCollection, leaveEditMode,
    savesNoFilters, saveToCollection,
  } = collectionEdit;
  // canSaveTo aliases the ownership check so the save buttons narrow ownedCollection.
  const canSaveTo = ownedCollection?.queryValid === true;
  const {
    cameraMake, cameraModel, mediaType, showDurationFilters, minLength, maxLength, invalidMin, invalidMax,
    invalidRange, invalidDuration, graphStatus, storageLocationId, lifecycleState, unlinkedOnly,
    undescribed, effectiveMyUploads, collectionId, q, tag, person, location, capturedFrom, capturedTo, addedFromDay,
    addedToDay, minRating, label, hasMetadataConflicts, editedNotExported, smart, smartStatus, smartAvailable,
    minQuality, minAltitude, maxAltitude, hdr, colorProfile, fpsOption, sortOptions, sort, page, offset, view,
    grid, rowHeight, setRowHeight, sections, awaitingDefaults, relevanceOrdered, groupBy, sectionSort, sortLocked,
    byPerson, stackable, stackOn, stacked, filterQuery, currentBulkFilter, mapEnabled, showOnMapTo, paged, infinite, groups,
    groupList, sectioned, sectionParams, sectionAssets, assets, total, totalPages, isLoading, error, isError, smartUnavailable,
    tagCounts, cameraMakes, cameraModels, locations, loadMore, onScroll, setVisibleAssets, formatUploadedBy, activeFilters,
    panelFilterCount, hasActiveFilters, hasNonLifecycleFilters, panelOpen, setPanelOpen, updateFilters, changeSort,
    clearFilters, removeFilter,
  } = filters;
  const {
    deleteAsset, restoreAsset, purgeTrash, trashView, isAdmin, canSelect, purgeDialog, setPurgeDialog,
    purgeResolving, purgeResolveError, setPurgeResolveError, purgeNotice, archiveTarget, setArchiveTarget,
    openArchiveDialog, closeArchiveDialog, handleRestore, restoreTargetId, selectedIds, selectAllMatching,
    batchDialog, setBatchDialog, batchPending, batchProgress, batchResolveError, setBatchResolveError, batchError,
    someSelected, allSelectableSelected, selectableIds, rangeNote, selectAllRef, matchingCount, toggleRow, selectRange,
    toggleSelectAll, selectAllMatchingAssets, resolveMatchingIds, clearSelection, selectSection, setSectionSelection,
    foldedSectionIds, busySection,
    sectionError, filterKey, expanded, toggleExpanded, onVersionRows, displayAssets, folded, gridStackView,
    runBatchArchive, runPurge,
  } = rows;
  const {
    filterCardRef, toolbarRef, belowToolbarRef, toolbarVisible, toolbarFiltersOpen, setToolbarFiltersOpen,
  } = toolbar;

  const { data: peopleData } = usePeople();
  // The Person sections need face recognition on, or a named, visible person.
  const faceStatus = useFaceStatus();
  const { data: namedPeople } = useFaceClusters({ named: "yes", minAppearances: 0, limit: 1 });
  const peopleSections = faceStatus.data?.enabled === true || (namedPeople?.clusters?.length ?? 0) > 0;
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
      setEditError(`Could not load latest ingest: ${err instanceof Error ? err.message : String(err)}`);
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

  const renderMoreFilters = (idPrefix: string) => (
    <>
      {(tagCounts.length > 0 || tag) && (
        <div className="flex flex-wrap gap-2" aria-label="Tag filters">
          {(tag && !tagCounts.some((row) => row.tag === tag) ? [{ tag, count: 0 }, ...tagCounts] : tagCounts).map((row) => {
            const active = row.tag === tag;
            return (
              <button
                key={row.tag}
                type="button"
                aria-pressed={active}
                onClick={() => updateFilters({ tag: active ? null : row.tag })}
                className={
                  active
                    ? "rounded-full border border-emerald-700 bg-emerald-950 px-2.5 py-1 text-xs text-emerald-300"
                    : "rounded-full border border-neutral-700 bg-neutral-900 px-2.5 py-1 text-xs text-neutral-300 hover:border-neutral-500"
                }
              >
                {row.tag}
                {row.count > 0 ? ` ${row.count}` : ""}
              </button>
            );
          })}
        </div>
      )}
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4 items-end">
        {/* Camera Make */}
        <div>
          <label htmlFor={`${idPrefix}camera-make-filter`} className="block text-neutral-400 mb-1">Camera Make</label>
          <select
            id={`${idPrefix}camera-make-filter`}
            value={cameraMake}
            onChange={(e) => updateFilters({ cameraMake: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All Makes</option>
            {cameraMakes.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </div>

        {/* Camera Model */}
        <div>
          <label htmlFor={`${idPrefix}camera-model-filter`} className="block text-neutral-400 mb-1">Camera Model</label>
          <select
            id={`${idPrefix}camera-model-filter`}
            value={cameraModel}
            onChange={(e) => updateFilters({ cameraModel: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All Cameras</option>
            {cameraModels.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </div>

        {/* Graph Status */}
        <div>
          <label htmlFor={`${idPrefix}graph-status-filter`} className="block text-neutral-400 mb-1">Graph Status</label>
          <select
            id={`${idPrefix}graph-status-filter`}
            value={unlinkedOnly ? "UNLINKED" : graphStatus}
            disabled={unlinkedOnly}
            onChange={(e) => updateFilters({ graphStatus: e.target.value, unlinkedOnly: null })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500 disabled:opacity-50"
          >
            <option value="">All Statuses</option>
            <option value="UNLINKED">UNLINKED</option>
            <option value="LINKED">LINKED</option>
            <option value="NEEDS_REVIEW">NEEDS_REVIEW</option>
            <option value="ROOT">ROOT</option>
          </select>
        </div>

        {/* Lifecycle State */}
        <div>
          <label htmlFor={`${idPrefix}lifecycle-state-filter`} className="block text-neutral-400 mb-1">Lifecycle State</label>
          <select
            id={`${idPrefix}lifecycle-state-filter`}
            value={lifecycleState}
            onChange={(e) => updateFilters({ lifecycleState: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All except Trashed &amp; Archived</option>
            <option value="ACTIVE">ACTIVE</option>
            <option value="MISSING">MISSING</option>
            <option value="ARCHIVED">ARCHIVED</option>
            <option value="TRASHED">TRASHED</option>
            <option value="HIDDEN">HIDDEN</option>
          </select>
        </div>

        {/* Storage Location */}
        <div>
          <label htmlFor={`${idPrefix}storage-location-filter`} className="block text-neutral-400 mb-1">Storage Location</label>
          <select
            id={`${idPrefix}storage-location-filter`}
            value={storageLocationId ?? ""}
            onChange={(e) => updateFilters({ storageLocationId: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All Locations</option>
            {locations.map((loc) => (
              <option key={loc.id} value={loc.id}>
                {loc.name} ({loc.tier})
              </option>
            ))}
          </select>
        </div>

        {/* The file's own star rating and colour label (XMP). */}
        <div>
          <label htmlFor={`${idPrefix}rating-filter`} className="block text-neutral-400 mb-1">Rating</label>
          <select
            id={`${idPrefix}rating-filter`}
            value={minRating || ""}
            onChange={(e) => updateFilters({ minRating: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any rating</option>
            {[5, 4, 3, 2, 1].map((n) => (
              <option key={n} value={n}>
                {"★".repeat(n)}
                {n < 5 ? " or more" : ""}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor={`${idPrefix}label-filter`} className="block text-neutral-400 mb-1">Colour label</label>
          <select
            id={`${idPrefix}label-filter`}
            value={label}
            onChange={(e) => updateFilters({ label: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any label</option>
            {label && !LABEL_OPTIONS.some((l) => l.toLowerCase() === label.toLowerCase()) && (
              <option value={label}>{label}</option>
            )}
            {LABEL_OPTIONS.map((l) => (
              <option key={l} value={l}>
                {l}
              </option>
            ))}
          </select>
        </div>

        {/* The video's own frame rate and dynamic range (ffprobe). */}
        <div>
          <label htmlFor={`${idPrefix}fps-filter`} className="block text-neutral-400 mb-1">Frame rate</label>
          <select
            id={`${idPrefix}fps-filter`}
            value={fpsOption}
            onChange={(e) => updateFilters({ fps: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any frame rate</option>
            {fpsOption && !FPS_OPTIONS.includes(fpsOption) && <option value={fpsOption}>{fpsOption} fps</option>}
            {FPS_OPTIONS.map((o) => (
              <option key={o} value={o}>
                {o} fps
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor={`${idPrefix}hdr-filter`} className="block text-neutral-400 mb-1">Dynamic range</label>
          <select
            id={`${idPrefix}hdr-filter`}
            value={hdr ?? ""}
            onChange={(e) => updateFilters({ hdr: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any dynamic range</option>
            {HDR_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor={`${idPrefix}color-profile-filter`} className="block text-neutral-400 mb-1">Colour profile</label>
          <select
            id={`${idPrefix}color-profile-filter`}
            value={colorProfile ?? ""}
            onChange={(e) => updateFilters({ colorProfile: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any colour profile</option>
            {COLOR_PROFILE_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>

        {smartAvailable && (
          <div>
            <label htmlFor={`${idPrefix}quality-filter`} className="block text-neutral-400 mb-1">Minimum quality</label>
            <select
              id={`${idPrefix}quality-filter`}
              value={minQuality ?? ""}
              onChange={(e) => updateFilters({ minQuality: e.target.value })}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
            >
              <option value="">None</option>
              {(minQuality !== undefined && !QUALITY_THRESHOLDS.includes(minQuality)
                ? [...QUALITY_THRESHOLDS, minQuality].sort((a, b) => a - b)
                : QUALITY_THRESHOLDS
              ).map((score) => (
                <option key={score} value={score}>{score} / 100</option>
              ))}
            </select>
          </div>
        )}

        <div>
          <label htmlFor={`${idPrefix}min-altitude-filter`} className="block text-neutral-400 mb-1">Min altitude (m)</label>
          <input
            id={`${idPrefix}min-altitude-filter`}
            type="number"
            step="any"
            placeholder="Any"
            value={minAltitude ?? ""}
            onChange={(e) => updateFilters({ minAltitude: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
          />
        </div>

        <div>
          <label htmlFor={`${idPrefix}max-altitude-filter`} className="block text-neutral-400 mb-1">Max altitude (m)</label>
          <input
            id={`${idPrefix}max-altitude-filter`}
            type="number"
            step="any"
            placeholder="Any"
            value={maxAltitude ?? ""}
            onChange={(e) => updateFilters({ maxAltitude: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
          />
        </div>

        <label className="flex items-center gap-2 pb-2 font-medium text-neutral-300 select-none cursor-pointer">
          <input
            type="checkbox"
            checked={hasMetadataConflicts}
            onChange={(e) => updateFilters({ hasMetadataConflicts: e.target.checked ? "true" : null })}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          Has metadata conflicts
        </label>

        <label className="flex items-center gap-2 pb-2 font-medium text-neutral-300 select-none cursor-pointer">
          <input
            type="checkbox"
            checked={editedNotExported}
            onChange={(e) => updateFilters({ editedNotExported: e.target.checked ? "true" : null })}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          Edited, not exported
        </label>

        {/* Unlinked Only Checkbox */}
        <div className="flex items-center pb-2 space-x-2">
          <input
            type="checkbox"
            id={`${idPrefix}unlinked-only-checkbox`}
            checked={unlinkedOnly}
            onChange={(e) =>
              updateFilters({
                unlinkedOnly: e.target.checked ? "true" : null,
                graphStatus: null,
              })
            }
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          <label htmlFor={`${idPrefix}unlinked-only-checkbox`} className="text-neutral-300 font-medium select-none cursor-pointer">
            Unlinked Only
          </label>
        </div>

        {/* Undescribed Only Checkbox: assets with no description from
            any source (user or assistant). */}
        <div className="flex items-center pb-2 space-x-2">
          <input
            type="checkbox"
            id={`${idPrefix}undescribed-checkbox`}
            checked={undescribed}
            onChange={(e) => updateFilters({ undescribed: e.target.checked ? "true" : null })}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          <label htmlFor={`${idPrefix}undescribed-checkbox`} className="text-neutral-300 font-medium select-none cursor-pointer">
            Undescribed Only
          </label>
        </div>

        {/* My Uploads Checkbox. Disabled when the request has no
            resolved attribution user id (machine/anonymous
            principal, or a deployment that hasn't wired attribution)
            -- the filter would be a no-op in that case. */}
        <div className="flex items-center pb-2 space-x-2">
          <input
            type="checkbox"
            id={`${idPrefix}my-uploads-checkbox`}
            checked={effectiveMyUploads}
            disabled={myUserID === 0}
            onChange={(e) =>
              updateFilters({
                myUploads: e.target.checked ? "true" : null,
              })
            }
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0 disabled:opacity-40"
          />
          <label
            htmlFor={`${idPrefix}my-uploads-checkbox`}
            className={`font-medium select-none cursor-pointer ${myUserID === 0 ? "text-neutral-500" : "text-neutral-300"}`}
            title={myUserID === 0 ? "Attribution isn't wired for this request" : undefined}
          >
            My Uploads
          </label>
        </div>
      </div>
    </>
  );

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
                {updateCollection.isPending ? "Saving…" : `Save to ${ownedCollection.name}`}
              </button>
              <button
                type="button"
                onClick={() => leaveEditMode(ownedCollection.id, ownedCollection.query)}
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
          {editing && updateCollection.isError && (
            <p role="alert" className="text-xs text-red-400">
              Could not save: {updateCollection.error.message}
            </p>
          )}
        </div>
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

      {/* FILTERS: the primary row, then everything else under "More filters". */}
      <div ref={filterCardRef} className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 space-y-4 text-xs">
        <div className="flex flex-wrap items-end gap-3">
          {/* Server-side filename search (?q=) over the whole library. */}
          <form
            role="search"
            className="min-w-[16rem] flex-[2_1_20rem]"
            onSubmit={(e) => {
              e.preventDefault();
              commitSearch(searchInput);
            }}
          >
            <label htmlFor="asset-search" className="block text-neutral-400 mb-1">Search</label>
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
                id="asset-search"
                type="search"
                value={searchInput}
                onChange={(e) => onSearchChange(e.target.value)}
                placeholder={mode === "smart" ? "Describe what it shows, e.g. sunset over the sea…" : "Search by filename, keyword, tag, place…"}
                className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
              />
            </div>
          </form>
          <div className="min-w-0">
            <div id="media-type-label" className="mb-1 text-neutral-400">Type</div>
            <div role="group" aria-labelledby="media-type-label" className="inline-flex max-w-full flex-wrap rounded border border-neutral-700 bg-neutral-800 p-0.5">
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
                <label htmlFor={key} className="block text-neutral-400 mb-1">{label}</label>
                <input
                  id={key}
                  type="text"
                  placeholder={isMin ? "e.g. 30s" : "e.g. 1:30"}
                  value={isMin ? minLength : maxLength}
                  onChange={(e) => updateFilters({ [key]: e.target.value })}
                  aria-invalid={invalid || undefined}
                  aria-describedby={invalid ? "duration-filter-error" : undefined}
                  className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
                />
              </div>
            );
          })}
          {invalidDuration && (
            <p id="duration-filter-error" role="status" className="w-full text-sm text-red-400">
              {invalidRange ? "Max length must be greater than min length." : "Enter a length like 30s, 2m or 1:30."}
            </p>
          )}
          {/* Capture date range: whole days, both ends inclusive. */}
          <div>
            <label htmlFor="captured-from-filter" className="block text-neutral-400 mb-1">Captured from</label>
            <input
              id="captured-from-filter"
              type="date"
              value={capturedFrom}
              max={capturedTo || undefined}
              onChange={(e) => updateFilters({ capturedFrom: e.target.value })}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
            />
          </div>
          <div>
            <label htmlFor="captured-to-filter" className="block text-neutral-400 mb-1">Captured to</label>
            <input
              id="captured-to-filter"
              type="date"
              value={capturedTo}
              min={capturedFrom || undefined}
              onChange={(e) => updateFilters({ capturedTo: e.target.value })}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
            />
          </div>
          {/* Added date range: whole days, both ends inclusive. */}
          <div>
            <label htmlFor="added-from-filter" className="block text-neutral-400 mb-1">Added from</label>
            <input
              id="added-from-filter"
              type="date"
              value={addedFromDay}
              max={addedToDay || undefined}
              onChange={(e) => updateFilters({ addedFrom: e.target.value })}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
            />
          </div>
          <div>
            <label htmlFor="added-to-filter" className="block text-neutral-400 mb-1">Added to</label>
            <input
              id="added-to-filter"
              type="date"
              value={addedToDay}
              min={addedFromDay || undefined}
              onChange={(e) => updateFilters({ addedTo: e.target.value })}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
            />
          </div>

          <div className="w-44">
            <label htmlFor="location-filter" className="block text-neutral-400 mb-1">Location</label>
            <LocationSelect
              id="location-filter"
              value={location}
              onChange={(value) => updateFilters({ location: value })}
            />
          </div>

          {/* Person */}
          <div className="w-44">
            <label htmlFor="person-filter" className="block text-neutral-400 mb-1">Person</label>
            <select id="person-filter" value={person} onChange={(e) => updateFilters({ person: e.target.value })}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500">
              <option value="">All people</option>
              {person && !(peopleData?.people ?? []).some((p) => p.name === person) && <option value={person}>{person}</option>}
              {(peopleData?.people ?? []).map((p) => <option key={p.name} value={p.name}>{p.name} ({p.count})</option>)}
            </select>
          </div>

          <div className="flex flex-wrap items-end gap-2">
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
            <ColumnPicker
              columns={offeredColumns}
              visible={columns.visible}
              onChange={columns.setColumnVisible}
              onReset={columns.reset}
            />
            <AssetViewControls view={view} onViewChange={changeView} rowHeight={rowHeight} onRowHeightChange={changeRowHeight} />
          </div>
          <button
            type="button"
            disabled={latestIngestPending}
            onClick={handleLatestIngest}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
          >
            {latestIngestPending ? "Loading…" : "Latest ingest"}
          </button>
          <button
            type="button"
            onClick={() => setPanelOpen((open) => !open)}
            aria-expanded={panelOpen}
            aria-controls={panelOpen ? "more-filters" : undefined}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
          >
            More filters{panelFilterCount > 0 ? ` (${panelFilterCount})` : ""}
          </button>
        </div>
        {hasActiveFilters && (
          <div role="group" className="flex flex-wrap items-center gap-2" aria-label="Active filters">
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
        {panelOpen && (
          <section id="more-filters" aria-label="More filters" className="space-y-4 border-t border-neutral-800 pt-4">
            {renderMoreFilters("")}
          </section>
        )}
      </div>

      {(toolbarVisible || someSelected) && (
        <div data-sticky-top className="sticky top-0 z-10 space-y-2">
          {toolbarVisible && (
            <div
              ref={toolbarRef}
              role="region"
              aria-label="Filter toolbar"
              className="relative flex items-center gap-2 rounded-lg border border-neutral-800 bg-neutral-900/95 px-3 py-2 text-xs backdrop-blur-sm"
            >
              <form
                role="search"
                aria-label="Toolbar search"
                className="min-w-0 flex-1 sm:max-w-xs"
                onSubmit={(e) => {
                  e.preventDefault();
                  commitSearch(searchInput);
                }}
              >
                <label htmlFor="toolbar-asset-search" className="sr-only">
                  Search
                </label>
                <input
                  id="toolbar-asset-search"
                  type="search"
                  value={searchInput}
                  onChange={(e) => onSearchChange(e.target.value)}
                  placeholder={mode === "smart" ? "Describe what it shows…" : "Search…"}
                  className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 placeholder-neutral-500 focus:border-neutral-500 focus:outline-none"
                />
              </form>

              {hasActiveFilters && (
                <div
                  role="group"
                  aria-label="Active filters"
                  className="hidden min-w-0 flex-1 items-center gap-1.5 overflow-hidden sm:flex"
                >
                  {activeFilters.slice(0, MAX_TOOLBAR_CHIPS).map((filter) => (
                    <span
                      key={filter.name}
                      className="inline-flex max-w-[11rem] shrink-0 items-center gap-1 rounded-full border border-neutral-700 bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300"
                    >
                      <span className="truncate">{filter.text}</span>
                      <button
                        type="button"
                        onClick={() => removeFilter(filter)}
                        aria-label={`Remove ${filter.name} filter`}
                        className="shrink-0 text-neutral-400 hover:text-neutral-200"
                      >
                        ×
                      </button>
                    </span>
                  ))}
                  {activeFilters.length > MAX_TOOLBAR_CHIPS && (() => {
                    const hiddenCount = activeFilters.length - MAX_TOOLBAR_CHIPS;
                    return (
                      <button
                        type="button"
                        onClick={() => setToolbarFiltersOpen(true)}
                        aria-label={`${hiddenCount} more active ${hiddenCount === 1 ? "filter" : "filters"}`}
                        className="shrink-0 rounded-full border border-neutral-700 bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300 hover:bg-neutral-700"
                      >
                        +{hiddenCount}
                      </button>
                    );
                  })()}
                </div>
              )}

              <div className="ml-auto flex shrink-0 items-center gap-2">
                <div className="hidden sm:block">
                  <label htmlFor="toolbar-asset-sort" className="sr-only">
                    Sort
                  </label>
                  <select
                    id="toolbar-asset-sort"
                    value={sectionSort ?? sort}
                    onChange={(e) => changeSort(e.target.value)}
                    disabled={sortLocked}
                    title={sortLocked ? SECTION_SORT_HINT : undefined}
                    className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-200 focus:border-neutral-500 focus:outline-none disabled:opacity-50"
                  >
                    {(groupBy ? SORT_OPTIONS.filter((o) => o.value === "captured_desc" || o.value === "captured_asc") : sortOptions).map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                </div>

                <div role="group" aria-label="View" className="hidden rounded border border-neutral-700 bg-neutral-800 p-0.5 sm:inline-flex">
                  {(
                    [
                      ["table", "Table"],
                      ["grid", "Grid"],
                    ] as const
                  ).map(([value, label]) => (
                    <button
                      key={value}
                      type="button"
                      aria-pressed={view === value}
                      onClick={() => changeView(value)}
                      className={`rounded px-2 py-0.5 focus-visible:outline focus-visible:outline-indigo-400 ${
                        view === value ? "bg-indigo-950 text-indigo-300" : "text-neutral-300 hover:bg-neutral-700"
                      }`}
                    >
                      {label}
                    </button>
                  ))}
                </div>

                <button
                  type="button"
                  onClick={() => setToolbarFiltersOpen((open) => !open)}
                  aria-expanded={toolbarFiltersOpen}
                  aria-controls={toolbarFiltersOpen ? "toolbar-more-filters" : undefined}
                  className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700"
                >
                  Filters{activeFilters.length > 0 ? ` (${activeFilters.length})` : ""}
                </button>
              </div>

              {toolbarFiltersOpen && (
                <section
                  id="toolbar-more-filters"
                  aria-label="More filters"
                  className="absolute inset-x-0 top-full z-20 mt-1 max-h-[70vh] space-y-4 overflow-y-auto rounded-lg border border-neutral-800 bg-neutral-900 p-4 shadow-xl"
                >
                  {hasActiveFilters && (
                    <div role="group" className="flex flex-wrap items-center gap-2 border-b border-neutral-800 pb-3" aria-label="All active filters">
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
                  {renderMoreFilters("toolbar-")}
                </section>
              )}
            </div>
          )}

          {someSelected &&
            (trashView ? (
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
                ownedCollection={ownedCollection}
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
            ))}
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
          <p className="mt-1 text-xs text-neutral-400">{error instanceof Error ? error.message : String(error)}</p>
        </div>
      ) : isError ? (
        <div className="p-6 text-red-400">Failed to load assets: {String(error)}</div>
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
      ) : groupBy ? (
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
