import { useState } from "react";
import { api } from "../../api/client";
import { useInvalidateEdgeReviewQueries, useResetEdgeReview } from "../../hooks/queries";
import type { RecentDecision } from "./types";
import { errorMessage } from "../../lib/errorMessage";

// RecentlyReviewed lists this session's decisions with an Undo each: the
// reset-review endpoint hands a CONFIRMED/REJECTED edge back to the queue.
// That endpoint is admin-only, so the page renders this only for admins.
// Undo changes the review state only: metadata a confirm already copied
// into the child's file (auto-inherit) stays, and the panel says so.
export function RecentlyReviewed({
  decisions,
  onUndone,
  onDismiss,
}: {
  decisions: RecentDecision[];
  onUndone: (id: number) => void;
  onDismiss: () => void;
}) {
  const reset = useResetEdgeReview();
  const [targetId, setTargetId] = useState<number | null>(null);
  // "Undo all" loops the single-edge endpoint (one actor_audit row each)
  // and refreshes once at the end, like the batch confirm/reject.
  const invalidateEdgeReview = useInvalidateEdgeReviewQueries();
  const [undoingAll, setUndoingAll] = useState(false);
  const [undoAllError, setUndoAllError] = useState("");
  if (decisions.length === 0) return null;

  const undoAll = async () => {
    setUndoingAll(true);
    setUndoAllError("");
    let failed = 0;
    for (const d of decisions) {
      try {
        await api.resetEdgeReview(d.id);
        onUndone(d.id);
      } catch {
        failed++;
      }
    }
    setUndoingAll(false);
    invalidateEdgeReview();
    if (failed > 0) setUndoAllError(`${failed} of ${decisions.length} could not be undone.`);
  };
  return (
    <section
      aria-label="Recently reviewed"
      className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 text-xs space-y-2"
    >
      <div className="flex items-center justify-between">
        <h2 className="font-semibold text-neutral-300 uppercase tracking-wider text-[11px]">Recently reviewed</h2>
        <div className="flex items-center gap-3">
          {undoAllError && <span className="text-red-400">{undoAllError}</span>}
          {decisions.length > 1 && (
            <button
              type="button"
              disabled={undoingAll || reset.isPending}
              onClick={() => void undoAll()}
              className="rounded border border-neutral-700 bg-neutral-800 px-2 py-0.5 text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
            >
              {undoingAll ? "Undoing…" : `Undo all (${decisions.length})`}
            </button>
          )}
          <button type="button" onClick={onDismiss} className="text-neutral-500 hover:text-neutral-300">
            Dismiss
          </button>
        </div>
      </div>
      <p className="text-neutral-500">
        Undo returns an edge to the queue. It does not remove metadata a confirm already copied into the file.
      </p>
      <ul className="max-h-48 space-y-1 overflow-y-auto">
        {decisions.map((d) => (
          <li key={d.id} className="flex items-center justify-between gap-3">
            <span className="truncate text-neutral-300">
              <span className={d.action === "confirm" ? "text-emerald-400" : "text-red-400"}>
                {d.action === "confirm" ? "Confirmed" : "Rejected"}
              </span>{" "}
              edge #{d.id}: {d.summary}
            </span>
            <span className="flex shrink-0 items-center gap-2">
              {reset.isError && targetId === d.id && (
                <span className="text-red-400">Undo failed: {errorMessage(reset.error)}</span>
              )}
              <button
                type="button"
                aria-label={`Undo review of edge #${d.id}`}
                disabled={reset.isPending || undoingAll}
                onClick={() => {
                  reset.reset();
                  setTargetId(d.id);
                  reset.mutate(d.id, { onSuccess: () => onUndone(d.id) });
                }}
                className="rounded border border-neutral-700 bg-neutral-800 px-2 py-0.5 text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
              >
                {reset.isPending && targetId === d.id ? "Undoing…" : "Undo"}
              </button>
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
