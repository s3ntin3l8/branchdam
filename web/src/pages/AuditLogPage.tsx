import { useEffect, useState } from "react";
import { useSearchParams } from "react-router";
import { useAuditEntries, useMe, useUsers } from "../hooks/queries";
import { MAX_PAGE, usePageParam } from "../hooks/usePageParam";
import { useUrlTextParams } from "../hooks/useUrlTextParams";
import type { AuditEntry } from "../api/types";
import { errorMessage } from "../lib/errorMessage";

const PAGE_SIZE = 50;

function formatTimestamp(unix?: number): string {
  if (!unix) return "—";
  return new Date(unix * 1000).toLocaleString();
}

function DetailsCell({ detailsJson }: { detailsJson?: string }) {
  const [expanded, setExpanded] = useState(false);
  if (!detailsJson || detailsJson === "{}" || detailsJson === "") {
    return <span className="text-neutral-500">—</span>;
  }

  let pretty = detailsJson;
  try {
    pretty = JSON.stringify(JSON.parse(detailsJson), null, 2);
  } catch {
    // Keep raw string on JSON parse error
  }

  return (
    <div>
      <button
        type="button"
        onClick={() => setExpanded(!expanded)}
        className="text-xs text-indigo-400 hover:text-indigo-300 underline font-mono"
      >
        {expanded ? "Hide Details" : "View Details"}
      </button>
      {expanded && (
        <pre className="mt-2 max-h-48 overflow-auto rounded bg-neutral-950 p-2 font-mono text-[11px] text-neutral-300 border border-neutral-800">
          {pretty}
        </pre>
      )}
    </div>
  );
}

// dayStartUnix turns a yyyy-mm-dd date input into unix seconds at local
// midnight that day, plus `addDays`. The server's untilUnix is exclusive,
// so an inclusive "to" date is sent as the next day's midnight.
function dayStartUnix(date: string, addDays = 0): number | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  if (!m) return undefined;
  // setFullYear, not the Date constructor, which reads years below 100 as
  // 19xx and so would disagree with what parseDate accepted.
  const d = new Date(0);
  d.setFullYear(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + addDays);
  d.setHours(0, 0, 0, 0);
  return Number.isNaN(d.getTime()) ? undefined : Math.floor(d.getTime() / 1000);
}

const TEXT_KEYS = ["event", "resourceType", "resourceId"] as const;
const DATE_KEYS = ["since", "until"] as const;
const FILTER_KEYS = [...TEXT_KEYS, ...DATE_KEYS, "actor"] as const;

// A hand-edited or stale link must not reach the API or the inputs: a value
// that is not a user id or a real calendar date counts as unset.
function parseActor(raw: string | null): string {
  return raw && /^\d+$/.test(raw) && Number.isSafeInteger(Number(raw)) && Number(raw) > 0 ? raw : "";
}

function parseDate(raw: string | null): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(raw ?? "");
  if (!m) return "";
  // setUTCFullYear, not Date.UTC: the latter reads years below 100 as 19xx,
  // and a date input passes through those while a year is being typed.
  const d = new Date(0);
  d.setUTCFullYear(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  return d.toISOString().startsWith(m[0]) ? m[0] : "";
}

export default function AuditLogPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const type: "activity" | "login" = searchParams.get("type") === "login" ? "login" : "activity";
  const [page, setPage] = usePageParam();
  // Text inputs are debounced together so typing doesn't fire a request
  // per keystroke; the selects and dates apply immediately.
  const { draft: text, values: urlText, setText: setTextFilter, clearDraft } = useUrlTextParams(TEXT_KEYS, 250);
  const actorUserId = parseActor(searchParams.get("actor"));
  // Date inputs need a draft too, with no delay: the URL arrives a render
  // late, and restoring the old value meanwhile resets a half-typed date.
  const { draft: dates, values: urlDates, setText: setDate, clearDraft: clearDates } = useUrlTextParams(DATE_KEYS, 0);
  const sinceDate = parseDate(urlDates.since);
  const untilDate = parseDate(urlDates.until);

  // setFilter writes one filter to the URL and goes back to page 1.
  const setFilter = (key: "type" | "actor", value: string) => {
    setSearchParams(
      (prev) => {
        const p = new URLSearchParams(prev);
        if (value) p.set(key, value);
        else p.delete(key);
        p.delete("page");
        return p;
      },
      { replace: true },
    );
  };

  const { data: me, isLoading: isMeLoading } = useMe();
  const isAdmin = Boolean(me?.isAdmin);
  const { data: usersData } = useUsers({ limit: 200 }, { enabled: isAdmin });
  const users = usersData?.users ?? [];

  const offset = (page - 1) * PAGE_SIZE;
  const sinceUnix = dayStartUnix(sinceDate);
  const untilUnix = dayStartUnix(untilDate, 1);
  const rangeInvalid = sinceUnix !== undefined && untilUnix !== undefined && untilUnix <= sinceUnix;

  const { data, isPending, isError, error, isFetching, isPlaceholderData } = useAuditEntries(
    {
      type,
      limit: PAGE_SIZE,
      offset,
      event: urlText.event.trim() || undefined,
      // Every login entry has the same resource type, so the stream
      // hides that filter; don't let a value typed for activity linger.
      resourceType: (type === "activity" && urlText.resourceType.trim()) || undefined,
      resourceId: urlText.resourceId.trim() || undefined,
      actorUserId: actorUserId ? Number(actorUserId) : undefined,
      sinceUnix,
      untilUnix,
    },
    isAdmin && !rangeInvalid,
  );

  const entries = data?.entries ?? [];
  const total = data?.total ?? 0;
  // Capped to what the page param accepts; narrow the dates to reach older rows.
  const totalPages = Math.min(MAX_PAGE, Math.max(1, Math.ceil(total / PAGE_SIZE)));

  const hasActiveFilters = Boolean(
    text.event.trim() || (type === "activity" && text.resourceType.trim()) || text.resourceId.trim() || actorUserId || sinceDate || untilDate,
  );

  const clearFilters = () => {
    clearDraft();
    clearDates();
    setSearchParams(
      (prev) => {
        const p = new URLSearchParams(prev);
        for (const key of [...FILTER_KEYS, "page"]) p.delete(key);
        return p;
      },
      { replace: true },
    );
  };

  // A shared or edited link can name a page past the end: step back to the
  // last page that has rows.
  const pastEnd = Boolean(data) && !isFetching && !isError && entries.length === 0 && page > 1;
  useEffect(() => {
    if (pastEnd) setPage(totalPages, { replace: true });
  }, [pastEnd, totalPages, setPage]);

  if (!isMeLoading && !isAdmin) {
    return (
      <div className="p-6">
        <div className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-8 text-center text-sm text-neutral-400">
          <p className="font-medium text-neutral-200 mb-1">Access Restricted</p>
          <p className="text-xs">Administrator privileges are required to view the audit log.</p>
        </div>
      </div>
    );
  }

  const inputClass =
    "rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-200 placeholder:text-neutral-500 focus:outline-none focus:border-neutral-500";
  const isLogin = type === "login";

  return (
    <div className="p-6 space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">Audit Log</h1>
          <p className="text-xs text-neutral-400 mt-0.5">
            Immutable log of server activity, administrative changes, and authentication events.
          </p>
        </div>
      </div>

      {/* FILTER CONTROLS */}
      <div className="space-y-3 rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 text-xs">
        <div className="flex flex-wrap items-end gap-4">
          <div>
            <label htmlFor="log-type-select" className="block text-neutral-400 mb-1">Log Stream</label>
            <select
              id="log-type-select"
              value={type}
              onChange={(e) => setFilter("type", e.target.value === "login" ? "login" : "")}
              className={inputClass}
            >
              <option value="activity">Admin & System Activity</option>
              <option value="login">Authentication & Logins</option>
            </select>
          </div>

          <div>
            <label htmlFor="log-actor-filter" className="block text-neutral-400 mb-1">Actor</label>
            <select
              id="log-actor-filter"
              value={actorUserId}
              onChange={(e) => setFilter("actor", e.target.value)}
              className={`${inputClass} min-w-[160px]`}
            >
              <option value="">Anyone</option>
              {/* A linked actor who is not in the list (yet) still shows as selected. */}
              {actorUserId && !users.some((u) => String(u.id) === actorUserId) && (
                <option value={actorUserId}>User #{actorUserId}</option>
              )}
              {users.map((u) => (
                <option key={u.id} value={String(u.id)}>
                  {u.username}
                </option>
              ))}
            </select>
          </div>

          <div>
            <label htmlFor="log-since-filter" className="block text-neutral-400 mb-1">From</label>
            <input
              id="log-since-filter"
              type="date"
              value={dates.since}
              onChange={(e) => setDate("since", e.target.value)}
              className={inputClass}
            />
          </div>

          <div>
            <label htmlFor="log-until-filter" className="block text-neutral-400 mb-1">To</label>
            <input
              id="log-until-filter"
              type="date"
              value={dates.until}
              onChange={(e) => setDate("until", e.target.value)}
              aria-invalid={rangeInvalid}
              className={inputClass}
            />
          </div>
        </div>

        <div className="flex flex-wrap items-end justify-between gap-4">
          <div className="flex flex-wrap items-end gap-4">
            <div>
              <label htmlFor="log-event-filter" className="block text-neutral-400 mb-1">
                {isLogin ? "Filter Event (outcome, exact)" : "Filter Event (exact)"}
              </label>
              <input
                id="log-event-filter"
                type="text"
                placeholder={isLogin ? "e.g. ok, bad-password" : "e.g. scan.started, asset.archived"}
                value={text.event}
                onChange={(e) => setTextFilter("event", e.target.value)}
                className={`${inputClass} min-w-[200px]`}
              />
            </div>

            {!isLogin && (
              <div>
                <label htmlFor="log-resource-filter" className="block text-neutral-400 mb-1">Filter Resource Type</label>
                <input
                  id="log-resource-filter"
                  type="text"
                  placeholder="e.g. asset, scan_job"
                  value={text.resourceType}
                  onChange={(e) => setTextFilter("resourceType", e.target.value)}
                  className={`${inputClass} min-w-[160px]`}
                />
              </div>
            )}

            <div>
              <label htmlFor="log-resource-id-filter" className="block text-neutral-400 mb-1">
                {isLogin ? "Login Source" : "Resource ID"}
              </label>
              <input
                id="log-resource-id-filter"
                type="text"
                placeholder={isLogin ? "e.g. local" : "e.g. 42"}
                value={text.resourceId}
                onChange={(e) => setTextFilter("resourceId", e.target.value)}
                className={`${inputClass} min-w-[120px]`}
              />
            </div>

            {hasActiveFilters && (
              <button
                type="button"
                onClick={clearFilters}
                className="text-xs text-amber-400 hover:text-amber-300 border border-amber-800/60 rounded px-2.5 py-1.5 bg-amber-950/40"
              >
                Clear Filters
              </button>
            )}
          </div>

          {/* No total while the range is invalid: it would be the last
              range's count, for a query that was never sent. */}
          {!rangeInvalid && (
            <div className="text-neutral-400" aria-live="polite">
              {isFetching && isPlaceholderData ? "Updating… " : null}
              Total: <strong className="text-neutral-200">{total}</strong> records
            </div>
          )}
        </div>
        {rangeInvalid && (
          <p role="alert" className="text-red-400">
            The "To" date must not be before the "From" date.
          </p>
        )}
      </div>

      {/* TABLE */}
      {/* While the range is invalid the query is disabled, so there is no
          result for it: show only the range alert above, not an empty state
          (or the last range's rows, kept as placeholder data) that would
          claim something about a request never sent.
          isPending, not isLoading: the query is disabled until /me says
          admin, and a disabled query isn't "loading" -- the page used to
          flash "No audit entries" in that window. */}
      {rangeInvalid ? null : isMeLoading || isPending ? (
        <div className="p-6 text-neutral-400">Loading audit log…</div>
      ) : isError ? (
        <div className="p-6 text-red-400">Failed to load audit entries: {errorMessage(error)}</div>
      ) : entries.length === 0 ? (
        <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-8 text-center text-neutral-500">
          {hasActiveFilters ? "No audit entries match the specified filters." : "No audit entries recorded for this stream."}
        </div>
      ) : (
        <>
          <div className="overflow-x-auto">
          <table className="w-full min-w-[720px] text-left text-sm">
            <thead className="border-b border-neutral-800 text-neutral-400">
              <tr>
                <th className="py-2 pr-4">Timestamp</th>
                <th className="py-2 pr-4">Actor</th>
                <th className="py-2 pr-4">Event</th>
                <th className="py-2 pr-4">Resource</th>
                <th className="py-2">Details</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-900">
              {entries.map((e: AuditEntry) => (
                <tr key={e.id} className="hover:bg-neutral-900/50">
                  <td className="py-2 pr-4 font-mono text-xs text-neutral-400 whitespace-nowrap">
                    {formatTimestamp(e.createdAt)}
                  </td>
                  <td className="py-2 pr-4 text-xs">
                    <span className="font-medium text-neutral-200">{e.actorName || "—"}</span>
                    <span className="ml-1.5 rounded bg-neutral-800 px-1.5 py-0.5 text-[10px] text-neutral-400 font-mono">
                      {e.actorKind}
                    </span>
                    {e.patName ? (
                      <span className="ml-1.5 rounded bg-neutral-800 px-1.5 py-0.5 text-[10px] text-neutral-300">
                        via token {e.patName}
                      </span>
                    ) : null}
                  </td>
                  <td className="py-2 pr-4 text-xs font-mono text-indigo-300 font-semibold">
                    {e.event}
                  </td>
                  <td className="py-2 pr-4 text-xs font-mono text-neutral-400">
                    {e.resourceType ? (
                      <span>
                        <span className="text-neutral-500">{e.resourceType}: </span>
                        {e.resourceId || "—"}
                      </span>
                    ) : (
                      "—"
                    )}
                  </td>
                  <td className="py-2 text-xs">
                    <DetailsCell detailsJson={e.detailsJson} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          </div>

          {/* PAGINATION */}
          <div className="flex items-center justify-between pt-4 border-t border-neutral-800 text-xs text-neutral-400">
            <div>
              Page {page} of {totalPages}
            </div>
            <div className="flex items-center space-x-2">
              <button
                type="button"
                aria-label="First page"
                disabled={page === 1}
                onClick={() => setPage(1)}
                className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
              >
                First
              </button>
              <button
                type="button"
                aria-label="Previous page"
                disabled={page === 1}
                onClick={() => setPage(page - 1)}
                className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
              >
                Previous
              </button>
              <button
                type="button"
                aria-label="Next page"
                disabled={page >= totalPages}
                onClick={() => setPage(page + 1)}
                className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
              >
                Next
              </button>
            </div>
          </div>
        </>
      )}
    </div>
  );
}
