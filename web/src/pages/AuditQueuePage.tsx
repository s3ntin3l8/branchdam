import { useCallback, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { useSearchParams } from "react-router";
import { api } from "../api/client";
import FaceReviewPanel from "../components/FaceReviewPanel";
import Pagination from "../components/Pagination";
import { useAuditQueue, useMe } from "../hooks/queries";
import { usePageParam } from "../hooks/usePageParam";
import type { AuditQueueParams, EdgeAuditEntry } from "../api/types";
import { PAGE_SIZE } from "./auditQueue/constants";
import { AuditRow, BatchConfirmModal, ManualLinkModal, ReviewSortSelect } from "./auditQueue/edgeReview";
import { edgeSummary } from "./auditQueue/formatters";
import { LocationSuggestionsPanel } from "./auditQueue/locationSuggestions";
import { RecentlyReviewed } from "./auditQueue/recentlyReviewed";
import { sortFromUrl } from "./auditQueue/sort";
import type { RecentDecision, ReviewAction } from "./auditQueue/types";
import { errorMessage } from "../lib/errorMessage";

// "Select all matching" pulls the filtered queue in pages of this size and
// stops at SELECT_ALL_CAP edges, so one click can't queue an unbounded batch.
const SELECT_ALL_PAGE_SIZE = 500;
const SELECT_ALL_CAP = 1000;
// How many recent decisions keep an Undo button -- at least a full
// "select all matching" batch, so every edge of a batch stays undoable.
const RECENT_LIMIT = SELECT_ALL_CAP;

const RELATIONSHIP_TYPES: { value: EdgeAuditEntry["relationshipType"]; label: string }[] = [
  { value: "DERIVED_FROM", label: "Derived From" },
  { value: "FINAL_EXPORT", label: "Final Export" },
  { value: "PROXY_OF", label: "Proxy Of" },
  { value: "PROJECT_SIDECAR", label: "Project Sidecar" },
  { value: "DUPLICATE_OF", label: "Duplicate Of" },
  { value: "FRAME_OF", label: "Frame Of" },
  { value: "CAMERA_PAIR", label: "Camera RAW+JPEG" },
  { value: "USED_IN", label: "Used in" },
];

const MIN_CONFIDENCE_OPTIONS = ["0.5", "0.6", "0.7", "0.8", "0.9"];

// The review queues this page hosts: the edge resolution candidates, the
// location suggestions for GPS-less footage and the faces matched to a
// named person with too little certainty.
type AuditTab = "edges" | "locations" | "faces";

const AUDIT_TABS: { id: AuditTab; label: string }[] = [
  { id: "edges", label: "Edges" },
  { id: "locations", label: "Locations" },
  { id: "faces", label: "Faces" },
];

// The tab a ?tab= value selects; anything unknown (or none) is Edges.
function tabFromUrl(param: string | null): AuditTab {
  return AUDIT_TABS.find((t) => t.id === param)?.id ?? "edges";
}

export default function AuditQueuePage() {
  const [searchParams, setSearchParams] = useSearchParams();

  // Panel switcher: the WAI-ARIA tabs pattern (as on the Ingest page).
  // Only the active panel is mounted, so only the selected tab carries
  // aria-controls (an inactive tab's would point at an id nothing
  // carries) and the inactive panel's query never runs.
  // The selected tab lives in the URL (?tab=faces) so other pages can link
  // straight to it; the default Edges tab keeps the URL bare. The tab is
  // also held in state, seeded from the URL: deriving it from the URL alone
  // makes the React compiler skip this component (it then flags the
  // useCallback calls below as unpreservable memoization).
  // A later change of the param (the sidebar's bare /audit link, back and
  // forward) resyncs the state while rendering, so the panel never shows a
  // tab the URL does not.
  const tabParam = searchParams.get("tab");
  const [activeTab, setActiveTab] = useState<AuditTab>(() => tabFromUrl(tabParam));
  const [syncedParam, setSyncedParam] = useState(tabParam);
  if (tabParam !== syncedParam) {
    setSyncedParam(tabParam);
    setActiveTab(tabFromUrl(tabParam));
  }
  const selectTab = (tab: AuditTab) => {
    setActiveTab(tab);
    const next = new URLSearchParams(searchParams);
    if (tab === "edges") next.delete("tab");
    else next.set("tab", tab);
    // Each tab pages on its own: start the new one from page 1.
    next.delete("page");
    // The sort and the Locations view are not shared between tabs either.
    for (const key of ["sort", "state", "view"]) next.delete(key);
    setSearchParams(next, { replace: true });
  };
  const baseId = useId();
  const tabId = (tab: AuditTab) => `${baseId}-tab-${tab}`;
  const panelId = (tab: AuditTab) => `${baseId}-panel-${tab}`;

  // Arrow keys, Home and End move between tabs and select the one they
  // land on (automatic activation); Tab leaves the tablist for the panel.
  // The focus is moved by id rather than through a ref: reading a ref
  // inside this component makes the React compiler skip the whole
  // component, which then trips its manual-memoization check on the
  // pre-existing useCallback calls below.
  const handleTabKeyDown = (e: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const last = AUDIT_TABS.length - 1;
    let next: number;
    switch (e.key) {
      case "ArrowRight":
        next = index === last ? 0 : index + 1;
        break;
      case "ArrowLeft":
        next = index === 0 ? last : index - 1;
        break;
      case "Home":
        next = 0;
        break;
      case "End":
        next = last;
        break;
      default:
        return;
    }
    e.preventDefault();
    selectTab(AUDIT_TABS[next].id);
    document.getElementById(tabId(AUDIT_TABS[next].id))?.focus();
  };

  // Filters live in the URL and are applied server-side, so they cover the
  // whole queue (and its total), not just the loaded page.
  // Every URL filter is checked against the server's bounds (AuditQueueInput:
  // tier 1-3, resolver <= 128 chars, a known relationshipType, minConfidence
  // in (0, 1]) and dropped if outside them: an out-of-range value would 422
  // and leave the page without a filter bar to clear it.
  const tierParam = searchParams.get("tier") || "";
  const tierFilter = ["1", "2", "3"].includes(tierParam) ? tierParam : "";
  const resolverParam = searchParams.get("resolver") || "";
  const resolverFilter = resolverParam.length <= 128 ? resolverParam : "";
  const relParam = searchParams.get("relationshipType") || "";
  const relFilter: EdgeAuditEntry["relationshipType"] | "" =
    RELATIONSHIP_TYPES.find((r) => r.value === relParam)?.value ?? "";
  const minConfParam = searchParams.get("minConfidence") || "";
  const minConfNum = Number(minConfParam);
  const minConfFilter = minConfParam && minConfNum > 0 && minConfNum <= 1 ? minConfParam : "";
  const reviewSourceParam = searchParams.get("reviewSource") || "";
  const reviewSourceFilter = reviewSourceParam === "assistant" ? "assistant" : "";
  const sortFilter = sortFromUrl(searchParams.get("sort"));
  const hasActiveFilters = Boolean(tierFilter || resolverFilter || relFilter || minConfFilter || reviewSourceFilter);

  // Offset paging by page number (?page=). An old ?trail= / ?beforeId=
  // link (keyset cursors) is no longer a position: it opens page 1 and the
  // param is dropped (see the effect below).
  const [page, setPage] = usePageParam();
  const offset = (page - 1) * PAGE_SIZE;
  const hasLegacyCursor = searchParams.has("trail") || searchParams.has("beforeId");
  useEffect(() => {
    if (!hasLegacyCursor) return;
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.delete("trail");
        next.delete("beforeId");
        next.delete("page");
        return next;
      },
      { replace: true },
    );
  }, [hasLegacyCursor, setSearchParams]);

  const filterParams = useMemo<Omit<AuditQueueParams, "limit" | "beforeId" | "offset">>(
    () => ({
      tier: tierFilter ? Number(tierFilter) : undefined,
      resolver: resolverFilter || undefined,
      relationshipType: relFilter || undefined,
      minConfidence: minConfFilter ? Number(minConfFilter) : undefined,
      reviewSource: reviewSourceFilter || undefined,
      sort: sortFilter === "delta" ? sortFilter : undefined,
    }),
    [tierFilter, resolverFilter, relFilter, minConfFilter, reviewSourceFilter, sortFilter]
  );
  const { data, isLoading, isError, isFetching, isPlaceholderData } = useAuditQueue({ limit: PAGE_SIZE, offset, ...filterParams });
  const [isModalOpen, setIsModalOpen] = useState(false);
  const [batchAction, setBatchAction] = useState<ReviewAction | null>(null);

  const entries = useMemo(() => data?.entries ?? [], [data?.entries]);
  const total = data?.total ?? 0;
  const pageCount = Math.ceil(total / PAGE_SIZE);

  const resolvers = useMemo(() => {
    const fromServer = data?.resolvers ?? Array.from(new Set(entries.map((e) => e.resolver)));
    // Keep a URL-selected resolver selectable even if it has since drained.
    const all = new Set(fromServer);
    if (resolverFilter) all.add(resolverFilter);
    return Array.from(all).sort();
  }, [data?.resolvers, entries, resolverFilter]);

  // Selection spans pages within one filter set (so a batch can cover
  // more than the loaded page) and is cleared when the filters change --
  // a selection made under other filters would no longer be what the
  // batch buttons claim.
  const [selected, setSelected] = useState<Map<number, EdgeAuditEntry>>(() => new Map());
  const filterKey = JSON.stringify(filterParams);
  const [prevFilterKey, setPrevFilterKey] = useState(filterKey);
  if (filterKey !== prevFilterKey) {
    setPrevFilterKey(filterKey);
    setSelected(new Map());
  }
  const selectedEdges = useMemo(() => Array.from(selected.values()), [selected]);
  const pageAllSelected = entries.length > 0 && entries.every((e) => selected.has(e.id));

  const toggleSelected = useCallback((entry: EdgeAuditEntry) => {
    setSelected((prev) => {
      const next = new Map(prev);
      if (next.has(entry.id)) next.delete(entry.id);
      else next.set(entry.id, entry);
      return next;
    });
  }, []);

  const togglePage = () => {
    setSelected((prev) => {
      const next = new Map(prev);
      if (pageAllSelected) entries.forEach((e) => next.delete(e.id));
      else entries.forEach((e) => next.set(e.id, e));
      return next;
    });
  };

  const [selectingAll, setSelectingAll] = useState(false);
  const [selectAllError, setSelectAllError] = useState("");
  const selectAllMatching = async () => {
    setSelectingAll(true);
    setSelectAllError("");
    try {
      const next = new Map<number, EdgeAuditEntry>();
      let cursor = 0;
      while (next.size < SELECT_ALL_CAP) {
        const res = await api.listAuditQueue({
          limit: Math.min(SELECT_ALL_PAGE_SIZE, SELECT_ALL_CAP - next.size),
          beforeId: cursor,
          ...filterParams,
        });
        res.entries.forEach((e) => next.set(e.id, e));
        if (res.entries.length === 0 || next.size >= res.total) break;
        cursor = res.entries[res.entries.length - 1].id;
      }
      setSelected(next);
    } catch (err) {
      setSelectAllError(errorMessage(err));
    } finally {
      setSelectingAll(false);
    }
  };

  // Undo (reset-review) is admin-only; the queue itself is not.
  const { data: me } = useMe();
  const [recent, setRecent] = useState<RecentDecision[]>([]);
  const recordDecisions = useCallback((decisions: RecentDecision[]) => {
    setRecent((prev) => {
      const ids = new Set(decisions.map((d) => d.id));
      return [...decisions, ...prev.filter((d) => !ids.has(d.id))].slice(0, RECENT_LIMIT);
    });
    setSelected((prev) => {
      if (!decisions.some((d) => prev.has(d.id))) return prev;
      const next = new Map(prev);
      decisions.forEach((d) => next.delete(d.id));
      return next;
    });
  }, []);
  const onReviewed = useCallback((d: RecentDecision) => recordDecisions([d]), [recordDecisions]);

  const updateFilters = (updates: Record<string, string>) => {
    const next = new URLSearchParams(searchParams);
    // A filter change starts again from the first page of the new set.
    next.delete("page");
    Object.entries(updates).forEach(([k, v]) => {
      if (v) next.set(k, v);
      else next.delete(k);
    });
    setSearchParams(next);
  };

  // The page scrolls inside the layout's <main overflow-auto>, not the
  // window, so window.scrollTo was a no-op; scroll the page's own top into
  // view instead.
  const topRef = useRef<HTMLDivElement>(null);
  const goToPage = (n: number) => {
    setPage(n);
    topRef.current?.scrollIntoView?.({ block: "start" });
  };
  // Deciding the last items of the last page empties it (or a shared link
  // names a page past the end): step back to the last page that has rows.
  // Only on this tab: the page param belongs to whichever tab is open.
  const pastEnd = activeTab === "edges" && !isFetching && !isLoading && !isError && entries.length === 0 && page > 1;
  useEffect(() => {
    if (pastEnd) setPage(Math.max(1, pageCount), { replace: true });
  }, [pastEnd, pageCount, setPage]);

  if (isLoading) return <div className="p-6 text-neutral-400">Loading…</div>;
  if (isError) return <div className="p-6 text-red-400">Failed to load the audit queue.</div>;

  const firstOnPage = offset + 1;

  return (
    <div ref={topRef} className="p-6 space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">Audit Queue</h1>
          <p className="text-sm text-neutral-400">Review edge resolution candidates or manually link assets.</p>
        </div>
        <button
          type="button"
          onClick={() => setIsModalOpen(true)}
          className="rounded bg-indigo-600 px-4 py-2 text-sm font-medium text-white hover:bg-indigo-500"
        >
          + Manual Link Edge
        </button>
      </div>

      {/* Panel switcher: the WAI-ARIA tabs pattern (as on the Ingest page).
          Only the active panel is mounted, so only the selected tab carries
          aria-controls (an inactive tab's would point at an id nothing
          carries) and the inactive panel's query never runs. */}
      <div role="tablist" aria-label="Audit queue" className="flex border-b border-neutral-800">
        {AUDIT_TABS.map((tab, i) => {
          const selected = activeTab === tab.id;
          return (
            <button
              key={tab.id}
              type="button"
              role="tab"
              id={tabId(tab.id)}
              aria-selected={selected}
              aria-controls={selected ? panelId(tab.id) : undefined}
              tabIndex={selected ? 0 : -1}
              onClick={() => selectTab(tab.id)}
              onKeyDown={(e) => handleTabKeyDown(e, i)}
              className={`border-b-2 px-4 py-2 text-sm font-medium transition-colors ${
                selected
                  ? "border-brand text-neutral-100"
                  : "border-transparent text-neutral-400 hover:border-neutral-700 hover:text-neutral-200"
              }`}
            >
              {tab.label}
            </button>
          );
        })}
      </div>

      <div role="tabpanel" id={panelId(activeTab)} aria-labelledby={tabId(activeTab)} className="space-y-6">
        {activeTab === "edges" ? (
          <>
        {me?.isAdmin && (
          <RecentlyReviewed
            decisions={recent}
            onUndone={(id) => setRecent((prev) => prev.filter((d) => d.id !== id))}
            onDismiss={() => setRecent([])}
          />
        )}

        <div className="flex flex-wrap items-end gap-3 text-xs">
          <ReviewSortSelect
            id="edge-sort"
            value={sortFilter}
            onChange={(sort) => updateFilters({ sort: sort === "confidence" ? "" : sort })}
          />
        </div>

        {(entries.length > 0 || hasActiveFilters) && (
          <div className="space-y-3 rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 text-xs">
            <div className="flex flex-wrap items-end gap-3">
              <div>
                <label htmlFor="tier-filter" className="block text-neutral-400 mb-1">Tier</label>
                <select
                  id="tier-filter"
                  value={tierFilter}
                  onChange={(e) => updateFilters({ tier: e.target.value })}
                  className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                >
                  <option value="">All Tiers</option>
                  <option value="1">Tier 1 (Sidecars)</option>
                  <option value="2">Tier 2 (Stems / XMP)</option>
                  <option value="3">Tier 3 (Perceptual)</option>
                </select>
              </div>

              <div>
                <label htmlFor="resolver-filter" className="block text-neutral-400 mb-1">Resolver</label>
                <select
                  id="resolver-filter"
                  value={resolverFilter}
                  onChange={(e) => updateFilters({ resolver: e.target.value })}
                  className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                >
                  <option value="">All Resolvers</option>
                  {resolvers.map((r) => (
                    <option key={r} value={r}>{r}</option>
                  ))}
                </select>
              </div>

              <div>
                <label htmlFor="relationship-filter" className="block text-neutral-400 mb-1">Relationship</label>
                <select
                  id="relationship-filter"
                  value={relFilter}
                  onChange={(e) => updateFilters({ relationshipType: e.target.value })}
                  className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                >
                  <option value="">All Relationships</option>
                  {RELATIONSHIP_TYPES.map((r) => (
                    <option key={r.value} value={r.value}>{r.label}</option>
                  ))}
                </select>
              </div>

              <div>
                <label htmlFor="min-confidence-filter" className="block text-neutral-400 mb-1">Min confidence</label>
                <select
                  id="min-confidence-filter"
                  value={minConfFilter}
                  onChange={(e) => updateFilters({ minConfidence: e.target.value })}
                  className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                >
                  <option value="">Any</option>
                  {MIN_CONFIDENCE_OPTIONS.map((v) => (
                    <option key={v} value={v}>{`≥ ${Math.round(Number(v) * 100)}%`}</option>
                  ))}
                </select>
              </div>

              <div>
                <label htmlFor="review-source-filter" className="block text-neutral-400 mb-1">Reviewed by</label>
                <select
                  id="review-source-filter"
                  value={reviewSourceFilter}
                  onChange={(e) => updateFilters({ reviewSource: e.target.value })}
                  className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                >
                  <option value="">Needs review</option>
                  <option value="assistant">Assistant-reviewed</option>
                </select>
              </div>

              {hasActiveFilters && (
                <button
                  type="button"
                  onClick={() => updateFilters({ tier: "", resolver: "", relationshipType: "", minConfidence: "", reviewSource: "" })}
                  className="text-xs text-amber-400 hover:text-amber-300 border border-amber-800/60 rounded px-2.5 py-1.5 bg-amber-950/40"
                >
                  Clear Filters
                </button>
              )}
            </div>

            {entries.length > 0 && (
              <div className="flex flex-wrap items-center gap-3 border-t border-neutral-800 pt-3">
                <label className="flex items-center gap-2 text-neutral-300">
                  <input
                    type="checkbox"
                    checked={pageAllSelected}
                    onChange={togglePage}
                    className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
                  />
                  Select this page
                </label>
                {total > entries.length && selected.size < Math.min(total, SELECT_ALL_CAP) && (
                  <button
                    type="button"
                    disabled={selectingAll}
                    onClick={() => void selectAllMatching()}
                    className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
                  >
                    {selectingAll
                      ? "Selecting…"
                      : total > SELECT_ALL_CAP
                        ? `Select first ${SELECT_ALL_CAP} of ${total} matching`
                        : `Select all ${total} matching`}
                  </button>
                )}
                {selectAllError && <span className="text-red-400">Could not select all: {selectAllError}</span>}
                {selected.size > 0 && (
                  <div className="ml-auto flex items-center gap-2">
                    <span className="text-indigo-200">
                      {selected.size} selected{hasActiveFilters ? " (filtered)" : ""}
                    </span>
                    <button
                      type="button"
                      onClick={() => setSelected(new Map())}
                      className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-300 hover:bg-neutral-700"
                    >
                      Clear selection
                    </button>
                    <button
                      type="button"
                      onClick={() => setBatchAction("confirm")}
                      className="rounded bg-emerald-700 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-600 shadow"
                    >
                      Confirm selected ({selected.size})
                    </button>
                    <button
                      type="button"
                      onClick={() => setBatchAction("reject")}
                      className="rounded bg-neutral-800 px-3 py-1.5 text-xs font-medium text-red-300 hover:bg-neutral-700 border border-red-900/60"
                    >
                      Reject selected ({selected.size})
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>
        )}

        {entries.length === 0 ? (
          hasActiveFilters ? (
            <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-8 text-center text-neutral-500">
              No edge candidates match the selected filters.
            </div>
          ) : page > 1 ? (
            <p className="text-neutral-500">
              No more edges past this point.{" "}
              <button type="button" onClick={() => goToPage(1)} className="text-sky-400 hover:underline">
                Back to the first page
              </button>
            </p>
          ) : (
            <p className="text-neutral-500">Nothing needs review right now.</p>
          )
        ) : (
          <>
            <div className={`space-y-4 ${isFetching && isPlaceholderData ? "opacity-70" : ""}`}>
              {entries.map((e) => (
                <AuditRow
                  key={e.id}
                  entry={e}
                  selected={selected.has(e.id)}
                  onToggleSelected={toggleSelected}
                  onReviewed={onReviewed}
                />
              ))}
            </div>

            <div className="flex items-center justify-between pt-4 border-t border-neutral-800 text-xs text-neutral-400 mt-4">
              <div>
                {total} item{total === 1 ? "" : "s"} awaiting review{hasActiveFilters ? " (filtered)" : ""}
                {" · "}showing {firstOnPage}–{firstOnPage + entries.length - 1}
              </div>
              <Pagination
                page={page}
                pageCount={pageCount}
                onPage={goToPage}
                disabled={isFetching && isPlaceholderData}
              />
            </div>
          </>
        )}

          </>
        ) : activeTab === "locations" ? (
          <LocationSuggestionsPanel />
        ) : (
          <FaceReviewPanel />
        )}
      </div>

      <ManualLinkModal isOpen={isModalOpen} onClose={() => setIsModalOpen(false)} />

      {batchAction && (
        <BatchConfirmModal
          action={batchAction}
          edges={selectedEdges}
          onClose={() => setBatchAction(null)}
          onComplete={(succeeded, failedCount) => {
            recordDecisions(succeeded.map((e) => ({ id: e.id, action: batchAction, summary: edgeSummary(e) })));
            if (failedCount === 0) setBatchAction(null);
          }}
        />
      )}
    </div>
  );
}
