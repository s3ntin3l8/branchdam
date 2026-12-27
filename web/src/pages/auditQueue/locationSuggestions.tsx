import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import type { LocationSuggestion, LocationSuggestionNode, ReviewSort } from "../../api/types";
import ConfirmDialog from "../../components/ConfirmDialog";
import Pagination from "../../components/Pagination";
import Thumbnail from "../../components/Thumbnail";
import {
  useBulkLocationSuggestions,
  useConfirmLocationSuggestion,
  useLocationSuggestions,
  useRejectLocationSuggestion,
} from "../../hooks/queries";
import { usePageParam } from "../../hooks/usePageParam";
import { captureTimeTitle } from "../../lib/captureTime";
import { formatRelativeCapture } from "../../lib/locationSuggestion";
import { PAGE_SIZE } from "./constants";
import { EvidencePanel, ReviewSortSelect } from "./edgeReview";
import { LocationShoots } from "./locationGroups";
import { formatCaptureDelta, formatPlace, formatTimestamp } from "./formatters";
import { thumbnailVersion } from "../../lib/thumbnailVersion";
import { errorMessage } from "../../lib/errorMessage";

// LocationSuggestionNodePanel renders one side of a suggestion row: the
// clip (thumbnail, file name, capture metadata) a location is proposed
// for, or the basis clip it was taken from.
function SuggestionNodePanel({
  heading,
  headingClass,
  nodeId,
  node,
  footer,
}: {
  heading: string;
  headingClass: string;
  nodeId: number;
  node: LocationSuggestionNode;
  footer?: React.ReactNode;
}) {
  const name = node.fileName || `Node ${nodeId}`;
  return (
    <div className="rounded border border-neutral-800/60 bg-neutral-950/40 p-3">
      <div className={`mb-2 text-xs font-bold uppercase tracking-wider ${headingClass}`}>
        {heading} (Node #{nodeId})
      </div>
      <div className="mb-2 flex items-start gap-3">
        <Link to={`/assets/${nodeId}`} aria-hidden="true" tabIndex={-1} className="shrink-0">
          <Thumbnail
            assetId={nodeId}
            thumbState={node.thumbState}
            version={thumbnailVersion(node)}
            alt={name}
            className="h-20 w-20 shrink-0 rounded object-cover"
          />
        </Link>
        <div className="min-w-0">
          <Link
            to={`/assets/${nodeId}`}
            className="block truncate text-sm font-semibold text-sky-400 hover:underline"
            title={node.fileName}
          >
            {name}
          </Link>
          <div className="truncate text-xs text-neutral-500" title={node.filePath}>
            {node.filePath || "—"}
          </div>
        </div>
      </div>
      {footer && <div className="mt-2 space-y-1 text-xs text-neutral-400">{footer}</div>}
    </div>
  );
}

// LocationSuggestionRow is one proposal: a GPS-less clip, the point the
// backend suggests for it, and the clip that point came from. A person
// confirms (the location is written onto the clip) or rejects it.
//
// Only a proposal that still awaits a decision can be decided. The queue
// lists the decided ones too, so a row that was already confirmed or
// rejected carries no buttons: the backend answers a second decision with
// a conflict, and the row would show it as a failure.
//
// A proposal whose clip carries a location now is stale -- a scan found GPS
// in the file, or a person set the place by hand. The backend refuses to
// confirm it, so the row offers only a rejection: a confirm button there
// would be a guaranteed conflict.
function LocationSuggestionRow({
  suggestion,
  selected,
  onToggleSelected,
}: {
  suggestion: LocationSuggestion;
  selected: boolean;
  onToggleSelected: (suggestion: LocationSuggestion) => void;
}) {
  const confirm = useConfirmLocationSuggestion();
  const reject = useRejectLocationSuggestion();
  const [rejectOpen, setRejectOpen] = useState(false);
  // The state this row was decided into, until the refetched queue catches
  // up. Without it the buttons would stay clickable between the decision
  // and the refetch, and the second click would be answered with a
  // conflict.
  const [decided, setDecided] = useState<string | null>(null);
  const busy = confirm.isPending || reject.isPending;
  const state = decided ?? suggestion.state;
  const pending = state === "NEEDS_REVIEW";
  const stale = pending && suggestion.located;
  const decidable = pending && !stale;
  const fileName = suggestion.node.fileName || `Node ${suggestion.nodeId}`;

  return (
    <div
      className={`rounded border bg-neutral-900/50 p-4 ${selected ? "border-indigo-600/70" : "border-neutral-800"}`}
      data-testid={`location-suggestion-row-${suggestion.id}`}
    >
      {/* Top Bar: suggestion meta & action buttons */}
      <div className="mb-3 flex items-center justify-between border-b border-neutral-800/80 pb-3">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          {decidable && (
            <input
              type="checkbox"
              aria-label={`Select location suggestion #${suggestion.id}`}
              checked={selected}
              onChange={() => onToggleSelected(suggestion)}
              className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
            />
          )}
          <span className="font-semibold text-neutral-200">Suggestion #{suggestion.id}</span>
          <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-400">
            {state}
          </span>
          {suggestion.frameSet && pending && (
            <span
              className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300"
              title="Confirming this location also locates every frame of the set."
            >
              {suggestion.frameSet.kind} · {suggestion.frameSet.frameCount} frames
            </span>
          )}
          {stale && (
            <span
              className="rounded border border-amber-800/80 bg-amber-950/60 px-2 py-0.5 text-xs text-amber-300"
              title="This clip already has a location, so the proposal can only be rejected."
            >
              Clip already located
            </span>
          )}
        </div>
        {pending && (
          <div className="flex shrink-0 gap-2">
            {decidable && (
              <button
                type="button"
                disabled={busy}
                onClick={() => confirm.mutate({ id: suggestion.id }, { onSuccess: () => setDecided("CONFIRMED") })}
                className="rounded bg-emerald-700 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-600 disabled:opacity-50"
              >
                Confirm
              </button>
            )}
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                reject.reset();
                setRejectOpen(true);
              }}
              className="rounded bg-neutral-800 px-3 py-1.5 text-sm font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
            >
              Reject
            </button>
          </div>
        )}
      </div>

      {confirm.isError && (
        <div className="mb-3 text-xs text-red-400">
          Failed to confirm location suggestion: {errorMessage(confirm.error)}
        </div>
      )}

      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <SuggestionNodePanel
          heading="Clip without GPS"
          headingClass="text-blue-400"
          nodeId={suggestion.nodeId}
          node={suggestion.node}
          footer={
            <>
              <div>
                <span className="text-neutral-500">Captured:</span>{" "}
                <span title={captureTimeTitle(suggestion.node.captureUtcOffsetMin)}>
                  {formatTimestamp(suggestion.node.capturedAtUnix, suggestion.node.captureUtcOffsetMin)}
                </span>
              </div>
              <div>
                <span className="text-neutral-500">Camera:</span>{" "}
                {suggestion.node.cameraModel || "—"}
              </div>
            </>
          }
        />

        {/* The proposed point and the evidence behind it */}
        <div className="flex flex-col justify-between rounded border border-neutral-800/60 bg-neutral-950/20 p-3">
          <div>
            <div className="mb-2 text-xs font-bold uppercase tracking-wider text-neutral-400">
              Suggested location
            </div>
            <div className="space-y-1 text-xs">
              <div className="flex justify-between gap-2">
                <span className="text-neutral-500">Place:</span>
                <span className="text-right font-medium text-neutral-200">{formatPlace(suggestion)}</span>
              </div>
              <div className="flex justify-between gap-2">
                <span className="text-neutral-500">Coordinates:</span>
                <span className="font-mono font-medium text-neutral-200">
                  {suggestion.lat.toFixed(5)}, {suggestion.lon.toFixed(5)}
                </span>
              </div>
              <div className="flex justify-between gap-2">
                <span className="text-neutral-500">Country:</span>
                <span className="font-medium text-neutral-200">
                  {suggestion.country || suggestion.countryCode || "—"}
                </span>
              </div>
            </div>
          </div>
          <EvidencePanel evidenceJson={suggestion.evidenceJson} />
        </div>

        {suggestion.mode === "interpolated" && suggestion.basisAfterNode ? (
          <div className="space-y-2">
            <div className="text-xs font-bold uppercase tracking-wider text-neutral-400">Estimated between</div>
            <div className="text-xs text-neutral-300">
              <span className="text-neutral-500">Closest clip:</span>{" "}
              {formatCaptureDelta(suggestion.captureDeltaSeconds)}
            </div>
            {(
              [
                { heading: "Shot before", node: suggestion.basisNode, side: "before" },
                { heading: "Shot after", node: suggestion.basisAfterNode, side: "after" },
              ] as const
            ).map(({ heading, node, side }) => (
              <SuggestionNodePanel
                key={side}
                heading={heading}
                headingClass="text-emerald-400"
                nodeId={node.id}
                node={node}
                footer={
                  <>
                    <div>
                      <span className="text-neutral-500">Captured:</span>{" "}
                      <span title={captureTimeTitle(node.captureUtcOffsetMin)}>
                        {formatTimestamp(node.capturedAtUnix, node.captureUtcOffsetMin)}
                      </span>
                    </div>
                    <div>{formatRelativeCapture(suggestion.node.capturedAtUnix, node.capturedAtUnix, side)}</div>
                  </>
                }
              />
            ))}
          </div>
        ) : (
          <SuggestionNodePanel
            heading="Basis clip"
            headingClass="text-emerald-400"
            nodeId={suggestion.basisNodeId}
            node={suggestion.basisNode}
            footer={
              <>
                <div>
                  <span className="text-neutral-500">Captured:</span>{" "}
                  <span title={captureTimeTitle(suggestion.basisNode.captureUtcOffsetMin)}>
                  {formatTimestamp(suggestion.basisNode.capturedAtUnix, suggestion.basisNode.captureUtcOffsetMin)}
                </span>
                </div>
                <div>
                  <span className="text-neutral-500">Time apart:</span>{" "}
                  {formatCaptureDelta(suggestion.captureDeltaSeconds)}
                </div>
              </>
            }
          />
        )}
      </div>

      {rejectOpen && (
        <ConfirmDialog
          titleId={`reject-location-suggestion-${suggestion.id}-title`}
          title={`Reject Suggestion #${suggestion.id}`}
          body={
            <>
              Reject the suggested location for <strong className="text-neutral-100">{fileName}</strong> (
              {formatPlace(suggestion)})? The clip keeps no location.
            </>
          }
          confirmLabel="Reject Suggestion"
          pendingLabel="Rejecting…"
          isPending={reject.isPending}
          error={reject.isError ? reject.error : undefined}
          errorLabel="Failed to reject location suggestion"
          onConfirm={() =>
            reject.mutate(suggestion.id, {
              onSuccess: () => {
                setRejectOpen(false);
                setDecided("REJECTED");
              },
            })
          }
          onCancel={() => setRejectOpen(false)}
        />
      )}
    </div>
  );
}

// LocationSuggestionsPanel reviews the location proposals by shoot, or one by
// one with ?view=list. A link that names a sort or state of the list opens it.
export function LocationSuggestionsPanel() {
  const [searchParams, setSearchParams] = useSearchParams();
  const list = searchParams.get("view") === "list" || searchParams.has("sort") || searchParams.has("state");
  const show = (next: "shoots" | "list") => {
    const params = new URLSearchParams(searchParams);
    for (const key of ["view", "sort", "state", "page"]) params.delete(key);
    if (next === "list") params.set("view", "list");
    setSearchParams(params, { replace: true });
  };
  return (
    <div className="space-y-4">
      <div role="group" aria-label="Review location suggestions" className="inline-flex rounded border border-neutral-700 p-0.5 text-xs">
        {([["shoots", "By shoot"], ["list", "One by one"]] as const).map(([value, label]) => {
          const pressed = list === (value === "list");
          return (
            <button
              key={value}
              type="button"
              aria-pressed={pressed}
              onClick={() => show(value)}
              className={`rounded px-3 py-1.5 font-medium ${
                pressed ? "bg-neutral-700 text-neutral-100" : "text-neutral-400 hover:text-neutral-200"
              }`}
            >
              {label}
            </button>
          );
        })}
      </div>
      {list ? <LocationSuggestionList /> : <LocationShoots />}
    </div>
  );
}

// LocationSuggestionList lists the backend's location proposals: a
// GPS-less clip, the point proposed for it and the clip that point came
// from. A person confirms (the location is written onto the clip) or
// rejects each one; a selection can be decided in bulk.
function LocationSuggestionList() {
  const [searchParams, setSearchParams] = useSearchParams();
  // The closest clip is the order that helps review, so it is the default
  // here; ?sort=confidence (newest first) stays a valid link.
  const sortParam = searchParams.get("sort");
  const sort: ReviewSort = sortParam === "confidence" ? "confidence" : "delta";
  const stateParam = searchParams.get("state");
  const state = stateParam === "decided" || stateParam === "all" ? stateParam : "pending";
  const [page, setPage] = usePageParam();
  const offset = (page - 1) * PAGE_SIZE;
  const changeFilter = (key: "sort" | "state", value: string | undefined) => {
    const params = new URLSearchParams(searchParams);
    if (value === undefined) params.delete(key);
    else params.set(key, value);
    params.set("view", "list");
    params.delete("page");
    setSearchParams(params, { replace: true });
  };
  const { data, isLoading, isError, isFetching, isPlaceholderData } = useLocationSuggestions({
    limit: PAGE_SIZE,
    offset,
    sort: sort === "delta" ? sort : undefined,
    ...(state === "pending" ? {} : { state }),
  });
  const [selected, setSelected] = useState<Map<number, LocationSuggestion>>(() => new Map());
  const bulk = useBulkLocationSuggestions();
  const [bulkRejectOpen, setBulkRejectOpen] = useState(false);
  const [bulkSummary, setBulkSummary] = useState("");

  const suggestions = useMemo(() => data?.suggestions ?? [], [data?.suggestions]);
  const total = data?.total ?? 0;
  const pageCount = Math.ceil(total / PAGE_SIZE);
  // Deciding the last items of the last page empties it: step back to the
  // last page that still has suggestions instead of showing an empty page.
  const lastPage = Math.max(1, pageCount);
  const pastEnd = !isFetching && !isLoading && !isError && suggestions.length === 0 && page > lastPage;
  useEffect(() => {
    if (pastEnd) setPage(lastPage, { replace: true });
  }, [pastEnd, lastPage, setPage]);
  // Only a proposal that still awaits a decision can be decided, so only
  // those are selectable. The queue lists the decided ones too, and they
  // would be answered with a conflict. A proposal whose clip carries a
  // location now is stale: the backend would refuse to confirm it, so it
  // is not selectable either -- the row offers a rejection of its own.
  const decidableSuggestions = useMemo(
    () => suggestions.filter((s) => s.state === "NEEDS_REVIEW" && !s.located),
    [suggestions],
  );
  const selectedIds = useMemo(() => {
    // The ids that are still decidable in the queue as it stands now: a
    // proposal decided since it was picked drops out of the selection
    // instead of being sent to the backend again.
    const decidable = new Set(decidableSuggestions.map((s) => s.id));
    return Array.from(selected.keys()).filter((id) => decidable.has(id));
  }, [selected, decidableSuggestions]);
  const pageAllSelected =
    decidableSuggestions.length > 0 && decidableSuggestions.every((s) => selected.has(s.id));

  const toggleSelected = useCallback((suggestion: LocationSuggestion) => {
    setSelected((prev) => {
      const next = new Map(prev);
      if (next.has(suggestion.id)) next.delete(suggestion.id);
      else next.set(suggestion.id, suggestion);
      return next;
    });
  }, []);

  const togglePage = () => {
    setSelected((prev) => {
      const next = new Map(prev);
      if (pageAllSelected) decidableSuggestions.forEach((s) => next.delete(s.id));
      else decidableSuggestions.forEach((s) => next.set(s.id, s));
      return next;
    });
  };

  const runBulk = (action: "confirm" | "reject") => {
    setBulkSummary("");
    bulk.mutate(
      { ids: selectedIds, action },
      {
        onSuccess: (res) => {
          setBulkSummary(
            `${res?.confirmed ?? 0} confirmed, ${res?.rejected ?? 0} rejected` +
              (res?.failed ? `, ${res.failed} failed` : "") +
              ".",
          );
          setSelected(new Map());
          setBulkRejectOpen(false);
        },
      },
    );
  };

  const firstOnPage = total === 0 ? 0 : offset + 1;
  const lastOnPage = offset + suggestions.length;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end gap-3 text-xs">
        <ReviewSortSelect
          id="location-sort"
          value={sort}
          onChange={(next) => changeFilter("sort", next === "delta" ? undefined : next)}
          defaultLabel="Newest first"
        />
        <div>
          <label htmlFor="location-state" className="block text-neutral-400 mb-1">Show</label>
          <select
            id="location-state"
            value={state}
            onChange={(e) => {
              const next = e.target.value;
              changeFilter("state", next === "pending" ? undefined : next);
            }}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
          >
            <option value="pending">Needs review</option>
            <option value="decided">Reviewed</option>
            <option value="all">All</option>
          </select>
        </div>
      </div>

      {!isError && decidableSuggestions.length > 0 && (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 text-xs">
          <label className="flex items-center gap-2 text-neutral-300">
            <input
              type="checkbox"
              checked={pageAllSelected}
              onChange={togglePage}
              className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
            />
            Select this page
          </label>
          {selectedIds.length > 0 && (
            <div className="ml-auto flex items-center gap-2">
              <span className="text-indigo-200">{selectedIds.length} selected</span>
              <button
                type="button"
                onClick={() => setSelected(new Map())}
                className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-300 hover:bg-neutral-700"
              >
                Clear selection
              </button>
              <button
                type="button"
                disabled={bulk.isPending}
                onClick={() => runBulk("confirm")}
                className="rounded bg-emerald-700 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-600 shadow disabled:opacity-50"
              >
                Confirm selected ({selectedIds.length})
              </button>
              <button
                type="button"
                disabled={bulk.isPending}
                onClick={() => setBulkRejectOpen(true)}
                className="rounded bg-neutral-800 px-3 py-1.5 text-xs font-medium text-red-300 hover:bg-neutral-700 border border-red-900/60 disabled:opacity-50"
              >
                Reject selected ({selectedIds.length})
              </button>
            </div>
          )}
        </div>
      )}

      {bulkSummary && <p className="text-xs text-neutral-400">{bulkSummary}</p>}
      {bulk.isError && (
        <p className="text-xs text-red-400">Bulk action failed: {errorMessage(bulk.error)}</p>
      )}

      {isLoading ? (
        <div className="text-neutral-400">Loading…</div>
      ) : isError ? (
        <div className="text-red-400">Failed to load location suggestions.</div>
      ) : suggestions.length === 0 ? (
        <p className="text-neutral-500">
          {state === "pending" ? "No location suggestions awaiting review."
            : state === "decided" ? "No reviewed location suggestions." : "No location suggestions."}
        </p>
      ) : (
        <div className={`space-y-4 ${isFetching && isPlaceholderData ? "opacity-70" : ""}`}>
          {suggestions.map((s) => (
            <LocationSuggestionRow
              key={s.id}
              suggestion={s}
              selected={selected.has(s.id)}
              onToggleSelected={toggleSelected}
            />
          ))}
        </div>
      )}

      {!isLoading && !isError && (
        <div className="mt-4 flex items-center justify-between border-t border-neutral-800 pt-4 text-xs text-neutral-400">
          <div>
            {total} suggestion{total === 1 ? "" : "s"} in the queue
            {suggestions.length > 0 && ` · showing ${firstOnPage}–${lastOnPage}`}
          </div>
          <Pagination
            page={page}
            pageCount={pageCount}
            onPage={setPage}
            disabled={isFetching && isPlaceholderData}
          />
        </div>
      )}

      {bulkRejectOpen && !isError && selectedIds.length > 0 && (
        <ConfirmDialog
          titleId="bulk-reject-location-suggestions-title"
          title={`Reject ${selectedIds.length} Location Suggestion${selectedIds.length === 1 ? "" : "s"}`}
          body={
            <>
              Reject the suggested location for the{" "}
              <strong className="text-neutral-100">{selectedIds.length}</strong> selected clip
              {selectedIds.length === 1 ? "" : "s"}? The clips keep no location.
            </>
          }
          confirmLabel="Reject Selected"
          pendingLabel="Rejecting…"
          isPending={bulk.isPending}
          error={bulk.isError ? bulk.error : undefined}
          errorLabel="Failed to reject location suggestions"
          onConfirm={() => runBulk("reject")}
          onCancel={() => setBulkRejectOpen(false)}
        />
      )}
    </div>
  );
}
