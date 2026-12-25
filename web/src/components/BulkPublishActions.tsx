import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "../api/client";
import type { BulkAssetFilter, PublishAction } from "../api/types";
import { useMe, usePublishStatus } from "../hooks/queries";
import { errorMessage } from "../lib/errorMessage";
import { PUBLISHING_OFF_NOTE } from "../lib/publishText";
import Dialog from "./Dialog";

// The most ids one request takes (internal/httpapi maxBulkNodeIDs).
const MAX_BULK_IDS = 5000;

const LABELS = { publish: "Publish", unpublish: "Unpublish", clear: "Clear publish choice" } as const;
type BulkPublishAction = keyof typeof LABELS & PublishAction;

// BulkPublishActions is the bulk bar's publish, unpublish and clear, for
// admins. A matching selection is paged by the server with afterId.
export default function BulkPublishActions({
  selectAllMatching,
  selectedIds,
  currentFilter,
  count,
  disabledReason,
}: {
  selectAllMatching: boolean;
  selectedIds: number[];
  currentFilter: BulkAssetFilter;
  count: number | undefined;
  disabledReason?: string;
}) {
  const queryClient = useQueryClient();
  const isAdmin = useMe().data?.isAdmin === true;
  const off = usePublishStatus({ enabled: isAdmin }).data?.enabled === false;
  const [action, setAction] = useState<BulkPublishAction | null>(null);
  const [running, setRunning] = useState(false);
  const [result, setResult] = useState<string | null>(null);
  if (!isAdmin) return null;

  const run = async (chosen: BulkPublishAction) => {
    setRunning(true);
    let total = 0;
    let succeeded = 0;
    const batches: number[][] = [];
    for (let i = 0; !selectAllMatching && i < selectedIds.length; i += MAX_BULK_IDS) {
      batches.push(selectedIds.slice(i, i + MAX_BULK_IDS));
    }
    if (selectAllMatching) batches.push([]);
    try {
      for (const ids of batches) {
        let afterId: number | undefined;
        for (;;) {
          const res = await api.setPublishOverrides({
            ...(selectAllMatching ? { filter: currentFilter } : { ids }),
            ...(afterId !== undefined ? { afterId } : {}),
            action: chosen,
          });
          total += res.total;
          succeeded += res.succeeded;
          if (!res.hasMore) break;
          if (!res.nextAfterId || (afterId !== undefined && res.nextAfterId <= afterId)) {
            throw new Error("Bulk publish pagination made no progress.");
          }
          afterId = res.nextAfterId;
        }
      }
      setResult(`Updated ${succeeded} of ${total} asset${total === 1 ? "" : "s"}.`);
    } catch (err) {
      setResult(`${succeeded > 0 ? `Updated ${succeeded}, then failed: ` : "Failed: "}${errorMessage(err)}`);
    } finally {
      setRunning(false);
      for (const key of ["assets", "asset", "asset-publish"]) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
    }
  };

  const close = () => {
    if (running) return;
    setAction(null);
    setResult(null);
  };

  return (
    <>
      {(Object.keys(LABELS) as BulkPublishAction[]).map((kind) => (
        <span key={kind} title={disabledReason}>
          <button
            type="button"
            disabled={Boolean(disabledReason)}
            onClick={() => setAction(kind)}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700 disabled:opacity-40"
          >
            {LABELS[kind]}
          </button>
        </span>
      ))}
      {action && (
        <Dialog title={LABELS[action]} onClose={close} dismissible={!running}>
          <div className="space-y-3 text-xs text-neutral-300">
            {result === null ? (
              <p>
                {LABELS[action]} for {count === undefined ? "all matching assets" : `${count} asset${count === 1 ? "" : "s"}`}.
              </p>
            ) : (
              <p role="status">{result}</p>
            )}
            {off && <p className="text-amber-300">{PUBLISHING_OFF_NOTE}</p>}
            <div className="flex justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={close}
                disabled={running}
                className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-300 hover:bg-neutral-700"
              >
                {result === null ? "Cancel" : "Done"}
              </button>
              {result === null && (
                <button
                  type="button"
                  onClick={() => void run(action)}
                  disabled={running}
                  className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  {running ? "Applying…" : "Confirm"}
                </button>
              )}
            </div>
          </div>
        </Dialog>
      )}
    </>
  );
}
