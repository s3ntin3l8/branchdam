import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { assetFilterQuery } from "../../lib/assetQuery";
import { ApiError } from "../../api/client";
import type {
  Asset,
  AssetListParams,
  AssetQueryParams,
  AssetSort,
  BulkAssetFilter,
  Collection,
  FacetOption,
  Me,
  VideoColorProfile,
  VideoHDR,
} from "../../api/types";
import { formatFacetValues } from "../../components/FacetPicker";
import {
  useAssetFacets,
  useAssetGroups,
  useAssets,
  useConfig,
  useInfiniteAssets,
  useSectionAssets,
  useSmartSearchStatus,
  useStorageLocations,
  useTagCounts,
  useUsers,
} from "../../hooks/queries";
import {
  altitudeFromParams,
  colorProfileFromParams,
  durationFromParams,
  fpsFromParams,
  hdrFromParams,
  mediaTypeFromParams,
  minQualityFromParams,
  orientationFromParams,
  ORIGIN_OPTIONS,
  originValuesFromParams,
  publishedValuesFromParams,
  PUBLISHED_OPTIONS,
  pickValuesFromParams,
} from "../../lib/collectionParams";
import { assetViewFrom, clampRowHeight, storedAssetView, storedRowHeight, type AssetView } from "../../lib/assetView";
import { isDateGroup, sectionsFrom } from "../../lib/assetSections";
import { applySavedFilterQuery, extractFilterQueryString } from "./savedFilterQuery";
import { localDayStart } from "../../lib/fileMetadata";
import { scrollParentOf } from "../../lib/scrollParent";
import {
  addedChipLabel,
  capturedLabel,
  COLOR_PROFILE_OPTIONS,
  FPS_OPTIONS,
  HDR_OPTIONS,
  isISOInstant,
  MEDIA_TYPE_OPTIONS,
  ORIENTATION_OPTIONS,
  sameFps,
  SORT_OPTIONS,
  type ActiveFilter,
} from "./options";

type SetSearchParams = ReturnType<typeof useSearchParams>[1];

function getUniqueList(params: URLSearchParams, key: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of params.getAll(key)) {
    const v = raw.trim();
    if (v && !seen.has(v)) {
      seen.add(v);
      out.push(v);
    }
  }
  return out;
}

function listParam<T>(values: T[]): T | T[] | undefined {
  if (values.length === 0) return undefined;
  return values.length === 1 ? values[0] : values;
}

function facetLabelLookup(options: FacetOption[], fallback?: (value: string) => string): (value: string) => string {
  const byVal = new Map<string, string>();
  for (const opt of options) {
    byVal.set(opt.value, opt.label);
  }
  return (value: string) => byVal.get(value) ?? (fallback ? fallback(value) : value);
}

const VALID_HDR = new Set<VideoHDR>(["pq", "hlg", "none"]);
const VALID_COLOR_PROFILE = new Set<VideoColorProfile>(["log", "hlg", "normal"]);

export function useAssetListFilters({
  searchParams,
  setSearchParams,
  PAGE_SIZE,
  myUserID,
  meData,
  editing,
  collectionsData,
  collectionsFetching,
  openCollection,
  forgetCollection,
  searchTimerRef,
  versionUploaderIds,
}: {
  searchParams: URLSearchParams;
  setSearchParams: SetSearchParams;
  PAGE_SIZE: number;
  myUserID: number;
  meData: Me | undefined;
  editing: boolean;
  collectionsData: { collections: Collection[] } | undefined;
  collectionsFetching: boolean;
  openCollection: Collection | undefined;
  forgetCollection: (params: URLSearchParams) => void;
  searchTimerRef: { current: ReturnType<typeof setTimeout> | null };
  versionUploaderIds: number[];
}) {
  const cameraMakeValues = getUniqueList(searchParams, "cameraMake");
  const cameraModelValues = getUniqueList(searchParams, "cameraModel");
  const cameraMake = cameraMakeValues[0] ?? "";
  const cameraModel = cameraModelValues[0] ?? "";
  const mediaType = mediaTypeFromParams(searchParams);
  const showDurationFilters = mediaType === "video" || mediaType === "audio";
  const { minLength, maxLength, minDuration, maxDuration, invalidMin, invalidMax, invalidRange } = durationFromParams(searchParams);
  const invalidDuration = invalidMin || invalidMax || invalidRange;
  const graphStatusValues = getUniqueList(searchParams, "graphStatus") as Asset["graphStatus"][];
  const graphStatus = graphStatusValues[0] ?? "";
  const storageLocationIdValues: number[] = [];
  for (const raw of searchParams.getAll("storageLocationId")) {
    const n = Number(raw);
    if (raw && Number.isFinite(n) && n > 0 && !storageLocationIdValues.includes(n)) {
      storageLocationIdValues.push(n);
    }
  }
  const storageLocationId = storageLocationIdValues[0];
  const lifecycleStateValues = getUniqueList(searchParams, "lifecycleState") as Asset["lifecycleState"][];
  const lifecycleState = lifecycleStateValues[0] ?? "";
  const unlinkedOnly = searchParams.get("unlinkedOnly") === "true";
  const includeCompanions = searchParams.get("includeCompanions") === "true";
  const undescribed = searchParams.get("undescribed") === "true";
  const myUploads = searchParams.get("myUploads") === "true";
  // ?uploadedByUserId= is a literal uploader id, set when a smart
  // collection is opened (a shared "Anna's uploads" means Anna for all).
  const rawUploadedBy = Number(searchParams.get("uploadedByUserId"));
  const urlUploadedBy = Number.isInteger(rawUploadedBy) && rawUploadedBy > 0 ? rawUploadedBy : undefined;
  const rawCollectionId = Number(searchParams.get("collection"));
  const collectionId = Number.isInteger(rawCollectionId) && rawCollectionId > 0 ? rawCollectionId : undefined;
  const q = searchParams.get("q") || "";
  const tag = searchParams.get("tag") || "";
  const personValues = getUniqueList(searchParams, "person");
  const locationValues = getUniqueList(searchParams, "location");
  const person = personValues[0] ?? "";
  const location = locationValues[0] ?? "";
  // Days, inclusive on both ends in the UI; the API range is [from, to).
  // A malformed day is ignored (not sent, not counted as a filter).
  const rawCapturedFrom = searchParams.get("capturedFrom") || "";
  const rawCapturedTo = searchParams.get("capturedTo") || "";
  const capturedFrom = localDayStart(rawCapturedFrom) ? rawCapturedFrom : "";
  const capturedTo = localDayStart(rawCapturedTo) ? rawCapturedTo : "";
  const rawAddedFrom = searchParams.get("addedFrom") || "";
  const rawAddedTo = searchParams.get("addedTo") || "";
  const addedFromDay = localDayStart(rawAddedFrom) ? rawAddedFrom : "";
  const addedToDay = localDayStart(rawAddedTo) ? rawAddedTo : "";
  const addedFromRaw = addedFromDay || (isISOInstant(rawAddedFrom) ? rawAddedFrom : "");
  const addedToRaw = addedToDay || (isISOInstant(rawAddedTo) ? rawAddedTo : "");
  const addedFromAPI = addedFromDay ? localDayStart(addedFromDay) : isISOInstant(rawAddedFrom) ? rawAddedFrom : undefined;
  const addedToAPI = addedToDay ? localDayStart(addedToDay, 1) : isISOInstant(rawAddedTo) ? rawAddedTo : undefined;
  const pickValues = pickValuesFromParams(searchParams);
  const pick = pickValues[0];
  const originValues = originValuesFromParams(searchParams);
  const publishedValues = publishedValuesFromParams(searchParams);
  const deviceValues = getUniqueList(searchParams, "device");
  const rawMinRating = Number(searchParams.get("minRating"));
  const minRating = Number.isInteger(rawMinRating) && rawMinRating >= 1 && rawMinRating <= 5 ? rawMinRating : 0;
  const labelValues = getUniqueList(searchParams, "label");
  const label = labelValues[0] ?? "";
  const hasMetadataConflicts = searchParams.get("hasMetadataConflicts") === "true";
  const editedNotExported = searchParams.get("editedNotExported") === "true";
  const final = searchParams.get("final") === "true";
  const editOutdated = searchParams.get("editOutdated") === "true";
  // ?smart= is a "Describe it" search (docs/smart-search.md): the server
  // scores footage by what it shows and orders it by relevance by default.
  const smart = searchParams.get("smart") || "";
  const { data: smartStatus } = useSmartSearchStatus();
  const smartAvailable = smartStatus?.enabled === true && smartStatus.configured;
  // Stored scores can still filter and sort assets when the worker is off.
  const minQuality = minQualityFromParams(searchParams);
  const minAltitude = altitudeFromParams(searchParams, "minAltitude");
  const maxAltitude = altitudeFromParams(searchParams, "maxAltitude");
  const hdrValues = getUniqueList(searchParams, "hdr").filter((v): v is VideoHDR => VALID_HDR.has(v as VideoHDR));
  const colorProfileValues = getUniqueList(searchParams, "colorProfile").filter(
    (v): v is VideoColorProfile => VALID_COLOR_PROFILE.has(v as VideoColorProfile),
  );
  const hdr = hdrValues[0] ?? hdrFromParams(searchParams);
  const colorProfile = colorProfileValues[0] ?? colorProfileFromParams(searchParams);
  const orientation = orientationFromParams(searchParams);
  const fpsValues: string[] = [];
  for (const raw of searchParams.getAll("fps")) {
    const parsed = fpsFromParams(new URLSearchParams([["fps", raw]]));
    if (parsed && !fpsValues.includes(parsed)) fpsValues.push(parsed);
  }
  const fps = fpsValues[0] ?? fpsFromParams(searchParams);
  // The normalized option value for each selected fps ("29.970" -> "29.97").
  const fpsOptionValues = fpsValues.map((f) => FPS_OPTIONS.find((o) => sameFps(o, f)) ?? f);
  const fpsOption = fpsOptionValues[0] ?? (fps ? (FPS_OPTIONS.find((o) => sameFps(o, fps)) ?? fps) : "");
  const defaultSort: AssetSort = smart ? "relevance" : "newest";
  const rawSort = searchParams.get("sort") || defaultSort;
  const sortOptions = SORT_OPTIONS.filter((o) => o.value !== "quality" || smartAvailable || rawSort === "quality");
  const sort = sortOptions.find((o) => o.value === rawSort)?.value ?? defaultSort;
  const parsedPage = Number(searchParams.get("page") || "1");
  // Bounded so a junk link cannot push offset past what the API accepts.
  const page = Number.isFinite(parsedPage) && parsedPage <= 10_000 ? Math.max(1, Math.floor(parsedPage)) : 1;

  const offset = (page - 1) * PAGE_SIZE;

  // ?view= names the view, so a shared link opens in it; without it, the
  // browser's last choice applies, then the server's default.
  const config = useConfig();
  const defaults = config.data?.assetList;
  const chosenView = assetViewFrom(searchParams.get("view")) ?? storedAssetView();
  const view: AssetView = chosenView ?? assetViewFrom(defaults?.defaultView ?? null) ?? "table";
  const grid = view === "grid";
  const [chosenRowHeight, setRowHeight] = useState(storedRowHeight);
  const rowHeight = chosenRowHeight ?? clampRowHeight(defaults?.defaultRowHeightPx ?? 0);
  const chosenSections = sectionsFrom(searchParams.get("sections"));
  // Nothing is listed until the server's defaults are here, where the list
  // depends on one: it would load as one view and switch to another. Only the
  // first request is waited for: isPending returns on each retry of a failed one.
  const awaitingDefaults =
    !config.isFetched &&
    (chosenView === undefined ||
      (chosenView === "grid" && (chosenSections === undefined || chosenRowHeight === undefined)));
  // ?sections= splits the grid. A relevance order has no sections; it is
  // also a ?q= search's order until another sort is picked.
  const sections = chosenSections ?? sectionsFrom(defaults?.defaultSections) ?? "day";
  const relevanceOrdered = Boolean(smart) || sort === "relevance" || (Boolean(q) && sort === "newest");
  const groupBy = grid && !relevanceOrdered && sections !== "none" ? sections : undefined;
  // Date sections follow one of the two capture orders; place and camera
  // sections are each newest first.
  const sectionSort: AssetSort | undefined = !groupBy
    ? undefined
    : isDateGroup(groupBy) && sort === "captured_asc"
      ? "captured_asc"
      : "captured_desc";

  // "My uploads" requires both the toggle and a resolved attribution
  // user id on the request Principal. Without a user id the toggle
  // would silently show an empty list, which is misleading -- treat
  // the toggle as off in that case.
  const effectiveMyUploads = myUploads && myUserID > 0;
  // The list's filters, in the shape the server's ListAssetsInput takes
  // (also sent directly as BulkAssetFilter when select-all-matching is active).
  // The metadata export links to the same object without paging, so the
  // export always covers exactly what the list shows.
  const currentBulkFilter: BulkAssetFilter = {
    cameraMake: listParam(cameraMakeValues),
    cameraModel: listParam(cameraModelValues),
    mediaType,
    minDuration,
    maxDuration,
    graphStatus: listParam(graphStatusValues),
    storageLocationId: listParam(storageLocationIdValues),
    lifecycleState: listParam(lifecycleStateValues),
    unlinkedOnly: unlinkedOnly || undefined,
    includeCompanions: includeCompanions || undefined,
    undescribed: undescribed || undefined,
    uploadedByUserId: effectiveMyUploads ? myUserID : urlUploadedBy,
    q: q || undefined,
    tag: tag || undefined,
    location: listParam(locationValues),
    person: listParam(personValues),
    capturedFrom: capturedFrom ? localDayStart(capturedFrom) : undefined,
    capturedTo: capturedTo ? localDayStart(capturedTo, 1) : undefined,
    addedFrom: addedFromAPI,
    addedTo: addedToAPI,
    pick: listParam(pickValues),
    origin: listParam(originValues),
    published: listParam(publishedValues),
    device: listParam(deviceValues),
    minRating: minRating || undefined,
    minQuality,
    minAltitude: minAltitude !== undefined ? Number(minAltitude) : undefined,
    maxAltitude: maxAltitude !== undefined ? Number(maxAltitude) : undefined,
    label: listParam(labelValues),
    hasMetadataConflicts: hasMetadataConflicts || undefined,
    editedNotExported: editedNotExported || undefined,
    final: final || undefined,
    editOutdated: editOutdated || undefined,
    hdr: listParam(hdrValues),
    colorProfile: listParam(colorProfileValues),
    orientation,
    fps: listParam(fpsValues),
    smart: smart || undefined,
    // Dropped once the loaded collections lack the id (deleted or
    // unshared): the server would 404, and the URL's filters can still be
    // listed.
    collection: collectionsData && !collectionsFetching && !openCollection ? undefined : collectionId,
    // Edit mode previews the unsaved filters as the collection's query.
    collectionPreview: editing || undefined,
  };
  const { data: facetsData } = useAssetFacets(currentBulkFilter);
  const { data: locsData } = useStorageLocations();
  const hasAltitude = facetsData?.hasAltitude ?? false;
  // Version stacks (?stack=false turns them off). The trash is managed per
  // file, so it never folds.
  const stackable = !lifecycleStateValues.includes("TRASHED");
  const stackOn = searchParams.get("stack") !== "false";
  const stacked = stackable && stackOn;
  const filterQuery: AssetQueryParams = {
    ...currentBulkFilter,
    stack: stacked ? undefined : false,
    // With smart an explicit "newest" must reach the server (its default
    // there is relevance); client.listAssets sends it in that case.
    sort: sectionSort ?? (!smart && sort === "newest" ? undefined : sort),
  };
  const mapEnabled = config.data?.map?.enabled === true;
  const mapFilterQuery = assetFilterQuery({
    ...filterQuery,
    sort: undefined,
    stack: undefined,
    collectionPreview: undefined,
  }).toString();
  const showOnMapTo = mapFilterQuery ? `/map?${mapFilterQuery}` : "/map";
  const tzOffsetMin = -new Date().getTimezoneOffset();
  // Person sections overlap, so the list is not grouped: each section is
  // loaded by personId.
  const byPerson = groupBy === "person";
  // Their order is fixed: newest capture first within a section.
  const sortLocked = groupBy === "place" || groupBy === "camera" || groupBy === "person";
  const sectionParams: AssetListParams | undefined =
    groupBy && !invalidDuration && !awaitingDefaults
      ? groupBy === "person"
        ? { ...filterQuery }
        : { ...filterQuery, groupBy, tzOffsetMin }
      : undefined;
  const groupsParams = groupBy && sectionParams ? { ...filterQuery, groupBy, tzOffsetMin } : undefined;
  const paged = useAssets({
    limit: PAGE_SIZE,
    offset,
    ...filterQuery,
  }, { enabled: !invalidDuration && !awaitingDefaults && !grid });
  const { query: infinite, assets: gridAssets, setVisibleAssets, onScroll } = useInfiniteAssets(filterQuery, { enabled: !invalidDuration && !awaitingDefaults && grid && !groupBy });
  const groups = useAssetGroups(groupsParams);
  const groupList = groups.data?.groups;
  const sectioned = useSectionAssets(sectionParams, byPerson ? (groupList ?? []) : undefined);
  const listQuery = groupBy ? groups : grid ? infinite : paged;
  const { isLoading, error } = listQuery;
  // A failed next page keeps the loaded ones on screen.
  const isError = grid ? listQuery.isError && !listQuery.data : paged.isError;
  // A 503 is smart search being off, its engine unreachable or its index
  // still loading: an inline notice, not a broken page.
  const smartUnavailable = Boolean(smart) && isError && error instanceof ApiError && error.status === 503;

  const { data: tagData } = useTagCounts();
  const tagCounts = tagData?.tags ?? [];
  const cameraMakes = facetsData?.cameraMakes ?? [];
  const cameraModels = facetsData?.cameraModels ?? [];
  const locations = locsData?.locations ?? [];
  const sectionAssets = sectioned.assets;
  const inSections = Boolean(groupBy);
  const listedAssets = useMemo(() => {
    if (!grid) return paged.data?.assets ?? [];
    if (!inSections) return gridAssets;
    // An asset in several person sections is one listed asset.
    return byPerson ? [...new Map([...sectionAssets.values()].map((a) => [a.id, a])).values()] : [...sectionAssets.values()];
  }, [grid, inSections, byPerson, paged.data?.assets, gridAssets, sectionAssets]);
  const assets = invalidDuration ? [] : listedAssets;
  // A page a refresh left stale still has the total from before it.
  // Past the group limit the sections' counts no longer add up to the list.
  // The person sections overlap: the server counts the distinct assets.
  const sectionTotal =
    groups.data?.total ?? (groups.data?.truncated ? sectioned.total : groupList?.reduce((sum, g) => sum + g.count, 0));
  const listTotal = groupBy
    ? sectionTotal
    : grid
      ? infinite.data?.pages.filter((p) => !p.stale).at(-1)?.total
      : paged.data?.total;
  const total = invalidDuration ? 0 : listTotal ?? 0;
  const { fetchNextPage } = infinite;
  // Cancels a background refresh of the loaded pages, which would otherwise
  // hold back the next one.
  const loadMore = useCallback(() => void fetchNextPage(), [fetchNextPage]);
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  // A table page past the end (its last assets were trashed, purged or removed
  // from the collection, or a link names it) has no rows and so no pager:
  // step back to the last page.
  useEffect(() => {
    if (grid || !paged.data || page <= totalPages) return;
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (totalPages === 1) next.delete("page");
      else next.set("page", String(totalPages));
      return next;
    }, { replace: true });
  }, [grid, page, paged.data, setSearchParams, totalPages]);
  // "Uploaded by" names (admin-only /api/v1/users). Asks for exactly the
  // uploader ids on THIS page via ?ids=, so names resolve on every page --
  // not only for users that happen to fall in the first page of /users.
  // Returns 503 in deployments without attribution wired; the SPA
  // tolerates that as "no names" and falls back to #id.
  const uploaderIds = useMemo(
    () =>
      Array.from(
        new Set(
          [...assets.map((a) => a.uploadedByUserId), ...versionUploaderIds, urlUploadedBy].filter((id): id is number => !!id),
        )
      ).sort((a, b) => a - b),
    [assets, versionUploaderIds, urlUploadedBy]
  );
  const { data: usersData } = useUsers(
    { ids: uploaderIds, limit: Math.min(200, Math.max(1, uploaderIds.length)) },
    { enabled: meData?.isAdmin === true && uploaderIds.length > 0 }
  );
  const usersByID = new Map<number, string>();
  for (const u of usersData?.users ?? []) {
    usersByID.set(u.id, u.username);
  }
  const formatUploadedBy = (id: number | undefined): string => {
    if (id === undefined || id === 0) return "—";
    return usersByID.get(id) ?? `#${id}`;
  };
  const updateFilters = (updates: Record<string, string | string[] | null>) => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.set("page", "1"); // Reset to first page on filter change
    // Sort is a view preference, not part of the saved search.
    if (Object.keys(updates).some((key) => key !== "sort")) forgetCollection(nextParams);
    Object.entries(updates).forEach(([key, value]) => {
      if (value === null || value === "" || (Array.isArray(value) && value.length === 0)) {
        nextParams.delete(key);
      } else if (Array.isArray(value)) {
        nextParams.delete(key);
        for (const item of value) {
          if (item) nextParams.append(key, item);
        }
      } else {
        nextParams.set(key, value);
      }
    });
    setSearchParams(nextParams);
  };
  const changeSort = (value: string) => updateFilters({ sort: !groupBy && value === defaultSort ? null : value });
  // Sort is a view preference, not a filter: Clear Filters keeps it
  // (except relevance, which only means something with ?smart=).
  const clearFilters = () => {
    if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
    searchTimerRef.current = null;
    const nextParams = new URLSearchParams();
    if (sort !== "newest" && sort !== "relevance") nextParams.set("sort", sort);
    for (const key of ["view", "sections", "stack"]) {
      const kept = searchParams.get(key);
      if (kept) nextParams.set(key, kept);
    }
    if (editing) {
      nextParams.set("collection", String(collectionId));
      nextParams.set("edit", "1");
    }
    setSearchParams(nextParams);
  };
  const filterQueryString = useMemo(() => extractFilterQueryString(searchParams), [searchParams]);
  const applySavedFilter = (savedQuery: string) => {
    if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
    searchTimerRef.current = null;
    setSearchParams(applySavedFilterQuery(searchParams, savedQuery));
  };
  // Every active filter, primary row first. The chips and the header's
  // filter actions all derive from this one list, so a filter missing here
  // would be invisible: add one with each new param. `key` names the chip
  // editor (see FilterChipEditor.tsx); boolean filters have no editor.
  const activeFilters: ActiveFilter[] = [];
  const addFilter = (active: unknown, key: string, name: string, text: string, keys: string[]) => {
    if (!active) return;
    activeFilters.push({ key, name, text, updates: Object.fromEntries(keys.map((key) => [key, null])) });
  };
  const uploaderName = urlUploadedBy !== undefined ? (usersByID.get(urlUploadedBy) ?? `user #${urlUploadedBy}`) : "";
  const storageLabelFor = facetLabelLookup(
    facetsData?.storageLocation ?? [],
    (val) => locations.find((loc) => String(loc.id) === val)?.name ?? `#${val}`,
  );
  const hdrLabelFor = facetLabelLookup(
    facetsData?.hdr ?? [],
    (val) => HDR_OPTIONS.find((o) => o.value === val)?.label ?? val,
  );
  const colorProfileLabelFor = facetLabelLookup(
    facetsData?.colorProfile ?? [],
    (val) => COLOR_PROFILE_OPTIONS.find((o) => o.value === val)?.label ?? val,
  );
  const cameraMakeLabelFor = facetLabelLookup(facetsData?.cameraMake ?? []);
  const cameraModelLabelFor = facetLabelLookup(facetsData?.cameraModel ?? []);
  const personLabelFor = facetLabelLookup(facetsData?.person ?? []);
  const locationLabelFor = facetLabelLookup(facetsData?.location ?? []);
  const labelLabelFor = facetLabelLookup(facetsData?.label ?? []);
  const graphStatusLabelFor = facetLabelLookup(facetsData?.graphStatus ?? []);
  const lifecycleStateLabelFor = facetLabelLookup(facetsData?.lifecycleState ?? []);
  addFilter(q, "search", "search", `Search: ${q}`, ["q"]);
  addFilter(smart, "smart", "description search", `Describe it: ${smart}`, ["smart"]);
  addFilter(mediaType, "mediaType", "type", `Type: ${MEDIA_TYPE_OPTIONS.find((o) => o.value === mediaType)?.label}`, ["mediaType"]);
  addFilter(minDuration !== undefined || invalidMin, "minDuration", "min length", `Min length: ${minLength}`, ["minDuration"]);
  addFilter(maxDuration !== undefined || invalidMax, "maxDuration", "max length", `Max length: ${maxLength}`, ["maxDuration"]);
  addFilter(capturedFrom || capturedTo, "captured", "captured", `Captured: ${capturedFrom || capturedTo ? capturedLabel(capturedFrom, capturedTo) : ""}`, ["capturedFrom", "capturedTo"]);
  addFilter(addedFromAPI || addedToAPI, "added", "added", addedFromAPI || addedToAPI ? addedChipLabel(addedFromDay || rawAddedFrom, addedToDay || rawAddedTo) : "", ["addedFrom", "addedTo"]);
  addFilter(locationValues.length > 0, "location", "location", `Place: ${formatFacetValues(locationValues, locationLabelFor)}`, ["location"]);
  addFilter(personValues.length > 0, "person", "person", `Person: ${formatFacetValues(personValues, personLabelFor)}`, ["person"]);
  addFilter(tag, "tag", "tag", `Tag: ${tag}`, ["tag"]);
  addFilter(cameraMakeValues.length > 0, "cameraMake", "camera make", `Camera: ${formatFacetValues(cameraMakeValues, cameraMakeLabelFor)}`, ["cameraMake"]);
  addFilter(cameraModelValues.length > 0, "cameraModel", "camera model", `Camera: ${formatFacetValues(cameraModelValues, cameraModelLabelFor)}`, ["cameraModel"]);
  addFilter(graphStatusValues.length > 0, "graphStatus", "graph status", `Graph status: ${formatFacetValues(graphStatusValues, graphStatusLabelFor)}`, ["graphStatus"]);
  addFilter(lifecycleStateValues.length > 0, "lifecycleState", "lifecycle state", `Lifecycle: ${formatFacetValues(lifecycleStateValues, lifecycleStateLabelFor)}`, ["lifecycleState"]);
  addFilter(
    storageLocationIdValues.length > 0,
    "storageLocationId",
    "storage location",
    `Storage: ${formatFacetValues(storageLocationIdValues.map(String), storageLabelFor)}`,
    ["storageLocationId"],
  );
  const pickLabelFor = (v: string) => (v === "pick" ? "Picked" : v === "reject" ? "Rejected" : v);
  addFilter(
    pickValues.length > 0,
    "pick",
    "pick/reject",
    `Pick/reject: ${formatFacetValues(pickValues, pickLabelFor)}`,
    ["pick"],
  );
  const publishedLabelFor = (v: string) => PUBLISHED_OPTIONS.find((o) => o.value === v)?.label ?? v;
  addFilter(publishedValues.length > 0, "published", "publish state", `Publish state: ${formatFacetValues(publishedValues, publishedLabelFor)}`, ["published"]);
  const originLabelFor = (v: string) => ORIGIN_OPTIONS.find((o) => o.value === v)?.label ?? v;
  addFilter(originValues.length > 0, "origin", "origin", `Origin: ${formatFacetValues(originValues, originLabelFor)}`, ["origin"]);
  const deviceLabelFor = facetLabelLookup(facetsData?.device ?? []);
  addFilter(deviceValues.length > 0, "device", "device", `Device: ${formatFacetValues(deviceValues, deviceLabelFor)}`, ["device"]);
  addFilter(minRating, "minRating", "rating", `Rating ≥ ${minRating}`, ["minRating"]);
  addFilter(labelValues.length > 0, "label", "colour label", `Label: ${formatFacetValues(labelValues, labelLabelFor)}`, ["label"]);
  addFilter(fpsValues.length > 0, "fps", "frame rate", `Frame rate: ${formatFacetValues(fpsOptionValues, (v) => `${v} fps`)}`, ["fps"]);
  addFilter(hdrValues.length > 0, "hdr", "dynamic range", `Dynamic range: ${formatFacetValues(hdrValues, hdrLabelFor)}`, ["hdr"]);
  addFilter(
    colorProfileValues.length > 0,
    "colorProfile",
    "colour profile",
    `Colour profile: ${formatFacetValues(colorProfileValues, colorProfileLabelFor)}`,
    ["colorProfile"],
  );
  addFilter(
    orientation,
    "orientation",
    "orientation",
    `Orientation: ${ORIENTATION_OPTIONS.find((o) => o.value === orientation)?.label}`,
    ["orientation"],
  );
  addFilter(minQuality, "minQuality", "minimum quality", `Quality ≥ ${minQuality}`, ["minQuality"]);
  // Altitude is one chip and one editor (min/max metres); removing it clears both bounds.
  const altitudeText =
    minAltitude !== undefined && maxAltitude !== undefined
      ? `Altitude: ${minAltitude}–${maxAltitude} m`
      : minAltitude !== undefined
        ? `Altitude ≥ ${minAltitude} m`
        : `Altitude ≤ ${maxAltitude} m`;
  addFilter(minAltitude !== undefined || maxAltitude !== undefined, "altitude", "altitude", altitudeText, ["minAltitude", "maxAltitude"]);
  addFilter(hasMetadataConflicts, "hasMetadataConflicts", "metadata conflicts", "Has metadata conflicts", ["hasMetadataConflicts"]);
  addFilter(editedNotExported, "editedNotExported", "edited, not exported", "Edited, not exported", ["editedNotExported"]);
  addFilter(final, "final", "finals only", "Finals only", ["final"]);
  addFilter(editOutdated, "editOutdated", "export outdated", "Export outdated", ["editOutdated"]);
  addFilter(unlinkedOnly, "unlinkedOnly", "unlinked only", "Unlinked only", ["unlinkedOnly"]);
  addFilter(includeCompanions, "includeCompanions", "companions", "Including companions", ["includeCompanions"]);
  addFilter(undescribed, "undescribed", "undescribed", "Undescribed", ["undescribed"]);
  addFilter(effectiveMyUploads, "myUploads", "my uploads", "My uploads", ["myUploads"]);
  // A literal ?uploadedByUserId= (from an opened collection) has no control;
  // its chip is where it is seen and removed. User names are admin-only;
  // others see it labelled by id.
  addFilter(
    urlUploadedBy !== undefined && !effectiveMyUploads,
    "uploadedByUserId",
    "uploader",
    urlUploadedBy === myUserID ? "Uploaded by me" : `Uploaded by ${uploaderName}`,
    ["uploadedByUserId"],
  );
  const hasActiveFilters = activeFilters.length > 0;
  const hasNonLifecycleFilters = activeFilters.length > (lifecycleStateValues.length > 0 ? 1 : 0);
  const removeFilter = (filter: ActiveFilter) => {
    // Search text still waiting for its debounce would bring the search back.
    if ("q" in filter.updates || "smart" in filter.updates) {
      if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
      searchTimerRef.current = null;
    }
    updateFilters(filter.updates);
  };

  return {
    cameraMake,
    cameraModel,
    cameraMakeValues,
    cameraModelValues,
    mediaType,
    showDurationFilters,
    minLength,
    maxLength,
    minDuration,
    maxDuration,
    invalidMin,
    invalidMax,
    invalidRange,
    invalidDuration,
    graphStatus,
    graphStatusValues,
    storageLocationId,
    storageLocationIdValues,
    lifecycleState,
    lifecycleStateValues,
    unlinkedOnly,
    includeCompanions,
    undescribed,
    myUploads,
    myUserID,
    effectiveMyUploads,
    urlUploadedBy,
    collectionId,
    q,
    tag,
    person,
    location,
    personValues,
    locationValues,
    capturedFrom,
    capturedTo,
    addedFromDay,
    addedToDay,
    addedFromRaw,
    addedToRaw,
    pick,
    pickValues,
    originValues,
    publishedValues,
    deviceValues,
    minRating,
    label,
    labelValues,
    hasMetadataConflicts,
    editedNotExported,
    editOutdated,
    smart,
    smartStatus,
    smartAvailable,
    minQuality,
    minAltitude,
    maxAltitude,
    hdr,
    hdrValues,
    colorProfile,
    colorProfileValues,
    orientation,
    fps,
    fpsValues,
    fpsOption,
    fpsOptionValues,
    facetsData,
    defaultSort,
    sortOptions,
    sort,
    page,
    offset,
    view,
    grid,
    rowHeight,
    setRowHeight,
    sections,
    awaitingDefaults,
    relevanceOrdered,
    groupBy,
    sectionSort,
    sortLocked,
    byPerson,
    stackable,
    stackOn,
    stacked,
    filterQuery,
    currentBulkFilter,
    mapEnabled,
    showOnMapTo,
    paged,
    infinite,
    groups,
    groupList,
    sectioned,
    sectionParams,
    groupsParams,
    isLoading,
    error,
    isError,
    smartUnavailable,
    tagCounts,
    cameraMakes,
    cameraModels,
    hasAltitude,
    locations,
    sectionAssets,
    assets,
    listedAssets,
    total,
    listTotal,
    loadMore,
    totalPages,
    onScroll,
    setVisibleAssets,
    formatUploadedBy,
    activeFilters,
    hasActiveFilters,
    hasNonLifecycleFilters,
    updateFilters,
    changeSort,
    clearFilters,
    filterQueryString,
    applySavedFilter,
    removeFilter,
  };
}

export function useAssetListToolbar(someSelected: boolean, isLoading: boolean) {
  const filterCardRef = useRef<HTMLDivElement>(null);
  const toolbarRef = useRef<HTMLDivElement>(null);
  const belowToolbarRef = useRef<HTMLDivElement>(null);
  const [toolbarVisible, setToolbarVisible] = useState(false);
  const [toolbarFiltersOpen, setToolbarFiltersOpen] = useState(false);
  const prevToolbarVisibleRef = useRef(toolbarVisible);
  const prevStickyGapRef = useRef<number | null>(null);

  useEffect(() => {
    const el = filterCardRef.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    const scroller = scrollParentOf(el);
    const root = scroller === document.scrollingElement ? null : scroller;
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (!entry) return;
        const visible = !entry.isIntersecting;
        setToolbarVisible(visible);
        if (!visible) setToolbarFiltersOpen(false);
      },
      { root, threshold: 0 },
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  useLayoutEffect(() => {
    const card = filterCardRef.current;
    const below = belowToolbarRef.current;
    if (!card || !below) return;

    const scroller = scrollParentOf(card);
    const cardRect = card.getBoundingClientRect();
    if (cardRect.height > 0 && !toolbarVisible) {
      const rootTop = scroller === document.scrollingElement ? 0 : scroller.getBoundingClientRect().top;
      if (cardRect.bottom <= rootTop) {
        setToolbarVisible(true);
      }
    }

    const gap = below.offsetTop - (card.offsetTop + card.offsetHeight);
    if (prevStickyGapRef.current !== null && toolbarVisible !== prevToolbarVisibleRef.current) {
      const delta = gap - prevStickyGapRef.current;
      if (delta !== 0) {
        scroller.scrollTop += delta;
      }
    }
    prevToolbarVisibleRef.current = toolbarVisible;
    prevStickyGapRef.current = gap;
  }, [toolbarVisible, someSelected, isLoading]);

  useEffect(() => {
    if (!toolbarFiltersOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setToolbarFiltersOpen(false);
    };
    const onPointerDown = (e: PointerEvent) => {
      if (toolbarRef.current && e.target instanceof Node && !toolbarRef.current.contains(e.target)) {
        setToolbarFiltersOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("pointerdown", onPointerDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("pointerdown", onPointerDown);
    };
  }, [toolbarFiltersOpen]);

  return { filterCardRef, toolbarRef, belowToolbarRef, toolbarVisible, toolbarFiltersOpen, setToolbarFiltersOpen };
}
