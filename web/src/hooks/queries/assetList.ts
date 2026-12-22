import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import {
  keepPreviousData,
  type InfiniteData,
  type QueryClient,
  useInfiniteQuery,
  useQueries,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";
import type { Asset, AssetGroup, AssetGroupsParams, AssetGroupsResponse, AssetQueryParams } from "../../api/types";
import { assetFilterQuery } from "../../lib/assetQuery";

export function useAssets(
  params: import("../../api/types").AssetQueryParams = {},
  options: { enabled?: boolean; keepPreviousData?: boolean } = {}
) {
  return useQuery({
    queryKey: ["assets", params],
    queryFn: () => api.listAssets(params),
    enabled: options.enabled ?? true,
    placeholderData: options.keepPreviousData ? keepPreviousData : undefined,
  });
}

// Keyed under "assets" so the list's SSE and mutation invalidations cover it.
export function useAssetStack(id: number, params: import("../../api/types").AssetQueryParams) {
  return useQuery({
    queryKey: ["assets", "stack", id, params],
    queryFn: () => api.getAssetStack(id, params),
  });
}

export const ASSET_GRID_PAGE_SIZE = 100;

const GRID_QUERY_KEY = ["assets", "infinite"] as const;

// How many stale pages the grid requests after one refresh or scroll. After
// many assets were added, each request can bring the next stale page into view.
const MAX_STALE_PAGE_REQUESTS = 5;

// createAssetListRefresh returns the live-update refresh of the asset lists.
// The grid's refetch takes several requests (see useInfiniteAssets), so a
// change event must not cancel one already running: frequent events would then
// keep its pages stale and drop the next one. It refetches once more
// afterwards instead.
export function createAssetListRefresh(queryClient: QueryClient) {
  let running = false;
  let again = false;
  const refreshGrid = async () => {
    if (running) {
      again = true;
      return;
    }
    running = true;
    do {
      // A fetch already under way may have read from before this event.
      again = queryClient.isFetching({ queryKey: GRID_QUERY_KEY }) > 0;
      await queryClient.invalidateQueries({ queryKey: GRID_QUERY_KEY }, { cancelRefetch: false });
    } while (again);
    running = false;
  };
  return () => {
    void queryClient.invalidateQueries({ queryKey: ["assets"], predicate: (q) => q.queryKey[1] !== GRID_QUERY_KEY[1] });
    void refreshGrid();
  };
}

// Anything that writes the grid's cached pages must keep the stale flags: a page
// that loses its flag is never requested again, and shownAssets prefers its data.
type GridPage = Awaited<ReturnType<typeof api.listAssets>> & {
  // A refetch reused this page instead of requesting it again.
  stale?: boolean;
};
type GridData = InfiniteData<GridPage>;

// Keyed by the pages array: replace it, never mutate it or a page in place.
const shownCache = new WeakMap<GridPage[], ReturnType<typeof listShown>>();

// shownAssets is the grid's list: every loaded asset once, and for each the
// index of the page holding its place. Assets added or removed between two
// requests shift the offsets, so one can be on two pages. It keeps its first
// place, so rows above don't move, with the data of a copy that isn't stale.
// It is built once per cached pages array: a refetch asks for it per page.
function shownAssets(pages: GridPage[]) {
  let shown = shownCache.get(pages);
  if (!shown) shownCache.set(pages, (shown = listShown(pages)));
  return shown;
}

function listShown(pages: GridPage[]) {
  const fresh = new Map(pages.flatMap((page) => (page.stale ? [] : page.assets.map((a) => [a.id, a] as const))));
  const pageOf = new Map<number, number>();
  const assets = pages.flatMap((page, index) =>
    page.assets.filter((a) => !pageOf.has(a.id) && pageOf.set(a.id, index)).map((a) => fresh.get(a.id) ?? a),
  );
  return { assets, pageOf };
}

// visiblePages returns the indexes of the pages from the first to the last one
// showing any of the given assets. A page between them can show nothing while
// all its assets are on a newer page, and still needs requesting.
function visiblePages(data: GridData, ids: ReadonlySet<number>): number[] {
  const { pageOf } = shownAssets(data.pages);
  let first = Infinity;
  let last = -1;
  for (const id of ids) {
    const index = pageOf.get(id);
    if (index === undefined) continue;
    first = Math.min(first, index);
    last = Math.max(last, index);
  }
  return last < 0 ? [] : Array.from({ length: last - first + 1 }, (_, i) => first + i);
}

// useInfiniteAssets backs the asset grid's infinite scroll. Its key sits
// under ["assets"], so the same invalidations refresh it. The loaded pages
// are kept for a while, so coming back from an asset shows them again.
//
// A refetch requests only the first page and the pages with mounted rows
// (setVisibleAssets), so its cost doesn't grow with the pages loaded. It
// marks the others stale, and each is requested when its rows are mounted,
// up to MAX_STALE_PAGE_REQUESTS until the next refresh or scroll (onScroll).
export function useInfiniteAssets(
  params: import("../../api/types").AssetQueryParams,
  options: { enabled?: boolean } = {}
) {
  const queryClient = useQueryClient();
  const queryKey = [...GRID_QUERY_KEY, params];
  const fetchPage = (offset: number) => api.listAssets({ ...params, limit: ASSET_GRID_PAGE_SIZE, offset });
  const visibleIds = useRef<ReadonlySet<number>>(new Set());
  // Re-runs the effect below.
  const [round, nextRound] = useReducer((n: number) => n + 1, 0);
  const latest = useRef<GridData>(undefined);
  const staleRequests = useRef(0);
  const setVisibleAssets = useCallback((ids: number[]) => {
    visibleIds.current = new Set(ids);
    // Only a stale page needs this hook's caller to render again. New data
    // re-runs the effect by itself.
    const data = latest.current;
    if (data && visiblePages(data, visibleIds.current).some((i) => data.pages[i].stale)) nextRound();
  }, []);

  const onScroll = useCallback(() => {
    const spent = staleRequests.current >= MAX_STALE_PAGE_REQUESTS;
    staleRequests.current = 0;
    // Only a used-up allowance leaves a page waiting.
    if (spent) nextRound();
  }, []);

  const query = useInfiniteQuery({
    queryKey,
    queryFn: async ({ pageParam }): Promise<GridPage> => {
      const data = queryClient.getQueryData<GridData>(queryKey);
      const index = data?.pageParams.indexOf(pageParam) ?? -1;
      // The first page again: a refresh.
      if (index === 0) staleRequests.current = 0;
      if (data && index > 0 && !visiblePages(data, visibleIds.current).includes(index)) {
        return { ...data.pages[index], stale: true };
      }
      return fetchPage(pageParam);
    },
    initialPageParam: 0,
    getNextPageParam: (lastPage, _pages, lastOffset) => {
      const next = lastOffset + lastPage.assets.length;
      return lastPage.assets.length > 0 && next < lastPage.total ? next : undefined;
    },
    enabled: options.enabled ?? true,
    gcTime: 30 * 60_000,
  });

  // Requests a stale page once its rows are mounted, one at a time. A running
  // fetch comes first: it would overwrite the page written here.
  const filling = useRef(false);
  const { data, isFetching } = query;
  useEffect(() => {
    latest.current = data;
    if (!data || isFetching || filling.current) return;
    const index = visiblePages(data, visibleIds.current).find((i) => data.pages[i].stale);
    if (index === undefined || staleRequests.current >= MAX_STALE_PAGE_REQUESTS) return;
    staleRequests.current += 1;
    const before = queryClient.getQueryState(queryKey);
    filling.current = true;
    void fetchPage(data.pageParams[index] as number).then(
      (page) => {
        filling.current = false;
        const state = queryClient.getQueryState<GridData>(queryKey);
        // A refresh since the request, finished, running or still owed,
        // supersedes this answer. The count also moves when a refresh returned
        // the same data.
        if (
          state &&
          state.dataUpdateCount === before?.dataUpdateCount &&
          state.fetchStatus === "idle" &&
          (!state.isInvalidated || before.isInvalidated)
        ) {
          // Pages past the total go at once, not one request at a time.
          const end = Math.max(1, Math.ceil(page.total / ASSET_GRID_PAGE_SIZE));
          queryClient.setQueryData<GridData>(queryKey, {
            pages: data.pages.map((p, i) => (i === index ? page : p)).slice(0, end),
            pageParams: data.pageParams.slice(0, end),
          });
        }
        nextRound();
      },
      // The page stays stale, and is requested again on the next change.
      () => {
        filling.current = false;
      },
    );
    // fetchPage and queryKey follow from params, and a new key brings new data.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data, isFetching, round]);

  const assets = useMemo(() => (data ? shownAssets(data.pages).assets : []), [data]);

  // The query stays its own object, so only the fields a caller reads re-render it.
  return { query, assets, setVisibleAssets, onScroll };
}

// useAssetGroups is the grid's section summary. Its key sits under the grid's,
// so it refreshes with the list and a live update doesn't cancel it.
export function useAssetGroups(params: AssetGroupsParams | undefined) {
  return useQuery({
    queryKey: [...GRID_QUERY_KEY, "groups", params],
    queryFn: async () => withVirtualOffsets(await api.listAssetGroups(params!)),
    enabled: params !== undefined,
    gcTime: 30 * 60_000,
  });
}

// withVirtualOffsets numbers person groups one after another. They overlap
// (an asset with several people is in several), so the server sends no
// offset; the grid still needs a position for every tile, and a section is
// loaded by personId, not by this offset.
export function withVirtualOffsets(response: AssetGroupsResponse): AssetGroupsResponse {
  let next = 0;
  const groups: AssetGroup[] = response.groups.map((g) => {
    if (g.offset !== undefined) return g;
    const group = { ...g, offset: next };
    next += g.count;
    return group;
  });
  return { ...response, groups };
}

// Positions first to last of one section, which holds the positions from
// `start` up to `end`.
export interface SectionRange {
  start: number;
  end: number;
  first: number;
  last: number;
}

// useSectionAssets loads the sectioned grid's assets in chunks, by position in
// the grouped list. A section's chunks start at its own offset; a chunk that
// starts before a section is reused only when it holds all of it, so one
// request fills several small sections. Only the chunks holding
// wanted positions are refetched after a change; the others are marked stale
// by the invalidation and requested when they are wanted again.
//
// Person sections (`personGroups`) are numbered one after another and each is
// loaded with personId, so a chunk never spans two sections, and an asset in
// several sections sits at several positions. Their layout is part of the
// key: a section that grew or moved is read again.
export function useSectionAssets(params: import("../../api/types").AssetListParams | undefined, personGroups?: AssetGroup[]) {
  const queryClient = useQueryClient();
  const isolated = personGroups !== undefined;
  const layout = personGroups?.map((g) => `${g.key}:${g.count}`).join("|") ?? "";
  const prefix = [...GRID_QUERY_KEY, "section-page", params, layout];
  const paramsKey = JSON.stringify(params ?? null) + layout;
  // Chunks still cached from before, so coming back from an asset shows them.
  const cachedOffsets = () =>
    params === undefined
      ? []
      : queryClient
          .getQueryCache()
          .findAll({ queryKey: prefix })
          .filter((q) => q.state.data !== undefined)
          .map((q) => q.queryKey[prefix.length] as number);
  const [chunks, setChunks] = useState(() => ({ paramsKey, known: cachedOffsets(), wanted: [] as number[] }));
  if (chunks.paramsKey !== paramsKey) setChunks({ paramsKey, known: cachedOffsets(), wanted: [] });

  const want = useCallback((ranges: SectionRange[]) => {
    setChunks((prev) => {
      const known = new Set(prev.known);
      const wanted = new Set<number>();
      for (const { start, end, first, last } of ranges) {
        for (let position = first; position <= last; ) {
          let offset: number | undefined;
          for (const o of known) {
            const reusable = o >= start || (!isolated && end <= o + ASSET_GRID_PAGE_SIZE);
            if (reusable && o <= position && position < o + ASSET_GRID_PAGE_SIZE && o >= (offset ?? o)) offset = o;
          }
          offset ??= position - ((position - start) % ASSET_GRID_PAGE_SIZE);
          known.add(offset);
          wanted.add(offset);
          position = offset + ASSET_GRID_PAGE_SIZE;
        }
      }
      const next = [...wanted];
      return known.size === prev.known.length && next.join() === prev.wanted.join()
        ? prev
        : { ...prev, known: [...known], wanted: next };
    });
    // A new identity for new params makes the grid say what it wants again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [paramsKey]);

  const wanted = new Set(chunks.wanted);
  const results = useQueries({
    queries: chunks.known.map((offset) => ({
      queryKey: [...prefix, offset],
      queryFn: () => (personGroups ? listPersonChunk(params!, personGroups, offset) : api.listAssets({ ...params, limit: ASSET_GRID_PAGE_SIZE, offset })),
      enabled: params !== undefined && wanted.has(offset),
      gcTime: 30 * 60_000,
    })),
  });

  // Changes when any chunk's data does.
  const version = `${paramsKey}|${results.map((r, i) => `${chunks.known[i]}:${r.dataUpdatedAt}`).join()}`;
  const { assets, total } = useMemo(() => {
    const assets = new Map<number, Asset>();
    const positions = new Map<number, number>();
    let total: number | undefined;
    // The newest answer wins, both for a position and for an asset that a
    // change moved between two requests.
    const answers = results
      .map((r, i) => ({ offset: chunks.known[i], data: r.data, at: r.dataUpdatedAt }))
      .sort((a, b) => a.at - b.at);
    for (const { offset, data } of answers) {
      if (!data) continue;
      total = data.total;
      data.assets.forEach((a, i) => {
        if (isolated) {
          assets.set(offset + i, a);
          return;
        }
        const before = positions.get(a.id);
        if (before !== undefined) assets.delete(before);
        const replaced = assets.get(offset + i);
        if (replaced) positions.delete(replaced.id);
        assets.set(offset + i, a);
        positions.set(a.id, offset + i);
      });
    }
    return { assets, total };
    // results is a new array each render; version names what it holds.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [version]);

  const failed = results.some((r, i) => r.isError && wanted.has(chunks.known[i]));
  const retry = () => {
    results.forEach((r, i) => {
      if (r.isError && wanted.has(chunks.known[i])) void r.refetch();
    });
  };
  return { assets, total, want, failed, retry };
}

// The list's largest page (internal/httpapi ListAssetsInput.Limit).
const MAX_LIST_LIMIT = 500;

// listPersonChunk reads the chunk at a position of the numbered person
// sections, from the section holding it and no further than its end.
function listPersonChunk(params: import("../../api/types").AssetListParams, groups: AssetGroup[], position: number) {
  const group = groups.find((g) => position >= g.offset && position < g.offset + g.count);
  if (!group) return Promise.resolve({ assets: [] as Asset[], total: 0 });
  return api.listAssets({
    ...params,
    personId: group.key,
    limit: Math.min(ASSET_GRID_PAGE_SIZE, group.offset + group.count - position),
    offset: position - group.offset,
  });
}

// fetchSectionAssets reads every asset of one section from the grouped list.
// The groups are read before and after: if the section moved or grew in
// between, its positions held other assets, and it is read again.
export async function fetchSectionAssets(
  params: import("../../api/types").AssetListParams,
  groupsParams: AssetGroupsParams,
  key: string,
): Promise<Asset[]> {
  const find = async () => (await api.listAssetGroups(groupsParams)).groups.find((g) => g.key === key);
  let group = await find();
  for (let attempt = 0; attempt < 3 && group; attempt++) {
    const assets: Asset[] = [];
    for (let done = 0; done < group.count; done += MAX_LIST_LIMIT) {
      const limit = Math.min(MAX_LIST_LIMIT, group.count - done);
      // A person section is read by personId, from its own start.
      const page =
        groupsParams.groupBy === "person"
          ? { ...params, personId: key, limit, offset: done }
          : { ...params, limit, offset: group.offset + done };
      assets.push(...(await api.listAssets(page)).assets);
    }
    const after = await find();
    if (after && after.offset === group.offset && after.count === group.count) return assets;
    group = after;
  }
  if (group) throw new Error("The list kept changing while the section was read.");
  return [];
}

export function useAssetFacets(filters?: AssetQueryParams) {
  const query = filters ? assetFilterQuery(filters).toString() : "";
  return useQuery({
    queryKey: ["asset-facets", query],
    queryFn: () => api.getAssetFacets(filters),
  });
}
