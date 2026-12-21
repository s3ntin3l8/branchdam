import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { Asset, AssetGroup, AssetGroupsParams, AssetListParams, AssetQueryParams, Me, PurgeTrashRequest } from "../../api/types";
import { fetchSectionAssets, useAssets, useDeleteAsset, usePurgeTrash, useRestoreAsset, useSectionAssets } from "../../hooks/queries";
import { canTrash } from "./options";
import { useStackVersions } from "../../hooks/useStackVersions";
import { placeVersions, useStackedTiles, type StackView } from "../../lib/stackTiles";
import { sectionIdsKey } from "../../lib/assetSections";

export function useAssetRowActions({
  searchParams,
  myUserID,
  meData,
  filterQuery,
  assets,
  listedAssets,
  lifecycleState,
  invalidDuration,
  listTotal,
  stacked,
  grid,
  groupBy,
  sectionParams,
  groupsParams,
  sectioned,
  groupList,
  versionUploaderIds,
  setVersionUploaderIds,
}: {
  searchParams: URLSearchParams;
  myUserID: number;
  meData: Me | undefined;
  filterQuery: AssetQueryParams;
  assets: Asset[];
  listedAssets: Asset[];
  lifecycleState: Asset["lifecycleState"] | "";
  invalidDuration: boolean;
  listTotal: number | undefined;
  stacked: boolean;
  grid: boolean;
  groupBy: string | undefined;
  sectionParams: AssetListParams | undefined;
  groupsParams: AssetGroupsParams | undefined;
  sectioned: ReturnType<typeof useSectionAssets>;
  groupList: AssetGroup[] | undefined;
  versionUploaderIds: number[];
  setVersionUploaderIds: (value: number[] | ((prev: number[]) => number[])) => void;
}) {
  const queryClient = useQueryClient();
  const deleteAsset = useDeleteAsset();
  const restoreAsset = useRestoreAsset();
  const purgeTrash = usePurgeTrash();
  // The TRASHED view selects rows for permanent deletion instead of trash.
  // A trashed asset may be deleted by its uploader or an admin (scanned
  // assets have no uploader, so only an admin); the server checks again.
  const trashView = lifecycleState === "TRASHED";
  const isAdmin = meData?.isAdmin === true;
  const canPurge = (a: Asset) =>
    a.lifecycleState === "TRASHED" && (isAdmin || (myUserID > 0 && a.uploadedByUserId === myUserID));
  const canSelect = (a: Asset) => (trashView ? canPurge(a) : canTrash(a));
  const [purgeDialog, setPurgeDialog] = useState<
    | { mode: "all"; total: number }
    | {
        mode: "selected";
        selectAllMatching: boolean;
        count: number | undefined;
        ids: number[];
        filterQuery: AssetQueryParams;
      }
    | null
  >(null);
  const [purgeResolving, setPurgeResolving] = useState(false);
  const [purgeResolveError, setPurgeResolveError] = useState<string | null>(null);
  const [purgeNotice, setPurgeNotice] = useState<string | null>(null);

  // Per-row archive confirmation. Restore has no confirm step, matching
  // AssetDetailPage's AssetDeleteControl.
  //
  // deleteAsset/restoreAsset are each a single shared mutation instance
  // across every row (there is only one row's dialog/action in flight at a
  // time). Without an explicit .reset() at the open/close boundary, a
  // failed archive's error state -- or a stale isPending/isError from a
  // previous row's restore -- leaks into the next row's dialog or button
  // before that row has been touched. openArchiveDialog/closeArchiveDialog
  // and handleRestore below reset the relevant mutation and scope its
  // pending/error label/message display to the specific row via
  // archiveTarget / restoreTargetId. The Restore button's disabled state is
  // deliberately NOT scoped the same way: since there is only one shared
  // mutation, disabling only the clicked row would let a second row's click
  // reset() and re-target that same mutation mid-flight, silently dropping
  // the first row's in-flight result. Disabling every Restore button while
  // any restore is pending keeps the single mutation single-owner.
  const [archiveTarget, setArchiveTarget] = useState<Asset | null>(null);
  const [restoreTargetId, setRestoreTargetId] = useState<number | null>(null);

  // Cross-page selection: explicit selectedIds across visited pages, or
  // selectAllMatching ("select all N matching" the current filter). Both
  // reset when any filter changes, while paging/sorting preserves them.
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [selectAllMatching, setSelectAllMatching] = useState(false);
  // The last keyboard or shift-click range stopped at the loaded assets.
  const [rangeTruncated, setRangeTruncated] = useState(false);
  const [batchDialog, setBatchDialog] = useState<{
    selectAllMatching: boolean;
    count: number | undefined;
    ids: number[];
    filterQuery: AssetQueryParams;
  } | null>(null);
  const [batchPending, setBatchPending] = useState(false);
  const [batchProgress, setBatchProgress] = useState<{ done: number; total: number } | null>(null);
  const [batchResolveError, setBatchResolveError] = useState<string | null>(null);
  const [batchError, setBatchError] = useState<{ count: number; message: string } | null>(null);
  // The selectable ids of each section read for selection, so its header
  // knows whether it is selected while its assets aren't loaded.
  const [sectionSelection, setSectionSelection] = useState<{ key: string; ids: Map<string, number[]> }>({
    key: "",
    ids: new Map(),
  });
  // Bumped when the selection is replaced, so a section still being read
  // doesn't add to it afterwards.
  const selectionEpoch = useRef(0);
  const [busySection, setBusySection] = useState<string | null>(null);
  const [sectionError, setSectionError] = useState("");

  // Reset selection synchronously during render when any filter changes,
  // rather than in a useEffect -- this is React's documented "adjusting
  // state when a prop changes" pattern.
  const selectionFilterParams = new URLSearchParams(searchParams);
  selectionFilterParams.delete("page");
  selectionFilterParams.delete("sort");
  selectionFilterParams.delete("view");
  selectionFilterParams.delete("sections");
  // The list can fall back to the URL filters when the collection is deleted
  // or unshared. Clear any selection made against its former membership.
  const filterKey = JSON.stringify([selectionFilterParams.toString(), filterQuery.collection]);
  const [prevFilterKey, setPrevFilterKey] = useState(filterKey);
  if (filterKey !== prevFilterKey) {
    setPrevFilterKey(filterKey);
    setSelectedIds(new Set());
    setSelectAllMatching(false);
    setBatchError(null);
    setRestoreTargetId(null);
    setPurgeNotice(null);
    setSectionError("");
    // Expanded rows report their uploaders again.
    setVersionUploaderIds([]);
  }

  // A selected row that became untrashable (a refetch shows it TRASHED or
  // MISSING) can't be unchecked any more -- its checkbox is disabled -- so
  // drop it from the selection here instead of letting it inflate the count
  // and the batch.
  const staleSelected = assets.filter((a) => !canSelect(a) && selectedIds.has(a.id));
  if (staleSelected.length > 0) {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      for (const a of staleSelected) next.delete(a.id);
      return next;
    });
  }

  const selectableIds = assets.filter(canSelect).map((a) => a.id);
  const allSelectableSelected =
    selectAllMatching || (selectableIds.length > 0 && selectableIds.every((id) => selectedIds.has(id)));
  const someSelected = selectAllMatching || selectedIds.size > 0;

  // Every way of emptying the selection drops the note with it.
  if (rangeTruncated && (selectAllMatching || selectedIds.size === 0)) setRangeTruncated(false);
  const rangeNote = rangeTruncated ? "Only loaded assets are selected." : undefined;

  const selectAllRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someSelected && !allSelectableSelected;
    }
  }, [someSelected, allSelectableSelected]);

  // Count every matching asset, including folded versions. Keep the count
  // query independent of the display sort, just like the selection itself.
  const unstackedCount = useAssets(
    { ...filterQuery, stack: false, sort: "newest", limit: 1 },
    { enabled: stacked && someSelected && !invalidDuration },
  );
  const matchingCount = stacked ? unstackedCount.data?.total : listTotal;

  // The rows whose versions are shown.
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  const toggleExpanded = (id: number) =>
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  // What the page does for its own rows, for the version rows below them: drop
  // a selected one that can't be selected any more, and resolve its uploader.
  const onVersionRows = (rows: Asset[]) => {
    const stale = rows.filter((a) => !canSelect(a) && selectedIds.has(a.id));
    if (stale.length > 0) {
      setSelectedIds((prev) => {
        const next = new Set(prev);
        for (const a of stale) next.delete(a.id);
        return next;
      });
    }
    const unknown = rows
      .map((a) => a.uploadedByUserId)
      .filter((id): id is number => !!id && !versionUploaderIds.includes(id));
    if (unknown.length > 0) setVersionUploaderIds((prev) => Array.from(new Set([...prev, ...unknown])));
  };

  // The grids show an open stack's versions as tiles after their root.
  const gridStacks = grid && stacked;
  const openRoots = useMemo(
    () =>
      gridStacks
        ? [...expanded].filter((id) => listedAssets.some((a) => a.id === id && (a.stackCount ?? 0) > 0))
        : [],
    [gridStacks, expanded, listedAssets],
  );
  const stackVersions = useStackVersions(openRoots, filterQuery);
  // A version two open roots both return shows once, under the first root in
  // display order; the other root's badge reads collapsed, not expanded over
  // nothing.
  const stackedVersions = stackVersions.versions;
  const sectionedStacks = !!groupBy;
  const { versionOf, shownRoots } = useMemo(
    () =>
      placeVersions(
        sectionedStacks ? [...sectioned.assets.entries()].sort((x, y) => x[0] - y[0]).map(([, a]) => a) : listedAssets,
        stackedVersions,
      ),
    [stackedVersions, sectionedStacks, sectioned.assets, listedAssets],
  );
  const gridStackView = useMemo<StackView | undefined>(() => {
    if (!gridStacks) return undefined;
    const names = new Map<number, string>();
    for (const a of sectioned.assets.values()) names.set(a.id, a.fileName);
    for (const a of listedAssets) names.set(a.id, a.fileName);
    return {
      // A root whose versions all show under an earlier root is not open.
      open: new Set(openRoots.filter((id) => shownRoots.has(id) || !(stackedVersions.get(id)?.length ?? 0))),
      versionOf,
      rootName: (id) => names.get(id),
      loading: stackVersions.loading,
      failed: stackVersions.failed,
      onToggle: toggleExpanded,
    };
  }, [gridStacks, openRoots, shownRoots, versionOf, listedAssets, sectioned.assets, stackVersions.loading, stackVersions.failed, stackedVersions]);
  const { displayAssets, folded } = useStackedTiles({
    stacked: gridStacks,
    flat: !groupBy,
    invalid: invalidDuration,
    listedAssets,
    groups: groupList,
    sectionAssets: sectioned.assets,
    versions: stackVersions.versions,
  });

  const toggleRow = (id: number) => {
    if (selectAllMatching) {
      return;
    }
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const selectRange = (add: number[], remove: number[], truncated?: boolean) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      for (const id of remove) next.delete(id);
      for (const id of add) next.add(id);
      return next;
    });
    // A range short of the end that takes nothing back leaves an earlier
    // cut-off standing.
    setRangeTruncated((prev) => truncated ?? (prev && remove.length === 0));
  };
  const resolveMatchingIds = async (
    query: AssetQueryParams = filterQuery,
    predicate?: (a: Asset) => boolean,
  ) => {
    // Collection writes accept ids only. Resolve the same filters as the
    // list, including its collection, before writing any batches.
    const seen = new Set<number>();
    const ids: number[] = [];
    let expectedTotal: number | undefined;
    do {
      const { assets, total } = await api.listAssets({ ...query, stack: false, sort: "newest", limit: 500, offset: seen.size });
      expectedTotal ??= total;
      const previousSize = seen.size;
      for (const asset of assets) {
        if (!seen.has(asset.id)) {
          seen.add(asset.id);
          if (!predicate || predicate(asset)) ids.push(asset.id);
        }
      }
      if (total !== expectedTotal || seen.size > total || seen.size !== previousSize + assets.length || (assets.length === 0 && seen.size < total)) {
        throw new Error("The matching selection changed while reading asset IDs. Try again.");
      }
    } while (seen.size < expectedTotal);
    return ids;
  };
  const selectAllMatchingAssets = () => {
    selectionEpoch.current++;
    setSelectAllMatching(true);
    setSelectedIds(new Set());
  };

  const toggleSelectAll = () => {
    if (allSelectableSelected) {
      setSelectAllMatching(false);
      setSelectedIds(new Set());
      return;
    }
    setSelectedIds((prev) => {
      const next = new Set(prev);
      for (const id of selectableIds) next.add(id);
      return next;
    });
  };

  // A section's ids are only good for the list they were read from.
  const selectionScope = `${filterKey}|${groupBy}`;
  const selectionScopeRef = useRef(selectionScope);
  useEffect(() => {
    selectionScopeRef.current = selectionScope;
  }, [selectionScope]);
  const readSectionIds = useCallback(
    () => (sectionSelection.key === selectionScope ? sectionSelection.ids : new Map<string, number[]>()),
    [sectionSelection, selectionScope],
  );
  // The ids read for a section are kept under the count the server sent; an
  // open stack changes the count the grid sees.
  const foldedSectionIds = useMemo(() => {
    const sectionIds = readSectionIds();
    if (!folded) return sectionIds;
    const keyed = new Map(sectionIds);
    folded.groups.forEach((g) => {
      const original = folded.original(g.key);
      const ids = original && sectionIds.get(sectionIdsKey(original));
      if (ids) keyed.set(sectionIdsKey(g), ids);
    });
    return keyed;
  }, [folded, readSectionIds]);

  const selectSection = async (group: AssetGroup, select: boolean) => {
    if (!sectionParams || !groupsParams) return;
    setBusySection(group.key);
    setSectionError("");
    const epoch = selectionEpoch.current;
    try {
      const found = await fetchSectionAssets(sectionParams, groupsParams, group.key);
      if (selectionScopeRef.current !== selectionScope || selectionEpoch.current !== epoch) return;
      const ids = found.filter(canSelect).map((a) => a.id);
      setSectionSelection((prev) => ({
        key: selectionScope,
        ids: new Map(prev.key === selectionScope ? prev.ids : []).set(sectionIdsKey(group), ids),
      }));
      setSelectedIds((prev) => {
        const next = new Set(prev);
        for (const id of ids) {
          if (select) next.add(id);
          else next.delete(id);
        }
        return next;
      });
    } catch (err) {
      if (selectionScopeRef.current === selectionScope) {
        setSectionError(`Could not read the section: ${err instanceof Error ? err.message : String(err)}`);
      }
    } finally {
      setBusySection(null);
    }
  };

  const clearSelection = () => {
    selectionEpoch.current++;
    setSelectAllMatching(false);
    setSelectedIds(new Set());
  };

  const openArchiveDialog = (a: Asset) => {
    deleteAsset.reset();
    setArchiveTarget(a);
  };

  const closeArchiveDialog = () => {
    deleteAsset.reset();
    setArchiveTarget(null);
  };

  const handleRestore = (id: number) => {
    restoreAsset.reset();
    setRestoreTargetId(id);
    restoreAsset.mutate(id, {
      onSuccess: () => setRestoreTargetId(null),
    });
  };

  // Sequential loop over the existing single-asset DELETE endpoint rather
  // than a new batch route: the writer pool is single-connection
  // (SetMaxOpenConns(1)), so a batch route buys no concurrency, and this
  // way every archive still gets its own actor_audit row for free.
  // Deliberately calls api.deleteAsset directly instead of the
  // useDeleteAsset hook -- that hook invalidates ["assets"] in its own
  // onSuccess, which would refetch (and re-render the rows this loop is
  // iterating over) after every single archive in the batch. Invalidate
  // once, after the whole batch settles, instead.
  const runBatchArchive = async () => {
    if (!batchDialog) return;
    setBatchPending(true);
    setBatchError(null);
    setBatchResolveError(null);

    let ids = batchDialog.ids;
    if (batchDialog.selectAllMatching) {
      setBatchProgress(null);
      try {
        ids = await resolveMatchingIds(batchDialog.filterQuery, canTrash);
        if (ids.length === 0) throw new Error("No matching asset IDs were found.");
      } catch (err) {
        setBatchPending(false);
        setBatchResolveError(err instanceof Error ? err.message : String(err));
        return;
      }
    }

    setBatchProgress({ done: 0, total: ids.length });

    const failed: number[] = [];
    const succeeded: number[] = [];
    let firstErrorMessage: string | undefined;
    let completed = 0;
    for (const id of ids) {
      try {
        await api.deleteAsset(id);
        succeeded.push(id);
      } catch (err) {
        failed.push(id);
        if (firstErrorMessage === undefined) {
          firstErrorMessage = err instanceof Error ? err.message : String(err);
        }
      }
      completed += 1;
      setBatchProgress({ done: completed, total: ids.length });
    }

    // Mirror useDeleteAsset's per-id invalidation (["asset", id],
    // ["asset-metadata", id]) for every archived id, in addition to the
    // single ["assets"] list invalidation -- otherwise a detail page
    // cached earlier in the session for one of these ids would stay stale
    // after a batch archive. Only for succeeded ids: a failed archive
    // didn't change that asset's state.
    void queryClient.invalidateQueries({ queryKey: ["assets"] });
    for (const id of succeeded) {
      void queryClient.invalidateQueries({ queryKey: ["asset", id] });
      void queryClient.invalidateQueries({ queryKey: ["asset-metadata", id] });
    }
    setBatchPending(false);
    setBatchDialog(null);
    setBatchProgress(null);
    setSelectAllMatching(false);
    if (failed.length > 0) {
      setSelectedIds(new Set(failed));
      setBatchError({ count: failed.length, message: firstErrorMessage ?? "unknown error" });
    } else {
      setSelectedIds(new Set());
    }
  };

  // runPurge permanently deletes the selected trashed assets, or every
  // one the caller may delete. Skipped assets (not theirs, file changed,
  // read-only location) stay selected with the first reason shown.
  const runPurge = async () => {
    if (!purgeDialog) return;
    setPurgeResolveError(null);
    let body: PurgeTrashRequest;
    let targetIdSet: Set<number>;
    if (purgeDialog.mode === "all") {
      body = { all: true };
      targetIdSet = selectedIds;
    } else if (purgeDialog.selectAllMatching) {
      setPurgeResolving(true);
      let ids: number[];
      try {
        ids = await resolveMatchingIds(purgeDialog.filterQuery, canPurge);
        if (ids.length === 0) throw new Error("No matching asset IDs were found.");
      } catch (err) {
        setPurgeResolving(false);
        setPurgeResolveError(err instanceof Error ? err.message : String(err));
        return;
      }
      setPurgeResolving(false);
      body = { assetIds: ids };
      targetIdSet = new Set(ids);
    } else {
      body = { assetIds: purgeDialog.ids };
      targetIdSet = new Set(purgeDialog.ids);
    }

    purgeTrash.mutate(body, {
      onSuccess: (res) => {
        setPurgeDialog(null);
        setSelectAllMatching(false);
        const n = res.purged.length;
        const skipped = res.skipped.length;
        setPurgeNotice(
          `Deleted ${n} asset${n === 1 ? "" : "s"} permanently.` +
            (skipped > 0 ? ` ${skipped} skipped: ${res.skipped[0].reason}${skipped > 1 ? ", …" : ""}.` : ""),
        );
        setSelectedIds(new Set(res.skipped.map((s) => s.assetId).filter((id) => targetIdSet.has(id))));
      },
    });
  };

  return {
    deleteAsset,
    restoreAsset,
    purgeTrash,
    trashView,
    isAdmin,
    canSelect,
    purgeDialog,
    setPurgeDialog,
    purgeResolving,
    purgeResolveError,
    setPurgeResolveError,
    purgeNotice,
    archiveTarget,
    setArchiveTarget,
    openArchiveDialog,
    closeArchiveDialog,
    handleRestore,
    restoreTargetId,
    selectedIds,
    selectAllMatching,
    batchDialog,
    setBatchDialog,
    batchPending,
    batchProgress,
    batchResolveError,
    setBatchResolveError,
    batchError,
    someSelected,
    allSelectableSelected,
    selectableIds,
    rangeNote,
    selectAllRef,
    matchingCount,
    toggleRow,
    selectRange,
    toggleSelectAll,
    selectAllMatchingAssets,
    resolveMatchingIds,
    clearSelection,
    selectSection,
    setSectionSelection,
    foldedSectionIds,
    busySection,
    sectionError,
    filterKey,
    expanded,
    toggleExpanded,
    onVersionRows,
    displayAssets,
    folded,
    gridStackView,
    runBatchArchive,
    runPurge,
  };
}

