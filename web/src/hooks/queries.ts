import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import {
  keepPreviousData,
  type InfiniteData,
  type QueryClient,
  useInfiniteQuery,
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { ApiError, api } from "../api/client";
import type { Asset, AssetGroup, AssetGroupsParams, AssetGroupsResponse } from "../api/types";

// The query key namespaces backing a single asset's detail page (useAsset,
// useAssetGraph, useAssetLineage) -- "asset" (singular) is a DIFFERENT
// namespace from "assets" (plural, the list), so invalidating "assets" does
// NOT also cover these. Shared between invalidateEdgeReviewQueries below
// (the mutation-triggered path) and useEventStream's SSE-nudge path so the
// two invalidation lists can't drift apart the way they did before #153.
export const ASSET_DETAIL_QUERY_KEYS = ["asset", "asset-lineage", "asset-graph", "asset-similar", "asset-tags", "asset-annotations", "asset-fields", "asset-location", "asset-location-suggestion", "asset-people", "asset-processing-failures", "asset-enrichment", "asset-frames"] as const;

export function useMe() {
  return useQuery({ queryKey: ["me"], queryFn: api.me });
}

// useUsers backs the asset list's "uploaded by" column lookup, the
// pairing UI's "Owned by" selector, and the Users administration page.
// /api/v1/users is admin-only and returns 503 in deployments without
// attribution wired; the SPA tolerates that as "empty cache".
export function useUsers(
  params: import("../api/types").ListUsersParams = {},
  options: { enabled?: boolean; keepPreviousData?: boolean } = {}
) {
  return useQuery({
    queryKey: ["users", params],
    queryFn: () => api.listUsers(params),
    // A search/paging caller keeps showing the last result while the next
    // one loads instead of flashing the loading state on every keystroke.
    placeholderData: options.keepPreviousData ? keepPreviousData : undefined,
    // Non-admins get 403 from this admin-only endpoint, and every 401/403
    // makes Layout re-check /api/v1/me -- callers that can't know the user
    // is an admin must gate on useMe().isAdmin.
    enabled: options.enabled ?? true,
    retry: (failureCount, error) => {
      // 503 = feature disabled, 401/403 = not allowed: retrying can't help
      // and only repeats the console noise / auth-error banner.
      if (error instanceof ApiError && [401, 403, 503].includes(error.status)) return false;
      return failureCount < 2;
    },
  });
}

export function useCreateUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../api/types").CreateUserInput) => api.createUser(input),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useAdminResetPassword() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.adminResetPassword(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useDisableUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.disableUser(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useEnableUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.enableUser(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useUpdateUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ userId, input }: { userId: number; input: import("../api/types").UpdateUserInput }) =>
      api.updateUser(userId, input),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useRevokeUserSessions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (userId: number) => api.revokeUserSessions(userId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

// useMfaDisable removes the caller's own TOTP factor (password + current
// code). /me carries mfaEnabled, so it is re-fetched on success.
export function useMfaDisable() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: api.mfaDisable,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

// usePats lists the caller's personal access tokens, revoked ones
// included. Every signed-in user has their own list.
export function usePats() {
  return useQuery({
    queryKey: ["pats"],
    queryFn: () => api.listPats({ limit: 200 }),
    retry: (failureCount, error) => {
      if (error instanceof ApiError && [401, 403, 404].includes(error.status)) return false;
      return failureCount < 2;
    },
  });
}

export function useCreatePat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: api.createPat,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["pats"] });
    },
  });
}

export function useRevokePat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.revokePat(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["pats"] });
    },
  });
}

export function useAudit(params: import("../api/types").AuditQueryParams = {}) {
  return useQuery({
    queryKey: ["audit", params],
    queryFn: () => api.listAudit(params),
  });
}

export function useAssetTrack(assetId: number | null) {
  return useQuery({
    queryKey: ["asset-track", assetId],
    queryFn: () => api.getAssetTrack(assetId!),
    enabled: assetId !== null,
  });
}

export function useConfig() {
  return useQuery({ queryKey: ["config"], queryFn: api.config });
}

export function usePathRewrites() {
  return useQuery({ queryKey: ["path-rewrites"], queryFn: api.listPathRewrites });
}

export function useStorageLocations() {
  return useQuery({ queryKey: ["storage-locations"], queryFn: api.listStorageLocations });
}

export function useSettings(options: { enabled?: boolean } = {}) {
  return useQuery({ queryKey: ["settings"], queryFn: api.getSettings, enabled: options.enabled ?? true });
}

// A settings write can change almost anything a request handler reads
// (internal/httpapi's Server.cfg() resolves live), so a successful PUT
// invalidates every query whose data could depend on it -- mirroring
// invalidateEdgeReviewQueries's "the write's blast radius, not just the
// resource that was written" shape below.
export function invalidateSettingsQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: ["settings"] });
  void queryClient.invalidateQueries({ queryKey: ["config"] });
  void queryClient.invalidateQueries({ queryKey: ["path-rewrites"] });
  void queryClient.invalidateQueries({ queryKey: ["storage-locations"] });
  void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
}

export function usePutSettings() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../api/types").PutSettingsRequest) => api.putSettings(input),
    onSuccess: (_data, input) => {
      invalidateSettingsQueries(queryClient);
      // The model list is read from the saved endpoint, key and on/off
      // switch, so a save or revert of any of them makes it stale.
      const keys = [...Object.keys(input.set ?? {}), ...(input.unset ?? [])];
      if (keys.some((k) => LLM_ENDPOINT_KEYS.includes(k))) {
        void queryClient.invalidateQueries({ queryKey: LLM_MODELS_QUERY_KEY });
      }
    },
  });
}

export const LLM_MODELS_QUERY_KEY = ["llm-models"] as const;
const LLM_ENDPOINT_KEYS = ["llm.baseUrl", "llm.apiKey", "llm.enabled"];

export function useSetCaptureClockOffset(assetId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../api/types").CaptureClockReference) => api.setCaptureClockOffset(assetId, input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["settings"] });
      void queryClient.invalidateQueries({ queryKey: ["audit-entries"] });
    },
  });
}

// useSetCaptureTime and useResetCaptureTime set or undo one asset's capture
// time by hand. The server may also move the file to the folder of the new
// time, so the lists, the detail panels and the graph all re-fetch.
export function useSetCaptureTime(assetId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (capturedAt: string) => api.setCaptureTime(assetId, capturedAt),
    onSuccess: () => invalidateAssetLifecycleQueries(queryClient, assetId),
  });
}

export function useResetCaptureTime(assetId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.resetCaptureTime(assetId),
    onSuccess: () => invalidateAssetLifecycleQueries(queryClient, assetId),
  });
}

// useRestartServer backs both the Settings page's "Restart server" card and
// the Storage Health page's conditional "Restart to apply" button -- same
// mutation, same POST /api/v1/restart. The server is briefly unreachable
// immediately after this resolves (see internal/httpapi/restart.go's
// restartGraceDelay and cmd/branchdam's re-exec), so onSuccess deliberately
// just invalidates the same broad set usePutSettings does rather than
// polling: useStorageHealth's existing 10s refetchInterval and the default
// retry/refetch-on-focus behavior are what actually bring the pages back
// once the process is listening again.
export function useRestartServer() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.postRestart(),
    onSuccess: () => invalidateSettingsQueries(queryClient),
  });
}

export function useAssets(
  params: import("../api/types").AssetQueryParams = {},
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
export function useAssetStack(id: number, params: import("../api/types").AssetQueryParams) {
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
  params: import("../api/types").AssetQueryParams,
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
export function useSectionAssets(params: import("../api/types").AssetListParams | undefined, personGroups?: AssetGroup[]) {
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
function listPersonChunk(params: import("../api/types").AssetListParams, groups: AssetGroup[], position: number) {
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
  params: import("../api/types").AssetListParams,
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

export function useAssetFacets() {
  return useQuery({
    queryKey: ["asset-facets"],
    queryFn: api.getAssetFacets,
  });
}

export function useAsset(id: number | undefined) {
  return useQuery({
    queryKey: ["asset", id],
    queryFn: () => api.getAsset(id as number),
    enabled: id !== undefined,
  });
}

export const FRAME_PAGE_SIZE = 60;

// useAssetFrames pages through a timelapse or panorama set's frames.
export function useAssetFrames(id: number) {
  return useInfiniteQuery({
    queryKey: ["asset-frames", id],
    queryFn: ({ pageParam }) => api.listAssetFrames(id, { limit: FRAME_PAGE_SIZE, offset: pageParam }),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((n, p) => n + p.frames.length, 0);
      return last.frames.length > 0 && loaded < last.total ? loaded : undefined;
    },
  });
}

export function useSimilarAssets(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-similar", id],
    queryFn: () => api.getSimilarAssets(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetTags(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-tags", id],
    queryFn: () => api.listAssetTags(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetAnnotations(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-annotations", id],
    queryFn: () => api.listAssetAnnotations(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetFields(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-fields", id],
    queryFn: () => api.getAssetFields(id as number),
    enabled: id !== undefined,
  });
}

// useSetAssetField sets (or, with "", clears) the user's value of a field.
// The rating and label filters and search read the effective value, so the
// asset list is refreshed too.
export function useSetAssetField(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ field, value }: { field: import("../api/types").AssetFieldName; value: string }) =>
      api.putAssetField(id, field, value),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-fields", id] });
      queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

// patchListedAsset rewrites one asset's row in every cached asset list page.
function patchListedAsset(queryClient: QueryClient, id: number, patch: (a: Asset) => Partial<Asset>) {
  queryClient.setQueriesData<{ assets?: Asset[] }>({ queryKey: ["assets"] }, (old) =>
    old?.assets ? { ...old, assets: old.assets.map((a) => (a.id === id ? { ...a, ...patch(a) } : a)) } : old,
  );
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

// useSetListedAssetField is the asset list's in-row rating and label write:
// the row changes at once and goes back if the server refuses.
export function useSetListedAssetField(asset: Asset, onError: (message: string) => void) {
  const queryClient = useQueryClient();
  const { id, fileName } = asset;
  return useMutation({
    mutationFn: ({ field, value }: { field: "rating" | "label"; value: string }) => api.putAssetField(id, field, value),
    onMutate: async ({ field, value }) => {
      await queryClient.cancelQueries({ queryKey: ["assets"] });
      const previous = asset[field];
      patchListedAsset(queryClient, id, () => ({ [field]: value || undefined }));
      return { previous };
    },
    // Clearing a value can bring a lower source's back; only the answer
    // says which.
    onSuccess: (result, { field }) => patchListedAsset(queryClient, id, () => ({ [field]: result.effective?.value })),
    onError: (error, { field }, context) => {
      if (context) patchListedAsset(queryClient, id, () => ({ [field]: context.previous }));
      onError(`Could not set the ${field} of ${fileName}: ${errorText(error)}`);
    },
    onSettled: () => {
      for (const queryKey of [["assets"], ["asset", id], ["asset-fields", id]]) {
        void queryClient.invalidateQueries({ queryKey });
      }
    },
  });
}

// useListedAssetTags is the same for adding and removing a row's tags.
export function useListedAssetTags(asset: Asset, onError: (message: string) => void) {
  const queryClient = useQueryClient();
  const { id, fileName } = asset;
  const setTags = (change: (tags: string[]) => string[]) =>
    patchListedAsset(queryClient, id, (a) => ({ tags: change(a.tags ?? []) }));
  const without = (tag: string) => (tags: string[]) => tags.filter((t) => t !== tag);
  const including = (tag: string) => (tags: string[]) => (tags.includes(tag) ? tags : [...tags, tag].sort());
  const refresh = () => {
    for (const queryKey of [["assets"], ["asset", id], ["asset-tags", id], ["tags"]]) {
      void queryClient.invalidateQueries({ queryKey });
    }
  };
  const add = useMutation({
    mutationFn: (tag: string) => api.addAssetTag(id, tag),
    onMutate: async (tag) => {
      await queryClient.cancelQueries({ queryKey: ["assets"] });
      const had = asset.tags?.includes(tag) ?? false;
      setTags(including(tag));
      return { had };
    },
    // The server normalises the name.
    onSuccess: (saved, tag) => setTags((tags) => including(saved.tag)(without(tag)(tags))),
    onError: (error, tag, context) => {
      if (context && !context.had) setTags(without(tag));
      onError(`Could not add the tag to ${fileName}: ${errorText(error)}`);
    },
    onSettled: refresh,
  });
  const remove = useMutation({
    mutationFn: (tag: string) => api.deleteAssetTag(id, tag),
    onMutate: async (tag) => {
      await queryClient.cancelQueries({ queryKey: ["assets"] });
      setTags(without(tag));
    },
    onError: (error, tag) => {
      setTags(including(tag));
      onError(`Could not remove the tag from ${fileName}: ${errorText(error)}`);
    },
    onSettled: refresh,
  });
  return { add, remove };
}

export function useSetAssetDescription(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (text: string) => api.putAssetDescription(id, text),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-annotations", id] });
      queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useAddAssetTag(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (tag: string) => api.addAssetTag(id, tag),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-tags", id] });
      queryClient.invalidateQueries({ queryKey: ["tags"] });
    },
  });
}

export function useDeleteAssetTag(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (tag: string) => api.deleteAssetTag(id, tag),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["asset-tags", id] });
      queryClient.invalidateQueries({ queryKey: ["tags"] });
    },
  });
}

export function useTagCounts() {
  return useQuery({
    queryKey: ["tags"],
    queryFn: api.listTags,
  });
}

export function useRevertAssistantTags() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.revertAssistantTags({ source: "assistant" }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["tags"] });
      queryClient.invalidateQueries({ queryKey: ["asset-tags"] });
      queryClient.invalidateQueries({ queryKey: ["asset-annotations"] });
    },
  });
}

export function useAssetGraph(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-graph", id],
    queryFn: () => api.getAssetGraph(id as number),
    enabled: id !== undefined,
  });
}

export function useAssetLineage(id: number | string | undefined, depth = 2) {
  return useQuery({
    queryKey: ["asset-lineage", id, depth],
    queryFn: () => api.getAssetLineage(id as number | string, depth),
    enabled: id !== undefined && id !== "",
  });
}

export function useAssetSyncStatus(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-sync-status", id],
    queryFn: () => api.getAssetSyncStatus(id as number),
    enabled: id !== undefined,
    // Poll so the status stays fresh while the sync worker progresses
    // (useEventStream only nudges on SSE events, not on worker drain ticks).
    refetchInterval: 15_000,
  });
}

export function useRetrySync() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.retrySync(id),
    onSuccess: (_data, id) => {
      void queryClient.invalidateQueries({ queryKey: ["asset-sync-status", id] });
    },
  });
}

export function useAssetMetadata(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-metadata", id],
    queryFn: () => api.getAssetMetadata(id as number),
    enabled: id !== undefined && !Number.isNaN(id),
  });
}

// A lifecycle change (trash/restore/delete) also changes the asset's
// neighbours' lineage and graph, the unlinked badge, the list facets and
// per-location health, none of which live under the "assets"/"asset" keys.
function invalidateAssetLifecycleQueries(queryClient: QueryClient, id: number) {
  void queryClient.invalidateQueries({ queryKey: ["assets"] });
  void queryClient.invalidateQueries({ queryKey: ["asset", id] });
  void queryClient.invalidateQueries({ queryKey: ["asset-metadata", id] });
  void queryClient.invalidateQueries({ queryKey: ["asset-lineage"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-graph"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-frames"] });
  void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-facets"] });
  void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
}

export function useDeleteAsset() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deleteAsset(id),
    onSuccess: (_data, id) => {
      invalidateAssetLifecycleQueries(queryClient, id);
    },
  });
}

export function useTrashAsset() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, keepExports, removeFromDevices }: { id: number; keepExports: boolean; removeFromDevices?: boolean }) =>
      api.trashAsset(id, removeFromDevices === undefined ? { keepExports } : { keepExports, removeFromDevices }),
    onSuccess: (_data, vars) => {
      invalidateAssetLifecycleQueries(queryClient, vars.id);
    },
  });
}

// usePurgeTrash permanently deletes trashed assets (by id, or all the
// caller may delete). The server answers in bounded batches; this follows
// hasMore/nextAfterId until done and returns the merged result: what was
// purged and what was skipped and why (a skip is not an error).
// The most assetIds one purge request takes (internal/httpapi maxPurgeIDs).
const MAX_PURGE_IDS = 1000;

export function usePurgeTrash() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: import("../api/types").PurgeTrashRequest) => {
      const merged: import("../api/types").PurgeTrashResponse = { purged: [], skipped: [], hasMore: false, nextAfterId: 0 };
      // Selecting whole sections can pass the request limit.
      const batches = [];
      for (let i = 0; i < (body.assetIds?.length ?? 0); i += MAX_PURGE_IDS) {
        batches.push({ ...body, assetIds: body.assetIds!.slice(i, i + MAX_PURGE_IDS) });
      }
      for (const batch of batches.length ? batches : [body]) {
        let afterId = batch.afterId ?? 0;
        for (;;) {
          const res = await api.purgeTrash({ ...batch, afterId });
          merged.purged.push(...res.purged);
          merged.skipped.push(...res.skipped);
          merged.nextAfterId = res.nextAfterId;
          merged.hasMore = res.hasMore;
          // Stop on no progress too, so a misbehaving server can't loop us
          // (hasMore then stays true: the purge did not finish).
          if (!res.hasMore) break;
          if (res.nextAfterId <= afterId) return merged;
          afterId = res.nextAfterId;
        }
      }
      return merged;
    },
    onSettled: (data) => {
      // Also after a failure part-way: earlier batches did delete.
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
      void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
      for (const id of data?.purged ?? []) invalidateAssetLifecycleQueries(queryClient, id);
    },
  });
}

export function useRestoreAsset() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.restoreAsset(id),
    onSuccess: (_data, id) => {
      invalidateAssetLifecycleQueries(queryClient, id);
    },
  });
}

export function useAuditEntries(params: import("../api/types").AuditQueryParams = {}, enabled: boolean = true) {
  return useQuery({
    queryKey: ["audit-entries", params],
    queryFn: () => api.listAudit(params),
    enabled,
    // Keep the current page on screen while a filter or page change
    // loads, instead of flashing the loading state.
    placeholderData: keepPreviousData,
  });
}

// usePreviewInheritMetadata is the ?dryRun=1 half of inherit-metadata: it
// runs the server's eligibility checks and tag planning and returns what
// would be written, without touching the file -- so nothing to invalidate.
export function usePreviewInheritMetadata() {
  return useMutation({
    mutationFn: (id: number) => api.inheritMetadata(id, { dryRun: true }),
  });
}

export function useInheritMetadata() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.inheritMetadata(id),
    onSuccess: (_data, id) => {
      // The endpoint rewrites the file in place and refreshes size/hash/
      // indexing_status on the node (see internal/httpapi's
      // refreshNodeAfterInPlaceWrite) -- re-fetch the asset so the Metadata
      // panel reflects the new file state, not the pre-write one.
      void queryClient.invalidateQueries({ queryKey: ["asset", id] });
      void queryClient.invalidateQueries({ queryKey: ["asset-metadata", id] });
    },
  });
}

export function useUnlinkedCount() {
  return useQuery({
    queryKey: ["unlinked-count"],
    queryFn: async () => {
      const res = await api.listAssets({ unlinkedOnly: true, limit: 1 });
      return res.total;
    },
  });
}

export function useAuditQueue(params: import("../api/types").AuditQueueParams = {}) {
  return useQuery({
    queryKey: ["audit-queue", params],
    queryFn: () => api.listAuditQueue(params),
    // Keep the current page on screen while a filter/page change loads,
    // instead of unmounting the whole queue into a "Loading..." state.
    placeholderData: keepPreviousData,
  });
}

// invalidateEdgeReviewQueries is shared by useConfirmEdge/useRejectEdge/
// useCreateEdge: any write that changes an edge's review_state also
// recomputes the target node's graph_status server-side (see
// internal/httpapi/routes.go's recomputeGraphStatus), so every query whose
// data depends on graph_status must be invalidated alongside the audit
// queue -- not just the queue itself, which is what confirm/reject were
// missing before this fix (they matched neither each other nor
// useCreateEdge, which already invalidated all of these).
function invalidateEdgeReviewQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: ["audit-queue"] });
  void queryClient.invalidateQueries({ queryKey: ["assets"] });
  // AssetDetailPage renders graphStatus directly from these queries, so
  // omitting them left a mounted detail page stale for the query's full
  // staleTime (main.tsx) after confirming/rejecting/creating an edge.
  for (const key of ASSET_DETAIL_QUERY_KEYS) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
  void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
}

// useInvalidateEdgeReviewQueries lets a batch caller (the audit queue's
// bulk confirm/reject) run N edge writes and refresh once at the end,
// instead of paying the full invalidation fan-out after every edge.
export function useInvalidateEdgeReviewQueries() {
  const queryClient = useQueryClient();
  return () => invalidateEdgeReviewQueries(queryClient);
}

export function useConfirmEdge() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.confirmEdge(id),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

export function useRejectEdge() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.rejectEdge(id),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

// useResetEdgeReview undoes a human confirm/reject's review state (the
// edge returns to NEEDS_REVIEW, so it rejoins the queue and its target's
// graph_status is recomputed). Admin-only. It does not rewrite files:
// metadata a confirm copied into the child (auto-inherit) stays.
export function useResetEdgeReview() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.resetEdgeReview(id),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

export function useCreateEdge() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof api.createEdge>[0]) => api.createEdge(input),
    onSuccess: () => invalidateEdgeReviewQueries(queryClient),
  });
}

// Location suggestions: GPS-less clips the backend located by matching
// their capture time against clips shot alongside that carry a location.
// A person confirms or rejects each proposal in the audit queue's
// "Locations" tab.
export function useLocationSuggestions(
  params: import("../api/types").LocationSuggestionListParams = {}
) {
  return useQuery({
    queryKey: ["location-suggestions", params] as const,
    queryFn: () => api.listLocationSuggestions(params),
    // Keep the current page on screen while paging within the same filter.
    placeholderData: (previous, query) => query?.queryKey[1].state === params.state ? previous : undefined,
  });
}

// invalidateLocationSuggestionQueries is shared by the confirm, reject and
// bulk mutations: a confirmed suggestion writes a location onto the
// GPS-less node, so the asset list, the asset's own location and the
// location facets all change alongside the suggestion queue.
function invalidateLocationSuggestionQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: ["location-suggestions"] });
  void queryClient.invalidateQueries({ queryKey: ["assets"] });
  void queryClient.invalidateQueries({ queryKey: ["locations"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
  void queryClient.invalidateQueries({ queryKey: ["asset-location-suggestion"] });
  // A decided proposal leaves the audit queue's Locations tab.
  void queryClient.invalidateQueries({ queryKey: ["audit-queue"] });
}

export function useConfirmLocationSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, moved }: { id: number; moved?: import("../api/types").LocationSuggestionConfirmRequest }) =>
      (moved ? api.confirmLocationSuggestion(id, moved) : api.confirmLocationSuggestion(id)),
    onSuccess: () => invalidateLocationSuggestionQueries(queryClient),
  });
}

export function useRejectLocationSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.rejectLocationSuggestion(id),
    onSuccess: () => invalidateLocationSuggestionQueries(queryClient),
  });
}

export function useBulkLocationSuggestions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../api/types").LocationSuggestionBulkRequest) =>
      api.bulkLocationSuggestions(body),
    onSuccess: () => invalidateLocationSuggestionQueries(queryClient),
  });
}

export function useStartScan() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof api.startScan>[0]) => api.startScan(input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["progress"] });
      // A started scan is a new row on the Ingest Jobs page.
      void queryClient.invalidateQueries({ queryKey: ["jobs"] });
    },
  });
}

// A folder drop uploads hundreds of files back to back; refreshing the list,
// badge and health after EACH one refetches them N times. Coalesce into one
// trailing refresh once the burst goes quiet.
const UPLOAD_REFRESH_DELAY_MS = 750;
let uploadRefreshTimer: ReturnType<typeof setTimeout> | null = null;
function scheduleUploadRefresh(queryClient: QueryClient) {
  if (uploadRefreshTimer) clearTimeout(uploadRefreshTimer);
  uploadRefreshTimer = setTimeout(() => {
    uploadRefreshTimer = null;
    void queryClient.invalidateQueries({ queryKey: ["assets"] });
    void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
    void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
  }, UPLOAD_REFRESH_DELAY_MS);
}

export function useUploadFile() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      file,
      options,
      onProgress,
      signal,
    }: {
      file: File;
      options?: import("../api/types").UploadOptions;
      onProgress?: (event: import("../api/types").UploadProgressEvent) => void;
      signal?: AbortSignal;
    }) => api.uploadFile(file, options, onProgress, signal),
    onSuccess: () => scheduleUploadRefresh(queryClient),
  });
}

export function useProgress(limit = 10) {
  return useQuery({
    queryKey: ["progress", limit],
    queryFn: () => api.listProgress(limit),
    // useEventStream (SSE) invalidates this query on every server-side
    // nudge, so polling is just a safety net for the case the connection
    // dropped without the browser noticing yet.
    refetchInterval: 15_000,
  });
}

export function useStorageHealth() {
  return useQuery({
    queryKey: ["storage-health"],
    queryFn: api.getStorageHealth,
    refetchInterval: 10_000,
  });
}

export function useStorageLocationStats(id: number, enabled = true) {
  return useQuery({
    queryKey: ["storage-health", "location-stats", id],
    queryFn: () => api.getStorageLocationStats(id),
    enabled,
  });
}

// usePruneCache backs both the Storage Health page's location-level purge
// control and AssetDetailPage's per-asset [Purge Cache] action -- same
// endpoint, the caller decides dry-run vs. execute and whether to narrow
// via nodeIds. Invalidated on success rather than waiting for the next SSE
// nudge (useEventStream also refreshes "storage-health", but only when the
// server broadcasts one), so a caller that needs the fresh count right away
// doesn't depend on that.
export function usePruneCache() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../api/types").PruneRequest) => api.pruneCache(input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
      void queryClient.invalidateQueries({ queryKey: ["asset"] });
    },
  });
}

// usePutStorageLocation backs LocationGaugeCard's inline edit form. Success
// invalidates storage-health (the page reads it directly) and
// storage-locations (used elsewhere for the manual-scan target picker,
// which enabled:false ought to exclude a location from as soon as it's set).
export function usePutStorageLocation() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: number; input: import("../api/types").PutStorageLocationRequest }) =>
      api.putStorageLocation(id, input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
      void queryClient.invalidateQueries({ queryKey: ["storage-locations"] });
    },
  });
}

export function useDeleteAgentTelemetry() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (agentId: string) => api.deleteAgentTelemetry(agentId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
    },
  });
}

export function useJobs(params: import("../api/types").JobsQueryParams = {}) {
  return useQuery({
    queryKey: ["jobs", params],
    queryFn: () => api.listJobs(params),
    refetchInterval: 15_000,
  });
}

export function useUploads() {
  return useQuery({
    queryKey: ["uploads"],
    queryFn: () => api.listUploads(),
    refetchInterval: 15_000,
  });
}

export function useImports() {
  return useQuery({
    queryKey: ["imports"],
    queryFn: () => api.listImports(),
    refetchInterval: 5_000,
  });
}

export function useCancelJob() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.cancelJob(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["jobs"] });
      void queryClient.invalidateQueries({ queryKey: ["progress"] });
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
    },
  });
}

// Companion pairing hooks. All four mutations invalidate the list query
// on success so the SPA's pairings table stays in sync without manual
// refetch. Detail-view reads aren't auto-invalidated -- those are only
// pulled on a direct /companion/pairings/{id} navigation.

export function usePairings(options: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: ["companion-pairings"],
    queryFn: api.listPairings,
    enabled: options.enabled ?? true,
  });
}

export function usePairing(id: number | undefined) {
  return useQuery({
    queryKey: ["companion-pairing", id],
    queryFn: () => api.getPairing(id as number),
    enabled: id !== undefined,
  });
}

export function useCreatePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: import("../api/types").CreateCompanionPairingRequest) =>
      api.createPairing(input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

export function useRotatePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      input,
    }: {
      id: number;
      input: import("../api/types").RotateCompanionPairingRequest;
    }) => api.rotatePairing(id, input),
    onSuccess: (_data, vars) => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing", vars.id] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
    },
  });
}

export function useRevokePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.revokePairing(id),
    onSuccess: (_data, id) => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing", id] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
    },
  });
}

export function useDeletePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deletePairing(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

// useRenamePairing invalidates the list so the table label updates in
// place. Credentials are fetched imperatively (not via React Query) so
// each open/close of the show-credentials modal does a fresh audited
// reveal -- see CompanionPairingsPage's handleShowCredentials.
export function useRenamePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      input,
    }: {
      id: number;
      input: import("../api/types").RenameCompanionPairingRequest;
    }) => api.renamePairing(id, input),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
    },
  });
}

// useUpdatePairing saves a pairing's device-delete default and refreshes the
// list and the audit tail.
export function useUpdatePairing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      input,
    }: {
      id: number;
      input: import("../api/types").UpdateCompanionPairingRequest;
    }) => api.updatePairing(id, input),
    onSuccess: (_data, vars) => {
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing", vars.id] });
    },
  });
}

export function usePairingAudit(id: number | undefined, params: { limit?: number; offset?: number } = {}) {
  return useQuery({
    queryKey: ["companion-pairing-audit", id, params],
    queryFn: () => api.pairingAudit(id as number, params),
    enabled: id !== undefined,
  });
}

export function useAssetLocation(id: number | undefined) {
  return useQuery({
    queryKey: ["asset-location", id],
    queryFn: () => api.getAssetLocation(id as number),
    enabled: id !== undefined,
  });
}

export function usePutAssetLocation(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ lat, lon }: { lat: number; lon: number }) => api.putAssetLocation(id, lat, lon),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-location", id] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

// The asset's pending location suggestion; pass null to stay idle.
export function useAssetLocationSuggestion(id: number | null) {
  return useQuery({
    queryKey: ["asset-location-suggestion", id],
    queryFn: () => api.getAssetLocationSuggestion(id as number),
    enabled: id !== null,
  });
}

export function useDeleteAssetLocation(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.deleteAssetLocation(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-location", id] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useLocationFacets() {
  return useQuery({
    queryKey: ["locations"],
    queryFn: api.listLocations,
  });
}

// COLLECTION_QUERY_KEYS are the smart-collection queries a collection
// write makes stale. SSE (useEventStream) refreshes the list and counts
// for metadata conflict collections. Other counts refresh on mount,
// window focus and this session's own writes to avoid a count query for
// every card on each ingest broadcast.
const COLLECTION_QUERY_KEYS = ["collections", "collection-count"] as const;

function invalidateCollectionQueries(queryClient: QueryClient) {
  for (const key of COLLECTION_QUERY_KEYS) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
}

export function useCollections({ enabled = true }: { enabled?: boolean } = {}) {
  return useQuery({ queryKey: ["collections"], queryFn: api.listCollections, enabled });
}

// itemsRevision changes when the collection's hand-picked lists do, so a
// write from another session refetches the total along with the list.
export function useCollectionCount(id: number, itemsRevision: string) {
  return useQuery({
    queryKey: ["collection-count", id, itemsRevision],
    queryFn: () => api.getCollectionCount(id),
    retry: false,
  });
}

export function useCreateCollection() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../api/types").CollectionInput) => api.createCollection(body),
    onSuccess: () => invalidateCollectionQueries(queryClient),
  });
}

export function useUpdateCollection() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: import("../api/types").CollectionInput }) => api.updateCollection(id, body),
    onSuccess: () => invalidateCollectionQueries(queryClient),
  });
}

// The collection items endpoint accepts at most 500 ids per request.
const MAX_COLLECTION_ITEM_IDS = 500;

export function useUpdateCollectionItems() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, action, nodeIds }: { id: number; action: "add" | "remove"; nodeIds: number[] }) => {
      let done = 0;
      try {
        while (done < nodeIds.length) {
          const batch = nodeIds.slice(done, done + MAX_COLLECTION_ITEM_IDS);
          await api.updateCollectionItems(id, { [action]: batch });
          done += batch.length;
        }
      } catch (error) {
        if (done === 0) throw error;
        const detail = error instanceof Error ? error.message : String(error);
        throw new Error(`${done} of ${nodeIds.length} assets updated. ${detail}`, { cause: error });
      }
      return done;
    },
    onSettled: () => {
      // Earlier batches may have succeeded even if a later one failed.
      invalidateCollectionQueries(queryClient);
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useDeleteCollection() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deleteCollection(id),
    onSuccess: () => invalidateCollectionQueries(queryClient),
  });
}

export function usePlaces() {
  return useQuery({
    queryKey: ["places"],
    queryFn: api.listPlaces,
  });
}

export function useCreatePlace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../api/types").PlaceInput) => api.createPlace(body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["places"] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useUpdatePlace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: import("../api/types").PlaceInput }) => api.updatePlace(id, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["places"] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

export function useDeletePlace() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deletePlace(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["places"] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-location"] });
      void queryClient.invalidateQueries({ queryKey: ["assets"] });
    },
  });
}

// --- Tag rules (docs/smart-search.md "Tag rules") -------------------------
// "tag-rules" is the rule list; "tag-rule-count" is each saved rule's
// would-match count (its saved preview). "tag-rule-preview" is the editor's
// live preview of unsaved values, and it is in TAG_RULE_QUERY_KEYS too, so
// both a rule write (invalidateTagRuleQueries) and the SSE nudge (a sweep, a
// thumbnail regeneration or another session's edit) refetch every one of
// them, and the preview's thumbnails pick up a regenerated version.
export const TAG_RULE_QUERY_KEYS = ["tag-rules", "tag-rule-count", "tag-rule-suggestions", "tag-rule-preview"] as const;

export function useTagRules() {
  return useQuery({ queryKey: ["tag-rules"], queryFn: api.listTagRules });
}

// useTagRuleCount scores a saved rule (POST /api/v1/tag-rules/{id}/preview).
// updatedAt is in the key so an edit re-scores at once.
export function useTagRuleCount(id: number, updatedAt: number) {
  return useQuery({
    queryKey: ["tag-rule-count", id, updatedAt],
    queryFn: () => api.previewSavedTagRule(id),
    retry: false,
  });
}

// useTagRulePreview scores unsaved editor values. Callers pass debounced
// values, so a burst of keystrokes or slider steps is one request.
export function useTagRulePreview(prompt: string, threshold: number) {
  const trimmed = prompt.trim();
  return useQuery({
    queryKey: ["tag-rule-preview", trimmed, threshold],
    queryFn: () => api.previewTagRule({ prompt: trimmed, threshold }),
    enabled: trimmed !== "",
    retry: false,
    placeholderData: keepPreviousData,
  });
}

function invalidateTagRuleQueries(queryClient: QueryClient) {
  for (const key of [...TAG_RULE_QUERY_KEYS, "tags", "asset-tags"]) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
}

export function useCreateTagRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../api/types").TagRuleInput) => api.createTagRule(body),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}

export function useUpdateTagRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: import("../api/types").TagRuleInput }) => api.updateTagRule(id, body),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}

// useTagRuleSuggestions is GET /api/v1/tag-rules/suggestions (admin only:
// callers pass enabled=false for anyone else). While a job runs it polls,
// besides the SSE re-fetch.
export function useTagRuleSuggestions(enabled: boolean) {
  return useQuery({
    queryKey: ["tag-rule-suggestions"],
    queryFn: api.listTagRuleSuggestions,
    enabled,
    refetchInterval: (query) => (query.state.data?.job?.state === "RUNNING" ? 3000 : false),
  });
}

export function useRunTagRuleSuggestions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.runTagRuleSuggestions(),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["tag-rule-suggestions"] });
      void queryClient.invalidateQueries({ queryKey: ["jobs"] });
    },
  });
}

export function useAcceptTagRuleSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (prompt: string) => api.acceptTagRuleSuggestion(prompt),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}

export function useDeleteTagRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.deleteTagRule(id),
    onSuccess: () => invalidateTagRuleQueries(queryClient),
  });
}

export function usePeople() {
 return useQuery({ queryKey: ["people"], queryFn: api.listPeople });
}
export function useAssetPeople(id: number) {
 return useQuery({ queryKey: ["asset-people", id], queryFn: () => api.getAssetPeople(id), enabled: id > 0 });
}
export function useDeleteAssetPerson(id: number) {
 const queryClient = useQueryClient();
 return useMutation({ mutationFn: (name: string) => api.deleteAssetPerson(id, name), onSuccess: () => {
  for (const key of ["people", "asset-people", "assets"]) void queryClient.invalidateQueries({ queryKey: [key] });
 } });
}

// --- Face recognition (docs/people.md) ------------------------------------
// Every query key a face write (or a background face scan, via the SSE
// nudge in useEventStream) can change. A face write also moves the
// face-derived people tags, so the people chips, the people facet and the
// asset list's person filter refresh with it.
export const FACE_QUERY_KEYS = ["face-status", "face-clusters", "face-cluster", "face-review", "face-name-suggestions", "asset-faces"] as const;

function invalidateFaceQueries(queryClient: QueryClient) {
  for (const key of [...FACE_QUERY_KEYS, "people", "asset-people", "assets"]) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
}

export function useFaceStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["face-status"],
    queryFn: api.getFaceStatus,
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

// The smart search status (docs/smart-search.md): whether it is on, whether
// the engine answers, and how far the index is. The asset list hides its
// "Describe it" mode unless it is enabled and configured.
// The smart search worker does not broadcast on SSE as it indexes, so a
// caller showing index progress (the settings status card) passes a
// refetchInterval; the asset list only needs it once per mount.
export function useSmartSearchStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["smart-search-status"],
    queryFn: api.getSmartSearchStatus,
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useTranscribeStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["transcribe-status"],
    queryFn: () => api.getTranscribeStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

// GET /api/v1/llm/status is admin-only; pass enabled: false for a viewer
// who is not an admin.
export function useLLMStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["llm-status"],
    queryFn: () => api.getLLMStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useTestLLMConnection() {
  return useMutation({ mutationFn: () => api.testLLMConnection() });
}

export function useDeleteTranscriptSummary(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.deleteTranscriptSummary(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-transcript"] });
      void queryClient.invalidateQueries({ queryKey: ["llm-status"] });
    },
  });
}

export function useRegenerateTranscriptSummary(id: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.regenerateTranscriptSummary(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["asset-transcript"] });
      void queryClient.invalidateQueries({ queryKey: ["llm-status"] });
    },
  });
}

export function useAssetTranscript(id: number, enabled: boolean) {
  return useQuery({
    queryKey: ["asset-transcript", id],
    queryFn: async () => {
      try {
        return await api.getAssetTranscript(id);
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return null;
        throw error;
      }
    },
    enabled,
  });
}

export function useOcrStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["ocr-status"],
    queryFn: () => api.getOcrStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useThumbnailStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["thumbnail-status"],
    queryFn: () => api.getThumbnailStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useProcessingHashStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["processing-hash-status"],
    queryFn: () => api.getProcessingHashStatus(),
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useSettingsLUTs() {
  return useQuery({
    queryKey: ["settings", "luts"],
    queryFn: () => api.listSettingsLUTs(),
  });
}

export function useUploadSettingsLUT() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ profile, file, camera = "" }: { profile: string; file: File; camera?: string }) =>
      api.uploadSettingsLUT(profile, file, camera),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["settings", "luts"] });
      void qc.invalidateQueries({ queryKey: ["thumbnail-status"] });
    },
  });
}

export function useDeleteSettingsLUT() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ profile, camera = "" }: { profile: string; camera?: string }) => api.deleteSettingsLUT(profile, camera),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["settings", "luts"] });
      void qc.invalidateQueries({ queryKey: ["thumbnail-status"] });
    },
  });
}

export function useAssetOcr(id: number, enabled: boolean) {
  return useQuery({
    queryKey: ["asset-ocr", id],
    queryFn: async () => {
      try {
        return await api.getAssetOcr(id);
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return null;
        throw error;
      }
    },
    enabled,
  });
}

export function useAssetEnrichment(id: number) {
  return useQuery({
    queryKey: ["asset-enrichment", id],
    queryFn: () => api.getAssetEnrichment(id),
  });
}

export function useFaceClusters(params: import("../api/types").FaceClusterQuery = {}, options: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: ["face-clusters", params],
    queryFn: () => api.listFaceClusters(params),
    enabled: options.enabled ?? true,
  });
}

// usePeopleNavVisible: the People nav entry shows when face recognition is
// on, or when any face data exists (it was switched off after a scan).
// Hidden people count too: the list endpoint returns either hidden or
// visible clusters, so both are asked for, or a library whose only people
// are hidden would lose the only way back to them.
export function usePeopleNavVisible(enabled: boolean): boolean {
  const status = useFaceStatus({ enabled });
  const any = useFaceClusters({ minAppearances: 0, limit: 1 }, { enabled });
  const anyHidden = useFaceClusters({ hidden: true, minAppearances: 0, limit: 1 }, { enabled });
  return (
    status.data?.enabled === true ||
    (any.data?.clusters?.length ?? 0) > 0 ||
    (anyHidden.data?.clusters?.length ?? 0) > 0
  );
}

export function useFaceCluster(id: number, limit = 100, offset = 0) {
  return useQuery({
    queryKey: ["face-cluster", id, { limit, offset }],
    queryFn: () => api.getFaceCluster(id, limit, offset),
    enabled: id > 0,
    placeholderData: keepPreviousData,
  });
}

export function useFaceReview(limit: number, offset: number) {
  return useQuery({
    queryKey: ["face-review", { limit, offset }],
    queryFn: () => api.listFaceReview(limit, offset),
    placeholderData: keepPreviousData,
  });
}

export function useFaceNameSuggestions(limit: number, offset: number) {
  return useQuery({
    queryKey: ["face-name-suggestions", { limit, offset }],
    queryFn: () => api.listFaceNameSuggestions(limit, offset),
    placeholderData: keepPreviousData,
  });
}

export function useAssetFaces(id: number) {
  return useQuery({ queryKey: ["asset-faces", id], queryFn: () => api.getAssetFaces(id), enabled: id > 0 });
}

function useFaceMutation<TVars, TResult>(fn: (vars: TVars) => Promise<TResult>) {
  const queryClient = useQueryClient();
  return useMutation({ mutationFn: fn, onSuccess: () => invalidateFaceQueries(queryClient) });
}

export const useNameFaceCluster = () =>
  useFaceMutation(({ id, name }: { id: number; name: string }) => api.nameFaceCluster(id, name));
export const useMergeFaceCluster = () =>
  useFaceMutation(({ id, into }: { id: number; into: number }) => api.mergeFaceCluster(id, into));
export const useSetFaceClusterHidden = () =>
  useFaceMutation(({ id, hidden }: { id: number; hidden: boolean }) =>
    hidden ? api.hideFaceCluster(id) : api.unhideFaceCluster(id));
export const useForgetFaceCluster = () => useFaceMutation((id: number) => api.forgetFaceCluster(id));
export const useConfirmFace = () => useFaceMutation((id: number) => api.confirmFace(id));
export const useRejectFace = () => useFaceMutation((id: number) => api.rejectFace(id));
export const useMoveFace = () =>
  useFaceMutation(({ id, clusterId }: { id: number; clusterId: number }) => api.moveFace(id, clusterId));
export const useReviewFacesBulk = () =>
  useFaceMutation(({ ids, action }: { ids: number[]; action: "confirm" | "reject" }) => api.reviewFacesBulk(ids, action));
export const useReviewFaceNameSuggestion = () =>
  useFaceMutation(({ id, action }: { id: number; action: "accept" | "dismiss" }) => api.reviewFaceNameSuggestion(id, action));
export const useRescanFaces = () => useFaceMutation(() => api.rescanFaces());
export const useRematchFaces = () => useFaceMutation(() => api.rematchFaces());
export const useWipeFaces = () => useFaceMutation(() => api.wipeFaces());

// useProcessingFailures backs the Processing page. The route is admin-only:
// pass enabled: false for anyone else. Not every worker broadcasts on SSE as
// it works through a retry, so the caller may also poll.
export function useProcessingFailures(
  params: import("../api/types").ProcessingFailuresParams,
  options: { enabled: boolean; refetchInterval?: number },
) {
  return useQuery({
    queryKey: ["processing-failures", params],
    queryFn: () => api.listProcessingFailures(params),
    enabled: options.enabled,
    refetchInterval: options.refetchInterval,
    // Keep the current page on screen while a filter or page change loads.
    placeholderData: keepPreviousData,
  });
}

// useAssetProcessingFailures lists one asset's failed steps. Its own key
// namespace (in ASSET_DETAIL_QUERY_KEYS) so the page-wide key above does not
// share a cache entry with it. Admin-only, like the route.
export function useAssetProcessingFailures(assetId: number, enabled: boolean) {
  return useQuery({
    queryKey: ["asset-processing-failures", assetId],
    // One row per worker at most, so a single page holds them all.
    queryFn: () => api.listProcessingFailures({ assetId }),
    enabled,
    // A worker failing again does not broadcast, so poll while rows are shown.
    refetchInterval: (query) => (query.state.data?.items.length ? 10_000 : false),
  });
}

export function useRetryProcessing() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: import("../api/types").ProcessingRetryInput) => api.retryProcessing(body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["processing-failures"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-processing-failures"] });
    },
  });
}

// useRepathStatus reads the active or last archive re-path run. Admin-only.
// Polls while a run is in progress; SSE also invalidates ["repath-status"].
export function useRepathStatus() {
  return useQuery({
    queryKey: ["repath-status"],
    queryFn: api.getRepathStatus,
    refetchInterval: (query) => (query.state.data?.running ? 1_000 : false),
  });
}
