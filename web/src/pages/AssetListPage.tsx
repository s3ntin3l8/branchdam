import { useCallback, useEffect, Fragment, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigationType, useSearchParams, Link, type LinkProps } from "react-router";
import { assetFilterQuery } from "../lib/assetQuery";
import { useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../api/client";
import { useAssetFacets, useFaceClusters, useFaceStatus, useAssetGroups, useConfig, useAssets, useSectionAssets, fetchSectionAssets, useCollections, useCreateCollection, useDeleteAsset, useInfiniteAssets, usePeople, useMe, usePurgeTrash, useRestoreAsset, useSmartSearchStatus, useStorageLocations, useTagCounts, useUpdateCollection, useUsers } from "../hooks/queries";
import ConfirmDialog from "../components/ConfirmDialog";
import Dialog from "../components/Dialog";
import LocationSelect from "../components/LocationSelect";
import BulkSelectionBar, { SelectionSummary } from "../components/BulkSelectionBar";
import {
  altitudeFromParams,
  collectionHref,
  collectionQueryFromParams,
  colorProfileFromParams,
  durationFromParams,
  fpsFromParams,
  hdrFromParams,
  keepStoredValues,
  mediaTypeFromParams,
  minQualityFromParams,
} from "../lib/collectionParams";
import { ListedQualityBadge } from "../components/AssetQuality";
import ColumnPicker from "../components/ColumnPicker";
import { useAssetColumns } from "../hooks/useAssetColumns";
import { KEEP_SCROLL, useListScroll } from "../hooks/useListScroll";
import { ASSET_COLUMNS, FIXED_COLUMNS_MIN_WIDTH, type AssetCellContext, type AssetColumnSort } from "../lib/assetColumns";
import { TAG_SUGGESTIONS_ID } from "../components/AssetRowEditors";
import { Toast } from "../components/faces";
import FrameSetBadge from "../components/FrameSetBadge";
import type {
  Asset,
  AssetGroup,
  AssetListParams,
  AssetQueryParams,
  AssetSort,
  BulkAssetFilter,
  CollectionQuery,
  PurgeTrashRequest,
} from "../api/types";
import { localDayStart } from "../lib/fileMetadata";
import ExportMetadataMenu from "../components/ExportMetadataMenu";
import { formatMediaTime, logColorProfileLabel } from "../lib/videoMetadata";
import AssetGrid from "../components/AssetGrid";
import { revealFrom } from "../hooks/useReveal";
import VersionRows from "../components/VersionRows";
import { useStackVersions } from "../hooks/useStackVersions";
import { placeVersions, useStackedTiles, type StackView } from "../lib/stackTiles";
import PeekProvider from "../components/PeekProvider";
import { PeekRow, PeekThumbnail } from "../components/PeekTable";
import AssetViewControls from "../components/AssetViewControls";
import AssetSectionGrid from "../components/AssetSectionGrid";
import { isDateGroup, SECTION_OPTIONS, sectionIdsKey, sectionsFrom } from "../lib/assetSections";
import { assetViewFrom, clampRowHeight, isVideo, storeAssetListQuery, storeAssetView, storeRowHeight, storedAssetView, storedRowHeight, type AssetView } from "../lib/assetView";
import { LIST_PAGE_SIZE } from "../lib/listContext";
import { ListedAssetsContext, useAssetLink, type ListedAssets } from "../hooks/useAssetLink";
import { scrollParentOf } from "../lib/scrollParent";

const PAGE_SIZE = LIST_PAGE_SIZE;
const SEARCH_DEBOUNCE_MS = 300;
const MAX_TOOLBAR_CHIPS = 2;

// The server's whitelist (internal/httpapi's ListAssetsInput.Sort). A
// ?sort= outside it falls back to "newest" here instead of a 422.
const SORT_OPTIONS: { value: AssetSort; label: string }[] = [
  { value: "newest", label: "Newest first" },
  { value: "relevance", label: "Relevance" },
  { value: "name_asc", label: "File name (A-Z)" },
  { value: "name_desc", label: "File name (Z-A)" },
  { value: "created_desc", label: "Indexed (newest)" },
  { value: "created_asc", label: "Indexed (oldest)" },
  { value: "captured_desc", label: "Captured (newest)" },
  { value: "captured_asc", label: "Captured (oldest)" },
  { value: "size_desc", label: "Size (largest)" },
  { value: "size_asc", label: "Size (smallest)" },
  { value: "camera_asc", label: "Camera (A-Z)" },
  { value: "camera_desc", label: "Camera (Z-A)" },
  { value: "quality", label: "Best quality first" },
];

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

const QUALITY_THRESHOLDS = [40, 60, 80];

// The colour labels Lightroom and Bridge write to XMP:Label. A file can
// carry any other string; the select keeps an unknown ?label= as an option.
const LABEL_OPTIONS = ["Red", "Yellow", "Green", "Blue", "Purple"];

// The dynamic range classes ffprobe:hdr records (docs/schema.md "Video
// production fields").
const HDR_OPTIONS: { value: string; label: string }[] = [
  { value: "pq", label: "HDR (PQ)" },
  { value: "hlg", label: "HDR (HLG)" },
  { value: "none", label: "SDR" },
];

// Camera-recorded colour profiles (internal:color_profile).
const COLOR_PROFILE_OPTIONS: { value: string; label: string }[] = [
  { value: "log", label: "Log (needs LUT)" },
  { value: "hlg", label: "HLG" },
  { value: "normal", label: "Standard" },
];

// Common frame rates. The server matches ffprobe:fps at 2 decimals; a
// ?fps= outside this list (a link from an asset's own rate) is kept as an
// extra option.
const FPS_OPTIONS = ["23.976", "24", "25", "29.97", "30", "50", "59.94", "60"];

function sameFps(a: string, b: string): boolean {
  return Math.round(Number(a) * 100) === Math.round(Number(b) * 100);
}

// canTrash reports whether a row may be trashed, individually or as part of
// the bulk selection. ARCHIVED/TRASHED rows are already out (they offer
// Restore instead), and a MISSING row's file is gone from its recorded
// path, so there is nothing for Trash to move -- the row is kept per
// invariant 1 and relinks itself if the file reappears.
function canTrash(a: Asset): boolean {
  return a.lifecycleState !== "ARCHIVED" && a.lifecycleState !== "TRASHED" && a.lifecycleState !== "MISSING";
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

// capturedLabel words the capture range of the chip: "2–25 Aug",
// "28 Jul – 3 Aug", "from 2 Aug". Both days are valid YYYY-MM-DD or empty;
// the year is shown only when it is not the current one.
function capturedLabel(from: string, to: string): string {
  const thisYear = new Date().getFullYear();
  const parts = (day: string) => {
    const [year, month, date] = day.split("-").map(Number);
    return { year, month: MONTHS[month - 1], date };
  };
  const text = (day: string, withYear: boolean) => {
    const { year, month, date } = parts(day);
    return `${date} ${month}${withYear ? ` ${year}` : ""}`;
  };
  const single = (day: string) => text(day, parts(day).year !== thisYear);
  if (!from) return `until ${single(to)}`;
  if (!to) return `from ${single(from)}`;
  if (from === to) return single(from);
  const a = parts(from);
  const b = parts(to);
  if (a.year !== b.year) return `${text(from, true)} – ${text(to, true)}`;
  if (a.month === b.month && from < to) return `${a.date}–${single(to)}`;
  return `${text(from, false)} – ${single(to)}`;
}

function isISOInstant(raw: string): boolean {
  return raw.includes("T") && !Number.isNaN(Date.parse(raw));
}

function formatAddedInstant(d: Date, withYear: boolean): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getDate()} ${MONTHS[d.getMonth()]}${withYear ? ` ${d.getFullYear()}` : ""} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function addedChipLabel(from: string, to: string): string {
  if ((!from || localDayStart(from)) && (!to || localDayStart(to))) {
    return `Added: ${capturedLabel(from, to)}`;
  }
  const thisYear = new Date().getFullYear();
  const fromMs = from ? Date.parse(from) : NaN;
  const toMs = to ? Date.parse(to) : NaN;
  const fromDate = !Number.isNaN(fromMs) ? new Date(fromMs) : undefined;
  const toDate = !Number.isNaN(toMs)
    ? new Date(fromDate && toMs > fromMs ? toMs - 1000 : toMs)
    : undefined;
  const fmt = (d: Date) => formatAddedInstant(d, d.getFullYear() !== thisYear);
  if (fromDate && toDate) return `Added ${fmt(fromDate)} – ${fmt(toDate)}`;
  if (fromDate) return `Added from ${fmt(fromDate)}`;
  if (toDate) return `Added until ${fmt(toDate)}`;
  return "Added";
}

// One active filter of the list, shown as a removable chip. `updates` is
// what its ✕ hands to updateFilters; `inPanel` marks a filter whose control
// lives under "More filters".
interface ActiveFilter {
  name: string;
  text: string;
  updates: Record<string, null>;
  inPanel?: boolean;
}

type SearchMode = "words" | "smart";

const MEDIA_TYPE_OPTIONS = [
  { value: "", label: "All" },
  { value: "photo", label: "Photos" },
  { value: "video", label: "Videos" },
  { value: "audio", label: "Audio" },
  { value: "timelapse", label: "Timelapses" },
  { value: "panorama", label: "Panoramas" },
] as const;

const DURATION_FIELDS = [
  { key: "minDuration", label: "Min length" },
  { key: "maxDuration", label: "Max length" },
] as const;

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

  const cameraMake = searchParams.get("cameraMake") || "";
  const cameraModel = searchParams.get("cameraModel") || "";
  const mediaType = mediaTypeFromParams(searchParams);
  const showDurationFilters = mediaType === "video" || mediaType === "audio";
  const { minLength, maxLength, minDuration, maxDuration, invalidMin, invalidMax, invalidRange } = durationFromParams(searchParams);
  const invalidDuration = invalidMin || invalidMax || invalidRange;
  const graphStatus = (searchParams.get("graphStatus") as Asset["graphStatus"]) || "";
  const rawStorageLocationId = Number(searchParams.get("storageLocationId"));
  // A malformed ?storageLocationId= must not reach the API as NaN.
  const storageLocationId =
    searchParams.get("storageLocationId") && Number.isFinite(rawStorageLocationId) ? rawStorageLocationId : undefined;
  const lifecycleState = (searchParams.get("lifecycleState") as Asset["lifecycleState"]) || "";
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
  const person = searchParams.get("person") || "";
  const { data: peopleData } = usePeople();
  // The Person sections need face recognition on, or a named, visible person.
  const faceStatus = useFaceStatus();
  const { data: namedPeople } = useFaceClusters({ named: "yes", minAppearances: 0, limit: 1 });
  const peopleSections = faceStatus.data?.enabled === true || (namedPeople?.clusters?.length ?? 0) > 0;
  const location = searchParams.get("location") || "";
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
  const addedFromAPI = addedFromDay ? localDayStart(addedFromDay) : isISOInstant(rawAddedFrom) ? rawAddedFrom : undefined;
  const addedToAPI = addedToDay ? localDayStart(addedToDay, 1) : isISOInstant(rawAddedTo) ? rawAddedTo : undefined;
  const rawMinRating = Number(searchParams.get("minRating"));
  const minRating = Number.isInteger(rawMinRating) && rawMinRating >= 1 && rawMinRating <= 5 ? rawMinRating : 0;
  const label = searchParams.get("label") || "";
  const hasMetadataConflicts = searchParams.get("hasMetadataConflicts") === "true";
  const editedNotExported = searchParams.get("editedNotExported") === "true";
  // ?smart= is a "Describe it" search (docs/smart-search.md): the server
  // scores footage by what it shows and orders it by relevance by default.
  const smart = searchParams.get("smart") || "";
  const { data: smartStatus } = useSmartSearchStatus();
  const smartAvailable = smartStatus?.enabled === true && smartStatus.configured;
  const columns = useAssetColumns();
  const offeredColumns = ASSET_COLUMNS.filter((c) => !c.needsSmartSearch || smartStatus?.enabled === true);
  const shownColumns = offeredColumns.filter((c) => columns.visible.has(c.id));
  const qualityColumnShown = shownColumns.some((c) => c.id === "quality");
  const tableMinWidth = shownColumns.reduce((sum, c) => sum + c.minWidth, FIXED_COLUMNS_MIN_WIDTH);
  // Stored scores can still filter and sort assets when the worker is off.
  const minQuality = minQualityFromParams(searchParams);
  const minAltitude = altitudeFromParams(searchParams, "minAltitude");
  const maxAltitude = altitudeFromParams(searchParams, "maxAltitude");
  const hdr = hdrFromParams(searchParams);
  const colorProfile = colorProfileFromParams(searchParams);
  const fps = fpsFromParams(searchParams);
  // The select's value is the listed rate the URL's one equals, so
  // ?fps=29.970 still shows "29.97".
  const fpsOption = fps ? (FPS_OPTIONS.find((o) => sameFps(o, fps)) ?? fps) : "";
  const defaultSort: AssetSort = smart ? "relevance" : "newest";
  const rawSort = searchParams.get("sort") || defaultSort;
  const sortOptions = SORT_OPTIONS.filter((o) => o.value !== "quality" || smartAvailable || rawSort === "quality");
  const sort = sortOptions.find((o) => o.value === rawSort)?.value ?? defaultSort;
  const parsedPage = Number(searchParams.get("page") || "1");
  const page = Number.isFinite(parsedPage) ? Math.max(1, Math.floor(parsedPage)) : 1;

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

  const { data: facetsData } = useAssetFacets();
  const { data: locsData } = useStorageLocations();
  const { data: meData, isPending: mePending } = useMe();
  const myUserID = meData?.attributionUserId ?? 0;
  // "My uploads" requires both the toggle and a resolved attribution
  // user id on the request Principal. Without a user id the toggle
  // would silently show an empty list, which is misleading -- treat
  // the toggle as off in that case.
  const effectiveMyUploads = myUploads && myUserID > 0;
  // The open smart collection (?collection=<id>), named in a chip. The
  // filters themselves are ordinary URL params; removing the chip keeps
  // them and drops the collection's hand-picked lists. The collections
  // list names the chip and says whether there are any such lists.
  const {
    data: collectionsData,
    isPending: collectionsPending,
    isFetching: collectionsFetching,
  } = useCollections({ enabled: collectionId !== undefined });
  const openCollection = collectionId ? collectionsData?.collections.find((c) => c.id === collectionId) : undefined;
  const ownedCollection = myUserID > 0 && openCollection?.ownerUserId === myUserID ? openCollection : undefined;
  // ?edit=1 (the Collections tab's "Edit filters") keeps the collection
  // while its filters change, so they can be saved back to it. Anyone can
  // type the URL, so it is ignored once the collection turns out not to be
  // the caller's (writes are owner-only).
  const canSaveTo = ownedCollection?.queryValid === true;
  const editing =
    collectionId !== undefined &&
    searchParams.get("edit") === "1" &&
    (canSaveTo || collectionsPending || mePending);
  // A changed filter means the list no longer is the open collection's
  // saved search, unless it is being edited.
  // Read through a ref: the search box's debounce calls this after the
  // render that scheduled it, when edit mode may since have turned out not
  // to apply.
  const editingRef = useRef(editing);
  useEffect(() => {
    editingRef.current = editing;
  }, [editing]);
  const forgetCollection = (params: URLSearchParams) => {
    if (editingRef.current) return;
    params.delete("collection");
    params.delete("edit");
  };
  // The list's filters, in the shape the server's ListAssetsInput takes
  // (also sent directly as BulkAssetFilter when select-all-matching is active).
  // The metadata export links to the same object without paging, so the
  // export always covers exactly what the list shows.
  const currentBulkFilter: BulkAssetFilter = {
    cameraMake: cameraMake || undefined,
    cameraModel: cameraModel || undefined,
    mediaType,
    minDuration,
    maxDuration,
    graphStatus: graphStatus || undefined,
    storageLocationId,
    lifecycleState: lifecycleState || undefined,
    unlinkedOnly: unlinkedOnly || undefined,
    includeCompanions: includeCompanions || undefined,
    undescribed: undescribed || undefined,
    uploadedByUserId: effectiveMyUploads ? myUserID : urlUploadedBy,
    q: q || undefined,
    tag: tag || undefined,
    location: location || undefined,
    person: person || undefined,
    capturedFrom: capturedFrom ? localDayStart(capturedFrom) : undefined,
    capturedTo: capturedTo ? localDayStart(capturedTo, 1) : undefined,
    addedFrom: addedFromAPI,
    addedTo: addedToAPI,
    minRating: minRating || undefined,
    minQuality,
    minAltitude: minAltitude !== undefined ? Number(minAltitude) : undefined,
    maxAltitude: maxAltitude !== undefined ? Number(maxAltitude) : undefined,
    label: label || undefined,
    hasMetadataConflicts: hasMetadataConflicts || undefined,
    editedNotExported: editedNotExported || undefined,
    hdr,
    colorProfile,
    fps,
    smart: smart || undefined,
    // Dropped once the loaded collections lack the id (deleted or
    // unshared): the server would 404, and the URL's filters can still be
    // listed.
    collection: collectionsData && !collectionsFetching && !openCollection ? undefined : collectionId,
    // Edit mode previews the unsaved filters as the collection's query.
    collectionPreview: editing || undefined,
  };
  // Version stacks (?stack=false turns them off). The trash is managed per
  // file, so it never folds.
  const stackable = lifecycleState !== "TRASHED";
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
  // Removing the last assets on a collection page can move its final page.
  useEffect(() => {
    if (!filterQuery.collection || grid || !paged.data || page <= totalPages) return;
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (totalPages === 1) next.delete("page");
      else next.set("page", String(totalPages));
      return next;
    }, { replace: true });
  }, [filterQuery.collection, grid, page, paged.data, setSearchParams, totalPages]);

  // Uploaders of expanded version rows, which the page's assets don't hold.
  const [versionUploaderIds, setVersionUploaderIds] = useState<number[]>([]);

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

  // The search box edits local state and commits to ?q= ("Words") or
  // ?smart= ("Describe it") after a short pause (or on Enter), so typing
  // doesn't refetch per keystroke. A ?q=/?smart= change from elsewhere
  // (Clear Filters, back/forward) resets the box and follows its mode.
  const [mode, setMode] = useState<SearchMode>(smart ? "smart" : "words");
  const [searchInput, setSearchInput] = useState(smart || q);
  const [prevSearch, setPrevSearch] = useState({ q, smart });
  if (q !== prevSearch.q || smart !== prevSearch.smart) {
    const nextMode: SearchMode = smart ? "smart" : q ? "words" : mode;
    setPrevSearch({ q, smart });
    setMode(nextMode);
    setSearchInput(nextMode === "smart" ? smart : q);
  }
  const searchKey = mode === "smart" ? "smart" : "q";
  // A ?smart= link keeps the mode toggle visible so it can switch to words
  // even when smart search is off or has no ML service URL.
  const showModeToggle = smartAvailable || Boolean(smart);
  const searchTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (searchTimer.current) clearTimeout(searchTimer.current);
    },
    []
  );
  const commitSearch = (value: string, key: "q" | "smart" = searchKey) => {
    if (searchTimer.current) clearTimeout(searchTimer.current);
    searchTimer.current = null;
    const next = value.trim();
    // Functional update: the debounce fires after the render that
    // scheduled it, so read the CURRENT params, not this closure's.
    setSearchParams((prev) => {
      if ((prev.get(key) || "") === next) return prev;
      const nextParams = new URLSearchParams(prev);
      nextParams.set("page", "1");
      forgetCollection(nextParams);
      if (next) nextParams.set(key, next);
      else nextParams.delete(key);
      return nextParams;
    });
  };
  const onSearchChange = (value: string) => {
    setSearchInput(value);
    if (searchTimer.current) clearTimeout(searchTimer.current);
    const key = searchKey;
    searchTimer.current = setTimeout(() => commitSearch(value, key), SEARCH_DEBOUNCE_MS);
  };
  // Switching the mode carries the box's text over to the other parameter.
  // With an empty box the mode is deliberately UI-only: only ?q=/?smart=
  // are URL state, so a reload of an empty "Describe it" box comes back
  // in "Words" (nothing was searched, so nothing is lost).
  const switchMode = (next: SearchMode) => {
    if (next === mode) return;
    if (searchTimer.current) clearTimeout(searchTimer.current);
    searchTimer.current = null;
    setMode(next);
    const text = searchInput.trim();
    setSearchParams((prev) => {
      const nextParams = new URLSearchParams(prev);
      nextParams.delete("q");
      nextParams.delete("smart");
      // Relevance only means something with smart; leaving it, fall back
      // to the default order rather than keep a no-op sort.
      if (next === "words" && nextParams.get("sort") === "relevance") nextParams.delete("sort");
      if (text) nextParams.set(next === "smart" ? "smart" : "q", text);
      nextParams.set("page", "1");
      return nextParams;
    });
  };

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

  // A bulk filter carries the collection, so metadata edits by filter apply
  // to what the list shows. Wait until the collections have loaded: only
  // then is it known whether the id is still sent.
  const collectionLoading = collectionId !== undefined && (collectionsPending || (collectionsFetching && !openCollection));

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

  const updateFilters = (updates: Record<string, string | null>) => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.set("page", "1"); // Reset to first page on filter change
    // Sort is a view preference, not part of the saved search.
    if (Object.keys(updates).some((key) => key !== "sort")) forgetCollection(nextParams);
    Object.entries(updates).forEach(([key, value]) => {
      if (value === null || value === "") {
        nextParams.delete(key);
      } else {
        nextParams.set(key, value);
      }
    });
    setSearchParams(nextParams);
  };
  const changeSort = (value: string) => updateFilters({ sort: !groupBy && value === defaultSort ? null : value });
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

  // Sort is a view preference, not a filter: Clear Filters keeps it
  // (except relevance, which only means something with ?smart=).
  const clearFilters = () => {
    if (searchTimer.current) clearTimeout(searchTimer.current);
    searchTimer.current = null;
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

  // Every active filter, primary row first. The chips, the "More filters"
  // count and the header's filter actions all derive from this one list, so
  // a filter missing here would be invisible: add one with each new param.
  const activeFilters: ActiveFilter[] = [];
  const addFilter = (active: unknown, name: string, text: string, keys: string[], inPanel = false) => {
    if (!active) return;
    activeFilters.push({ name, text, updates: Object.fromEntries(keys.map((key) => [key, null])), inPanel });
  };
  const uploaderName = urlUploadedBy !== undefined ? (usersByID.get(urlUploadedBy) ?? `user #${urlUploadedBy}`) : "";
  const storageName = locations.find((loc) => loc.id === storageLocationId)?.name ?? `#${storageLocationId}`;
  addFilter(q, "search", `Search: ${q}`, ["q"]);
  addFilter(smart, "description search", `Describe it: ${smart}`, ["smart"]);
  addFilter(mediaType, "type", `Type: ${MEDIA_TYPE_OPTIONS.find((o) => o.value === mediaType)?.label}`, ["mediaType"]);
  addFilter(minDuration !== undefined || invalidMin, "min length", `Min length: ${minLength}`, ["minDuration"]);
  addFilter(maxDuration !== undefined || invalidMax, "max length", `Max length: ${maxLength}`, ["maxDuration"]);
  addFilter(capturedFrom || capturedTo, "captured", `Captured: ${capturedFrom || capturedTo ? capturedLabel(capturedFrom, capturedTo) : ""}`, ["capturedFrom", "capturedTo"]);
  addFilter(addedFromAPI || addedToAPI, "added", addedFromAPI || addedToAPI ? addedChipLabel(addedFromDay || rawAddedFrom, addedToDay || rawAddedTo) : "", ["addedFrom", "addedTo"], Boolean(addedFromDay || addedToDay));
  addFilter(location, "location", `Location: ${location}`, ["location"]);
  addFilter(person, "person", `Person: ${person}`, ["person"]);
  addFilter(tag, "tag", `Tag: ${tag}`, ["tag"], true);
  addFilter(cameraMake, "camera make", `Make: ${cameraMake}`, ["cameraMake"], true);
  addFilter(cameraModel, "camera model", `Camera: ${cameraModel}`, ["cameraModel"], true);
  addFilter(graphStatus, "graph status", `Graph status: ${graphStatus}`, ["graphStatus"], true);
  addFilter(lifecycleState, "lifecycle state", `Lifecycle: ${lifecycleState}`, ["lifecycleState"], true);
  addFilter(storageLocationId, "storage location", `Storage: ${storageName}`, ["storageLocationId"], true);
  addFilter(minRating, "rating", `Rating ≥ ${minRating}`, ["minRating"], true);
  addFilter(label, "colour label", `Label: ${label}`, ["label"], true);
  addFilter(fps, "frame rate", `Frame rate: ${fpsOption} fps`, ["fps"], true);
  addFilter(hdr, "dynamic range", `Dynamic range: ${HDR_OPTIONS.find((o) => o.value === hdr)?.label}`, ["hdr"], true);
  addFilter(
    colorProfile,
    "colour profile",
    `Colour profile: ${COLOR_PROFILE_OPTIONS.find((o) => o.value === colorProfile)?.label}`,
    ["colorProfile"],
    true,
  );
  addFilter(minQuality, "minimum quality", `Quality ≥ ${minQuality}`, ["minQuality"], true);
  addFilter(minAltitude, "min altitude", `Altitude ≥ ${minAltitude} m`, ["minAltitude"], true);
  addFilter(maxAltitude, "max altitude", `Altitude ≤ ${maxAltitude} m`, ["maxAltitude"], true);
  addFilter(hasMetadataConflicts, "metadata conflicts", "Has metadata conflicts", ["hasMetadataConflicts"], true);
  addFilter(editedNotExported, "edited, not exported", "Edited, not exported", ["editedNotExported"], true);
  addFilter(unlinkedOnly, "unlinked only", "Unlinked only", ["unlinkedOnly"], true);
  addFilter(includeCompanions, "companions", "Including companions", ["includeCompanions"], true);
  addFilter(undescribed, "undescribed", "Undescribed", ["undescribed"], true);
  addFilter(effectiveMyUploads, "my uploads", "My uploads", ["myUploads"], true);
  // A literal ?uploadedByUserId= (from an opened collection) has no control;
  // its chip is where it is seen and removed. User names are admin-only;
  // others see it labelled by id.
  addFilter(
    urlUploadedBy !== undefined && !effectiveMyUploads,
    "uploader",
    urlUploadedBy === myUserID ? "Uploaded by me" : `Uploaded by ${uploaderName}`,
    ["uploadedByUserId"],
    true,
  );
  const panelFilterCount = activeFilters.filter((f) => f.inPanel).length;
  const hasActiveFilters = activeFilters.length > 0;
  const hasNonLifecycleFilters = activeFilters.length > (lifecycleState ? 1 : 0);

  // "More filters" opens by itself when one of its filters becomes active (a
  // shared link, or "My uploads" once /me resolves), and only the button
  // closes it.
  const [panelOpen, setPanelOpen] = useState(false);
  const [hadPanelFilters, setHadPanelFilters] = useState(false);
  if (panelFilterCount > 0 !== hadPanelFilters) {
    setHadPanelFilters(panelFilterCount > 0);
    if (panelFilterCount > 0) setPanelOpen(true);
  }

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

  const removeFilter = (filter: ActiveFilter) => {
    // Search text still waiting for its debounce would bring the search back.
    if ("q" in filter.updates || "smart" in filter.updates) {
      if (searchTimer.current) clearTimeout(searchTimer.current);
      searchTimer.current = null;
    }
    updateFilters(filter.updates);
  };

  // "Empty trash" deletes every trashed asset the caller may delete, with
  // no filters: offer it only on the unfiltered trash view, so the count
  // the dialog confirms is the count it deletes. A filtered trash view
  // deletes by selection instead.
  const canEmptyTrash = trashView && !hasNonLifecycleFilters && !collectionId && total > 0;

  const [saving, setSaving] = useState(false);
  // "My uploads" is saved as the caller's literal user id; until /me has
  // resolved it the saved query would be narrower than the list shown.
  const myUploadsPending = myUploads && myUserID <= 0;
  const removeCollectionChip = () => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.delete("collection");
    nextParams.delete("edit");
    setSearchParams(nextParams);
  };
  const updateCollection = useUpdateCollection();
  // The URL as of now, for the save's response handler.
  const latestParams = useRef(searchParams);
  useEffect(() => {
    latestParams.current = searchParams;
  }, [searchParams]);
  // Leaving edit mode shows the collection as it is saved: unsaved filter
  // changes are dropped.
  const leaveEditMode = (id: number, query: CollectionQuery) => {
    if (searchTimer.current) clearTimeout(searchTimer.current);
    searchTimer.current = null;
    updateCollection.reset();
    setSearchInput(query.smart || query.q || "");
    const href = collectionHref(id, query);
    const nextParams = new URLSearchParams(href.slice(href.indexOf("?")));
    for (const key of ["sort", "view", "sections", "stack"]) {
      const kept = latestParams.current.get(key);
      if (kept) nextParams.set(key, kept);
    }
    setSearchParams(nextParams);
  };
  // Saving filters that are all cleared stores {}: the collection then holds
  // only its hand-picked assets.
  // Search text still waiting for its debounce is saved too.
  const pendingSearch = searchInput.trim() !== (smart || q).trim();
  const savesNoFilters =
    editing &&
    ownedCollection !== undefined &&
    !pendingSearch &&
    Object.keys(keepStoredValues(collectionQueryFromParams(searchParams, myUserID), ownedCollection.query)).length === 0;
  const saveToCollection = () => {
    if (!openCollection) return;
    const params = new URLSearchParams(searchParams);
    // Include search text still waiting for its debounce.
    if (searchTimer.current) {
      const text = searchInput.trim();
      if (text) params.set(searchKey, text);
      else params.delete(searchKey);
      commitSearch(searchInput);
    }
    const listed = collectionQueryFromParams(params, myUserID);
    updateCollection.mutate(
      {
        id: openCollection.id,
        body: {
          name: openCollection.name,
          query: keepStoredValues(listed, openCollection.query),
          shared: openCollection.shared,
        },
      },
      {
        onSuccess: (saved) => {
          // If filters changed or the user went elsewhere while the save was
          // in flight, stay put: leaving would throw that input away.
          const now = latestParams.current;
          const unchanged =
            searchTimer.current === null &&
            now.get("collection") === String(saved.id) &&
            now.get("edit") === "1" &&
            JSON.stringify(collectionQueryFromParams(now, myUserID)) === JSON.stringify(listed);
          if (unchanged) leaveEditMode(saved.id, saved.query);
        },
      },
    );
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

// SaveCollectionDialog saves the list's current filters (not page or
// sort) as a smart collection: a saved search that fills itself.
function SaveCollectionDialog({
  query,
  filtersPending,
  onClose,
  onSaved,
}: {
  query: CollectionQuery;
  filtersPending: boolean;
  onClose: () => void;
  onSaved: (id: number) => void;
}) {
  const create = useCreateCollection();
  const [name, setName] = useState("");
  const [shared, setShared] = useState(false);
  const trimmed = name.trim();
  const submit = () => {
    if (!trimmed || filtersPending) return;
    create.mutate(
      { name: trimmed, shared, query },
      { onSuccess: (c) => onSaved(c.id) },
    );
  };
  return (
    <Dialog title="Save as collection" onClose={onClose} dismissible={!create.isPending}>
      <form
        className="space-y-4 text-xs"
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        <p className="text-neutral-400">
          The collection keeps these filters, so footage that matches them later shows up in it on its own.
        </p>
        <div>
          <label htmlFor="collection-name" className="block text-neutral-400 mb-1">
            Name
          </label>
          <input
            id="collection-name"
            value={name}
            maxLength={80}
            onChange={(e) => setName(e.target.value)}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
        </div>
        <label className="flex items-center gap-2 text-neutral-300">
          <input
            type="checkbox"
            checked={shared}
            onChange={(e) => setShared(e.target.checked)}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          Share with every user
        </label>
        {create.isError && (
          <p role="alert" className="text-red-400">
            Could not save: {create.error.message}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={create.isPending}
            className="rounded border border-neutral-700 px-3 py-1.5 text-neutral-300 hover:bg-neutral-800"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={!trimmed || filtersPending || create.isPending}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {create.isPending ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
