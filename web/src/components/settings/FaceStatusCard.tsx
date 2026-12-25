import { useState } from "react";
import { Link } from "react-router";
import ConfirmDialog from "../ConfirmDialog";
import { useFaceStatus, useMe, useRematchFaces, useRescanFaces, useWipeFaces } from "../../hooks/queries";
import type { FaceRematchResult } from "../../api/types";
import { errorMessage } from "../../lib/errorMessage";

// The face recognition status card, next to the registry-rendered Faces
// settings group: whether the engine answers, which model, how the scans
// went and how many faces await review. Rescan and wipe are admin-only
// server-side, so their buttons are only offered to admins.
export default function FaceStatusCard() {
  const { data: status, isLoading, isError } = useFaceStatus();
  const { data: me } = useMe();
  const rescan = useRescanFaces();
  const rematch = useRematchFaces();
  const wipe = useWipeFaces();
  const [wipeOpen, setWipeOpen] = useState(false);
  const [rescanQueued, setRescanQueued] = useState(false);
  const [rematchResult, setRematchResult] = useState<FaceRematchResult | null>(null);

  let engine = "Off";
  let engineClass = "text-neutral-400";
  if (status?.enabled) {
    if (!status.configured) {
      engine = "Not configured (no ML service URL)";
      engineClass = "text-amber-300";
    } else if (status.reachable) {
      engine = "Reachable";
      engineClass = "text-emerald-300";
    } else {
      engine = "Unreachable";
      engineClass = "text-red-300";
    }
  }
  const scans = status?.scans ?? {};

  return (
    <section className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4" aria-labelledby="face-status-heading">
      <h3 id="face-status-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Face recognition status
      </h3>
      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading…</p>
      ) : isError || !status ? (
        <p role="alert" className="text-sm text-red-400">
          Could not load the face recognition status.
        </p>
      ) : (
        <div className="space-y-3 text-sm">
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
            <dt className="text-neutral-400">Engine</dt>
            <dd className={engineClass}>{engine}</dd>
            <dt className="text-neutral-400">Model</dt>
            <dd className="text-neutral-200">{status.model || "—"}</dd>
            <dt className="text-neutral-400">Scanned</dt>
            <dd className="text-neutral-200">
              {scans.DONE ?? 0} done · {status.backlog ?? 0} to do · {scans.SKIPPED ?? 0} skipped · {scans.FAILED ?? 0} failed
            </dd>
            <dt className="text-neutral-400">To review</dt>
            <dd className="text-neutral-200">
              {status.review > 0 ? (
                <Link to="/audit?tab=faces" className="text-indigo-400 hover:underline">
                  {status.review} face{status.review === 1 ? "" : "s"}
                </Link>
              ) : (
                "None"
              )}
            </dd>
          </dl>
          {status.modelMismatch && (
            <p role="alert" className="rounded border border-amber-800 bg-amber-950 px-3 py-2 text-xs text-amber-300">
              Face data from another model exists. Nothing is scanned until all face data is deleted.
            </p>
          )}
          {me?.isAdmin && (
            <div className="space-y-1.5 pt-1">
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  disabled={rescan.isPending}
                  onClick={() => rescan.mutate(undefined, { onSuccess: () => setRescanQueued(true) })}
                  className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
                >
                  {rescan.isPending ? "Queueing…" : "Rescan all"}
                </button>
                <button
                  type="button"
                  disabled={rematch.isPending}
                  onClick={() => rematch.mutate(undefined, { onSuccess: (data) => setRematchResult(data) })}
                  className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
                >
                  {rematch.isPending ? "Re-matching…" : "Re-match faces"}
                </button>
                <button
                  type="button"
                  onClick={() => setWipeOpen(true)}
                  className="rounded border border-red-900/60 bg-neutral-800 px-3 py-1.5 text-xs text-red-300 hover:bg-neutral-700"
                >
                  Delete all face data
                </button>
                {rescanQueued && <span className="text-xs text-neutral-400">Rescan queued.</span>}
                {rescan.isError && <span className="text-xs text-red-400">Rescan failed: {errorMessage(rescan.error)}</span>}
                {rematchResult && (
                  <span className="text-xs text-neutral-400">
                    {rematchResult.assigned} {rematchResult.assigned === 1 ? "face" : "faces"} assigned, {rematchResult.proposed} proposed for review.
                  </span>
                )}
                {rematch.isError && <span className="text-xs text-red-400">Re-match failed: {errorMessage(rematch.error)}</span>}
              </div>
              <p className="text-xs text-neutral-400">
                Rescan re-reads files; re-match only re-sorts the faces already found.
              </p>
            </div>
          )}
        </div>
      )}
      {wipeOpen && (
        <ConfirmDialog
          title="Delete all face data"
          body={
            <>
              Delete every face, crop, fingerprint and person face recognition has found, and the people tags it added.
              Footage and people tags from other sources are not touched. This cannot be undone.
            </>
          }
          confirmLabel="Delete all face data"
          pendingLabel="Deleting…"
          isPending={wipe.isPending}
          error={wipe.isError ? wipe.error : undefined}
          errorLabel="Could not delete the face data"
          onConfirm={() => wipe.mutate(undefined, { onSuccess: () => setWipeOpen(false) })}
          onCancel={() => setWipeOpen(false)}
        />
      )}
    </section>
  );
}
