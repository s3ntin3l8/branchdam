import { useMemo, useState } from "react";
import { Link } from "react-router";
import type { FaceNameSuggestion, FaceReviewItem } from "../api/types";
import {
  useConfirmFace,
  useFaceNameSuggestions,
  useFaceReview,
  useRejectFace,
  useReviewFaceNameSuggestion,
  useReviewFacesBulk,
} from "../hooks/queries";
import { FaceCrop } from "./faces";

const PAGE_SIZE = 50;

// The audit queue's "Faces" tab: faces face recognition matched to a named
// person with too little certainty to tag the asset on its own. Confirming
// tags the asset; rejecting returns the face to the unnamed faces.
export default function FaceReviewPanel() {
  return (
    <div className="space-y-6">
      <FaceNameSuggestions />
      <FaceMatchReview />
    </div>
  );
}

function FaceMatchReview() {
  const [offset, setOffset] = useState(0);
  const { data, isLoading, isError, isFetching, isPlaceholderData } = useFaceReview(PAGE_SIZE, offset);
  const bulk = useReviewFacesBulk();
  const [selected, setSelected] = useState<Set<number>>(() => new Set());
  const [summary, setSummary] = useState("");

  const items = useMemo(() => data?.items ?? [], [data?.items]);
  const total = data?.total ?? 0;
  // Deciding the last face on a later page empties it: step back to the
  // last page that still has faces instead of showing an empty page.
  const lastPageOffset = Math.max(0, Math.floor((total - 1) / PAGE_SIZE) * PAGE_SIZE);
  if (!isFetching && items.length === 0 && total > 0 && offset > lastPageOffset) {
    setOffset(lastPageOffset);
  }
  // Only faces still in the queue as it stands now are sent.
  const selectedIds = useMemo(() => items.map((i) => i.appearanceId).filter((id) => selected.has(id)), [items, selected]);
  const pageAllSelected = items.length > 0 && items.every((i) => selected.has(i.appearanceId));

  const toggle = (id: number) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  const togglePage = () =>
    setSelected((prev) => {
      const next = new Set(prev);
      for (const i of items) {
        if (pageAllSelected) next.delete(i.appearanceId);
        else next.add(i.appearanceId);
      }
      return next;
    });

  const runBulk = (action: "confirm" | "reject") => {
    setSummary("");
    bulk.mutate(
      { ids: selectedIds, action },
      {
        onSuccess: (res) => {
          const skipped = res?.skipped?.length ?? 0;
          setSummary(
            `${res?.done ?? 0} ${action === "confirm" ? "confirmed" : "rejected"}` +
              (skipped ? `, ${skipped} skipped (no longer awaiting review)` : "") +
              ".",
          );
          setSelected(new Set());
        },
      },
    );
  };

  if (isLoading) return <div className="text-neutral-400">Loading…</div>;
  if (isError) return <div className="text-red-400">Failed to load the faces to review.</div>;

  return (
    <div className="space-y-4">
      {items.length > 0 && (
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
              <span className="text-indigo-300">{selectedIds.length} selected</span>
              <button
                type="button"
                onClick={() => setSelected(new Set())}
                className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-300 hover:bg-neutral-700"
              >
                Clear selection
              </button>
              <button
                type="button"
                disabled={bulk.isPending}
                onClick={() => runBulk("confirm")}
                className="rounded bg-emerald-700 px-3 py-1.5 text-xs font-medium text-white shadow hover:bg-emerald-600 disabled:opacity-50"
              >
                Confirm selected ({selectedIds.length})
              </button>
              <button
                type="button"
                disabled={bulk.isPending}
                onClick={() => runBulk("reject")}
                className="rounded border border-red-900/60 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-red-300 hover:bg-neutral-700 disabled:opacity-50"
              >
                Reject selected ({selectedIds.length})
              </button>
            </div>
          )}
        </div>
      )}

      {summary && <p className="text-xs text-neutral-400">{summary}</p>}
      {bulk.isError && <p className="text-xs text-red-400">Bulk action failed: {String(bulk.error)}</p>}

      {items.length === 0 ? (
        <p className="text-neutral-500">No face matches awaiting review.</p>
      ) : (
        <ul className={`space-y-3 ${isFetching && isPlaceholderData ? "opacity-70" : ""}`}>
          {items.map((item) => (
            <FaceReviewRow
              key={item.appearanceId}
              item={item}
              selected={selected.has(item.appearanceId)}
              onToggle={() => toggle(item.appearanceId)}
            />
          ))}
        </ul>
      )}

      <div className="mt-4 flex items-center justify-between border-t border-neutral-800 pt-4 text-xs text-neutral-400">
        <div>
          {total} face {total === 1 ? "match" : "matches"} awaiting review
          {items.length > 0 && ` · showing ${offset + 1}–${offset + items.length}`}
        </div>
        <div className="flex items-center space-x-2">
          <button
            type="button"
            aria-label="Previous page"
            disabled={offset === 0 || (isFetching && isPlaceholderData)}
            onClick={() => setOffset((o) => Math.max(0, o - PAGE_SIZE))}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
          >
            Previous
          </button>
          <button
            type="button"
            aria-label="Next page"
            disabled={offset + PAGE_SIZE >= total || (isFetching && isPlaceholderData)}
            onClick={() => setOffset((o) => o + PAGE_SIZE)}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
          >
            Next
          </button>
        </div>
      </div>
    </div>
  );
}

function FaceReviewRow({ item, selected, onToggle }: { item: FaceReviewItem; selected: boolean; onToggle: () => void }) {
  const confirm = useConfirmFace();
  const reject = useRejectFace();
  const pending = confirm.isPending || reject.isPending;
  const question = `Is this ${item.name}?`;
  return (
    <li
      data-testid={`face-review-row-${item.appearanceId}`}
      className="flex flex-wrap items-center gap-4 rounded-lg border border-neutral-800 bg-neutral-900 p-3"
    >
      <input
        type="checkbox"
        checked={selected}
        onChange={onToggle}
        aria-label={`Select the face in ${item.fileName}`}
        className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
      />
      <FaceCrop appearanceId={item.appearanceId} className="h-16 w-16" />
      <div className="min-w-0 flex-1 space-y-1">
        <p className="text-sm font-medium text-neutral-100">
          Is this{" "}
          <Link to={`/people/${item.clusterId}`} className="text-indigo-400 underline">
            {item.name}
          </Link>
          ?
        </p>
        <p className="text-xs text-neutral-400">
          {Math.round(item.similarity * 100)}% similar ·{" "}
          <Link to={`/assets/${item.assetId}`} className="underline [overflow-wrap:anywhere]">
            {item.fileName}
          </Link>
        </p>
        {(confirm.isError || reject.isError) && (
          <p role="alert" className="text-xs text-red-400">
            {String(confirm.error ?? reject.error)}
          </p>
        )}
      </div>
      <div className="flex gap-2">
        <button
          type="button"
          disabled={pending}
          onClick={() => confirm.mutate(item.appearanceId)}
          aria-label={`Confirm: ${question} (${item.fileName})`}
          className="rounded bg-emerald-700 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-600 disabled:opacity-50"
        >
          Confirm
        </button>
        <button
          type="button"
          disabled={pending}
          onClick={() => reject.mutate(item.appearanceId)}
          aria-label={`Reject: ${question} (${item.fileName})`}
          className="rounded border border-red-900/60 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-red-300 hover:bg-neutral-700 disabled:opacity-50"
        >
          Reject
        </button>
      </div>
    </li>
  );
}

function FaceNameSuggestions() {
  const [offset, setOffset] = useState(0);
  const { data, isFetching, isPlaceholderData, isError } = useFaceNameSuggestions(PAGE_SIZE, offset);
  if (!isFetching && data?.items.length === 0 && offset > 0) {
    setOffset(offset - PAGE_SIZE);
  }
  if (isError) return <p role="alert" className="text-sm text-red-400">Could not load face name suggestions.</p>;
  if (!data?.items.length) return null;

  return (
    <section aria-labelledby="face-name-suggestions-heading" className="space-y-3" aria-busy={isFetching}>
      <h2 id="face-name-suggestions-heading" className="text-sm font-semibold text-neutral-100">
        Face name suggestions
      </h2>
      <ul className="space-y-3">
        {data.items.map((suggestion) => (
          <FaceNameSuggestionRow key={suggestion.id} suggestion={suggestion} />
        ))}
      </ul>
      {(offset > 0 || data.hasMore) && (
        <div className="flex justify-end gap-2 text-xs">
          <button
            type="button"
            aria-label="Previous page of face name suggestions"
            disabled={offset === 0 || (isFetching && isPlaceholderData)}
            onClick={() => setOffset(offset - PAGE_SIZE)}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40"
          >
            Previous
          </button>
          <button
            type="button"
            aria-label="Next page of face name suggestions"
            disabled={!data.hasMore || (isFetching && isPlaceholderData)}
            onClick={() => setOffset(offset + PAGE_SIZE)}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40"
          >
            Next
          </button>
        </div>
      )}
    </section>
  );
}

function FaceNameSuggestionRow({ suggestion }: { suggestion: FaceNameSuggestion }) {
  const review = useReviewFaceNameSuggestion();
  const { id, appearanceId, name, assetId, fileName, rationale } = suggestion;
  return (
    <li
      data-testid={`face-name-suggestion-row-${id}`}
      className="flex flex-wrap items-center gap-4 rounded-lg border border-neutral-800 bg-neutral-900 p-3"
    >
      <FaceCrop appearanceId={appearanceId} className="h-16 w-16" />
      <div className="min-w-0 flex-1 space-y-1 [overflow-wrap:anywhere]">
        <p className="text-sm font-medium text-neutral-100">Suggested by assistant: {name}</p>
        <Link to={`/assets/${assetId}`} className="text-xs text-neutral-400 underline">
          {fileName}
        </Link>
        {rationale && <p className="text-xs text-neutral-300">{rationale}</p>}
        {review.isError && <p role="alert" className="text-xs text-red-400">{String(review.error)}</p>}
      </div>
      <div className="flex w-full justify-end gap-2 sm:w-auto">
        <button
          type="button"
          disabled={review.isPending}
          onClick={() => review.mutate({ id, action: "accept" })}
          aria-label={`Accept ${name} for the face in ${fileName}`}
          className="rounded bg-emerald-700 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-600 disabled:opacity-50"
        >
          Accept
        </button>
        <button
          type="button"
          disabled={review.isPending}
          onClick={() => review.mutate({ id, action: "dismiss" })}
          aria-label={`Dismiss ${name} for the face in ${fileName}`}
          className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
        >
          Dismiss
        </button>
      </div>
    </li>
  );
}
