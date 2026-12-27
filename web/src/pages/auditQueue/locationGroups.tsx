import { lazy, Suspense, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import type { LocationSuggestion } from "../../api/types";
import ConfirmDialog from "../../components/ConfirmDialog";
import Pagination from "../../components/Pagination";
import Thumbnail from "../../components/Thumbnail";
import {
  useConfig,
  useDecideLocationSuggestions,
  useExcludedSuggestionNodes,
  useLocationSuggestions,
  useLocationSuggestionSnapshot,
} from "../../hooks/queries";
import { usePageParam } from "../../hooks/usePageParam";
import { useEffectiveTheme } from "../../hooks/useEffectiveTheme";
import { captureTimeTitle, formatCaptureTime, hasCaptureOffset } from "../../lib/captureTime";
import { errorMessage } from "../../lib/errorMessage";
import { tileUrlForTheme } from "../../lib/mapTilePresets";
import { captureOffset, groupPoints, groupSuggestions, type SuggestionGroup } from "../../lib/suggestionGroups";
import { thumbnailVersion } from "../../lib/thumbnailVersion";
import { formatCaptureDelta, formatPlace, formatTimestamp } from "./formatters";

// Leaflet is a separate chunk, loaded with the first map.
const LocationMap = lazy(() => import("../../components/LocationMap"));

const GROUPS_PER_PAGE = 10;
const PREVIEW_COUNT = 6;
const FILES_STEP = 100;
// A file shot this long from any GPS clip is worth a look before confirming.
const WIDE_GAP_SECONDS = 15 * 60;

const files = (n: number) => `${n} file${n === 1 ? "" : "s"}`;

function formatDay(day: string): string {
  if (!day) return "Unknown date";
  return new Date(`${day}T00:00:00Z`).toLocaleDateString(undefined, {
    timeZone: "UTC", weekday: "short", day: "numeric", month: "short", year: "numeric",
  });
}

function formatTimeRange(suggestions: LocationSuggestion[]): string {
  const dated = suggestions.filter((s) => s.node.capturedAtUnix);
  if (dated.length === 0) return "";
  const time = (s: LocationSuggestion) => {
    const offset = captureOffset(s);
    const text = formatCaptureTime(s.node.capturedAtUnix as number, offset, { hour: "2-digit", minute: "2-digit" });
    return hasCaptureOffset(offset) ? text.replace(/ \([^)]*\)$/, "") : text;
  };
  const from = time(dated[0]);
  const to = time(dated[dated.length - 1]);
  return from === to ? from : `${from} – ${to}`;
}

type Action = "confirm" | "reject";

// ShootCard is one shoot: what was shot where, and one decision for all of
// its files. Opening it lists the files, to leave some out of the decision.
function ShootCard({
  group,
  excluded,
  onToggle,
  onDecide,
  busy,
  tileUrl,
  attribution,
}: {
  group: SuggestionGroup;
  // The assets a person left out, not the ones picked: every file starts selected.
  excluded: ReadonlySet<number>;
  onToggle: (nodeId: number) => void;
  onDecide: (action: Action, ids: number[], name: string) => void;
  busy: boolean;
  tileUrl: string;
  attribution?: string;
}) {
  const [open, setOpen] = useState(false);
  const [shown, setShown] = useState(FILES_STEP);
  const [rejectOpen, setRejectOpen] = useState(false);
  const { suggestions, largestGapSeconds } = group;
  const first = suggestions[0];
  // Without a city, the point tells two shoots of one day apart.
  const place = first.city ? formatPlace(first) : `${formatPlace(first)} near ${first.lat.toFixed(1)}, ${first.lon.toFixed(1)}`;
  const name = `${formatDay(group.day)}, ${place}`;
  const ids = suggestions.filter((s) => !excluded.has(s.nodeId)).map((s) => s.id);
  const points = useMemo(() => groupPoints(suggestions), [suggestions]);
  const timeRange = formatTimeRange(suggestions);
  const wide = largestGapSeconds === undefined || largestGapSeconds > WIDE_GAP_SECONDS;
  const count = ids.length < suggestions.length ? `${ids.length} of ${suggestions.length}` : `${suggestions.length}`;
  const listId = `shoot-files-${first.id}`;
  const sets = suggestions.filter((s) => s.frameSet);

  return (
    <article aria-label={name} className="rounded border border-neutral-800 bg-neutral-900/50 p-4" data-testid="location-shoot">
      <div className="flex flex-col gap-4 md:flex-row">
        <div className="min-w-0 flex-1 space-y-3">
          <div>
            <h2 className="text-sm font-semibold text-neutral-200">{place}</h2>
            <p className="text-xs text-neutral-400">
              {[formatDay(group.day), timeRange, files(suggestions.length)].filter(Boolean).join(" · ")}
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            {suggestions.slice(0, PREVIEW_COUNT).map((s) => (
              <Link key={s.id} to={`/assets/${s.nodeId}`} title={s.node.fileName}>
                <Thumbnail
                  assetId={s.nodeId}
                  thumbState={s.node.thumbState}
                  version={thumbnailVersion(s.node)}
                  alt={s.node.fileName}
                  className="h-16 w-16 rounded object-cover"
                />
              </Link>
            ))}
            {suggestions.length > PREVIEW_COUNT && (
              <span className="flex h-16 items-center px-1 text-xs text-neutral-400">
                +{suggestions.length - PREVIEW_COUNT}
              </span>
            )}
          </div>
          <p className={`text-xs ${wide ? "text-amber-300" : "text-neutral-400"}`}>
            {largestGapSeconds === undefined
              ? "Time to the closest GPS clip unknown for some files"
              : `Closest GPS clip: at most ${formatCaptureDelta(largestGapSeconds)}`}
          </p>
          {sets.length > 0 && (
            <p className="text-xs text-neutral-300">
              Includes {sets.map((s) => `${s.frameSet?.kind} · ${s.frameSet?.frameCount} frames`).slice(0, 3).join(", ")}
              {sets.length > 3 && ` and ${sets.length - 3} more sets`}. Confirming also locates every frame.
            </p>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={busy || ids.length === 0}
              onClick={() => onDecide("confirm", ids, name)}
              aria-label={`Confirm ${count} for ${name}`}
              className="rounded bg-emerald-700 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-600 disabled:opacity-50"
            >
              Confirm {count}
            </button>
            <button
              type="button"
              disabled={busy || ids.length === 0}
              onClick={() => setRejectOpen(true)}
              aria-label={`Reject ${count} for ${name}`}
              className="rounded bg-neutral-800 px-3 py-1.5 text-sm font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
            >
              Reject {count}
            </button>
            <button
              type="button"
              aria-expanded={open}
              aria-controls={open ? listId : undefined}
              aria-label={`${open ? "Hide" : "Choose"} files for ${name}`}
              onClick={() => setOpen(!open)}
              className="rounded px-2 py-1.5 text-sm text-sky-400 hover:underline"
            >
              {open ? "Hide files" : "Choose files"}
            </button>
          </div>
        </div>
        {tileUrl && (
          <Suspense fallback={<div className="h-44 w-full shrink-0 md:w-72" />}>
            {/* Always raster: a page of vector maps would use up the WebGL contexts a browser allows. */}
            <LocationMap
              tileUrl={tileUrl}
              attribution={attribution}
              lat={points[0].lat}
              lon={points[0].lon}
              contextPoints={points.slice(1)}
              variant="suggested"
              label={`Suggested locations for ${name}`}
              // isolate: Leaflet's layers stay below the status bar and dialogs.
              className="isolate h-44 w-full shrink-0 rounded border border-neutral-800 md:w-72"
            />
          </Suspense>
        )}
      </div>

      {open && (
        <ul id={listId} className="mt-4 divide-y divide-neutral-800 border-t border-neutral-800 text-xs">
          {suggestions.slice(0, shown).map((s) => (
            <li key={s.id} className="flex items-center gap-3 py-2">
              <input
                type="checkbox"
                aria-label={`Include ${s.node.fileName}`}
                checked={!excluded.has(s.nodeId)}
                disabled={busy}
                onChange={() => onToggle(s.nodeId)}
                className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
              />
              <Thumbnail
                assetId={s.nodeId}
                thumbState={s.node.thumbState}
                version={thumbnailVersion(s.node)}
                alt=""
                className="h-10 w-10 shrink-0 rounded object-cover"
              />
              <div className="min-w-0 flex-1">
                <Link to={`/assets/${s.nodeId}`} className="block truncate font-medium text-sky-400 hover:underline">
                  {s.node.fileName}
                </Link>
                <span className="text-neutral-400" title={captureTimeTitle(captureOffset(s))}>
                  {formatTimestamp(s.node.capturedAtUnix, captureOffset(s))}
                </span>
              </div>
              <span className="shrink-0 text-right text-neutral-400">{formatCaptureDelta(s.captureDeltaSeconds)}</span>
            </li>
          ))}
          {suggestions.length > shown && (
            <li className="py-2">
              <button type="button" onClick={() => setShown(shown + FILES_STEP)} className="text-sky-400 hover:underline">
                Show {Math.min(FILES_STEP, suggestions.length - shown)} more of {suggestions.length}
              </button>
            </li>
          )}
        </ul>
      )}

      {rejectOpen && (
        <ConfirmDialog
          titleId={`reject-shoot-${first.id}-title`}
          title={`Reject ${ids.length} Location Suggestion${ids.length === 1 ? "" : "s"}`}
          body={
            <>
              Reject <strong className="text-neutral-100">{place}</strong> for {files(ids.length)} from{" "}
              {formatDay(group.day)}? They keep no location.
            </>
          }
          confirmLabel="Reject Suggestions"
          pendingLabel="Rejecting…"
          isPending={busy}
          errorLabel="Failed to reject location suggestions"
          onConfirm={() => {
            setRejectOpen(false);
            onDecide("reject", ids, name);
          }}
          onCancel={() => setRejectOpen(false)}
        />
      )}
    </article>
  );
}

// LocationShoots reviews the pending location suggestions a shoot at a time:
// the files of one day at one place share a card and a decision. It works on
// a snapshot, so that a decision covers exactly what was on screen.
export function LocationShoots() {
  const { data, isLoading, isError, isFetching, refetch, dataUpdatedAt } = useLocationSuggestionSnapshot();
  const { excluded: excludedIds, toggle } = useExcludedSuggestionNodes();
  // The live size and newest entry of the queue, to tell when the snapshot is out of date.
  const live = useLocationSuggestions({ limit: 1 });
  const { decide, last, clear } = useDecideLocationSuggestions();
  const statusRef = useRef<HTMLParagraphElement>(null);
  const [page, setPage] = usePageParam();
  const effectiveTheme = useEffectiveTheme();
  const { data: config } = useConfig();
  const map = config?.map;
  const tileUrl = (map?.enabled && tileUrlForTheme(map, effectiveTheme)) || "";

  // A file that was located since can only be rejected, so no shoot decides it.
  const open = useMemo(() => data?.suggestions.filter((s) => !s.located) ?? [], [data?.suggestions]);
  const groups = useMemo(() => groupSuggestions(open), [open]);
  const excluded = useMemo(() => new Set(excludedIds), [excludedIds]);
  const located = (data?.suggestions.length ?? 0) - open.length;
  const pageCount = Math.max(1, Math.ceil(groups.length / GROUPS_PER_PAGE));
  const pastEnd = data !== undefined && page > pageCount;
  useEffect(() => {
    if (pastEnd) setPage(pageCount, { replace: true });
  }, [pastEnd, pageCount, setPage]);

  // A card that leaves with its decision takes the focus with it: go on from
  // the result. Focus that is anywhere else stays there.
  const saving = last?.status === "pending";
  const settled = saving ? undefined : last?.submittedAt;
  const seenResult = useRef(settled);
  useEffect(() => {
    if (settled === undefined || settled === seenResult.current) return;
    seenResult.current = settled;
    if (document.activeElement === document.body) statusRef.current?.focus({ preventScroll: true });
  }, [settled]);

  const onDecide = (action: Action, ids: number[], name: string) => {
    decide({ ids, action, name });
  };
  const refresh = () => {
    clear();
    void refetch();
  };

  if (isLoading) return <div className="text-neutral-400">Loading…</div>;
  if (!data) {
    return (
      <div className="flex items-center gap-3 text-red-400">
        Failed to load location suggestions.
        <button
          type="button"
          disabled={isFetching}
          onClick={refresh}
          className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
        >
          Retry
        </button>
      </div>
    );
  }
  const result = last?.data;
  // A live count from before the last decision says nothing yet.
  const changed =
    !saving &&
    live.data !== undefined &&
    live.dataUpdatedAt >= dataUpdatedAt &&
    (live.data.total !== data.total || (live.data.suggestions[0]?.id ?? 0) > data.newestId);
  return (
    <div className="space-y-4">
      <div className="sticky top-0 z-10 flex flex-wrap items-center gap-x-3 gap-y-1 bg-neutral-950 py-2 text-xs text-neutral-400">
        <p ref={statusRef} role="status" tabIndex={-1}>
          {saving
            ? "Saving…"
            : result &&
              `${files(result.decided)} ${last.variables?.action === "confirm" ? "confirmed" : "rejected"} for ${last.variables?.name}.` +
                (result.failed ? ` ${files(result.failed)} could not be decided. Refresh to see what is still open.` : "")}
        </p>
        {changed && <span className="text-amber-300">The queue has changed.</span>}
        <button
          type="button"
          disabled={isFetching || saving}
          onClick={refresh}
          className="ml-auto rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
        >
          Refresh
        </button>
        {last?.status === "error" && (
          <p role="alert" className="w-full text-red-400">
            Failed to save the decision for {last.variables?.name}: {errorMessage(last.error)}
          </p>
        )}
      </div>
      {isError && <p role="alert" className="text-xs text-red-400">Failed to refresh the location suggestions.</p>}
      {groups.length === 0 ? (
        <p className="text-neutral-500">
          {changed || data.total > data.suggestions.length ? "Every suggestion loaded here is reviewed. Refresh to see the rest." : located > 0 ? "No shoots to review." : "No location suggestions awaiting review."}
        </p>
      ) : (
        groups.slice((page - 1) * GROUPS_PER_PAGE, page * GROUPS_PER_PAGE).map((g) => (
          <ShootCard
            key={g.key}
            group={g}
            excluded={excluded}
            onToggle={toggle}
            onDecide={onDecide}
            busy={saving || isFetching}
            tileUrl={tileUrl}
            attribution={map?.attribution}
          />
        ))
      )}
      {located > 0 && (
        <p className="text-xs text-neutral-400">
          {files(located)} already {located === 1 ? "has" : "have"} a location; see One by one.
        </p>
      )}
      {data.total > data.suggestions.length && (
        <p className="text-xs text-neutral-400">
          Showing {data.suggestions.length} of {data.total} suggestions. Refresh after deciding these for the rest.
        </p>
      )}
      {groups.length > 0 && (
        <div className="mt-4 flex items-center justify-between border-t border-neutral-800 pt-4 text-xs text-neutral-400">
          <div>
            {groups.length} shoot{groups.length === 1 ? "" : "s"} · {files(open.length)}
          </div>
          <Pagination page={page} pageCount={pageCount} onPage={setPage} />
        </div>
      )}
    </div>
  );
}
