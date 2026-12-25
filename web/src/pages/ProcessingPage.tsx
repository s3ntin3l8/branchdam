import { useState } from "react";
import { Link } from "react-router";
import {
  useFaceStatus,
  useLLMStatus,
  useMe,
  useOcrStatus,
  useProcessingHashStatus,
  useProcessingFailures,
  useRetryProcessing,
  useSmartSearchStatus,
  useThumbnailStatus,
  useTranscribeStatus,
} from "../hooks/queries";
import type { ProcessingWorker } from "../api/types";
import { PROCESSING_WORKERS, PROCESSING_WORKER_LABELS, processingAttemptsLabel } from "../lib/processing";
import { errorMessage } from "../lib/errorMessage";

const PAGE_SIZE = 50;
// Workers do not all broadcast on SSE as they work, so the page also polls.
const POLL_MS = 10_000;

interface Figures {
  done?: number;
  backlog?: number;
  skipped?: number;
  off: boolean;
}

const buttonClass =
  "rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800";

// useWorkerFigures collects counts and whether each worker is off from
// the same status routes as the Settings cards.
function useWorkerFigures(enabled: boolean) {
  const options = { enabled, refetchInterval: POLL_MS };
  const transcribe = useTranscribeStatus(options);
  const ocr = useOcrStatus(options);
  const smart = useSmartSearchStatus(options);
  const llm = useLLMStatus(options);
  const faces = useFaceStatus(options);
  const thumbs = useThumbnailStatus(options);
  const hashes = useProcessingHashStatus(options);
  const queries = [transcribe, ocr, smart, llm, faces, thumbs, hashes];

  const figures: Partial<Record<ProcessingWorker, Figures>> = {
    transcription: transcribe.data && {
      done: transcribe.data.transcribed,
      backlog: transcribe.data.backlog,
      skipped: transcribe.data.skipped,
      off: transcribe.data.enabled === false,
    },
    ocr: ocr.data && {
      done: ocr.data.scanned,
      backlog: ocr.data.backlog,
      skipped: ocr.data.skipped,
      off: ocr.data.enabled === false,
    },
    smartSearch: smart.data && {
      done: smart.data.indexed,
      backlog: smart.data.backlog,
      skipped: smart.data.skipped,
      off: smart.data.enabled === false,
    },
    faces: faces.data && {
      done: faces.data.scans.DONE ?? 0,
      skipped: faces.data.scans.SKIPPED ?? 0,
      backlog: faces.data.backlog,
      off: faces.data.enabled === false,
    },
    summaries: llm.data && {
      done: llm.data.summarized,
      backlog: llm.data.backlog,
      off: llm.data.enabled === false || llm.data.summariesEnabled === false,
    },
    thumbnails: thumbs.data && {
      done: thumbs.data.thumbnails.ready,
      backlog: thumbs.data.thumbnails.pending,
      skipped: thumbs.data.thumbnails.unsupported,
      off: false,
    },
    previewClips: thumbs.data && {
      done: thumbs.data.previewClips.ready,
      backlog: thumbs.data.previewClips.pending,
      skipped: thumbs.data.previewClips.unsupported,
      off: thumbs.data.previewClipsEnabled === false,
    },
    hashBackfill: hashes.data && {
      done: hashes.data.hashBackfill.done,
      backlog: hashes.data.hashBackfill.backlog,
      off: false,
    },
    rehash: hashes.data && {
      done: hashes.data.rehash.done,
      backlog: hashes.data.rehash.backlog,
      off: false,
    },
  };
  return {
    figures,
    isLoading: queries.some((q) => q.isLoading),
    isError: queries.some((q) => q.isError),
  };
}

export default function ProcessingPage() {
  const { data: me, isLoading: isMeLoading } = useMe();
  const isAdmin = Boolean(me?.isAdmin);
  const [worker, setWorker] = useState<ProcessingWorker | "">("");
  const [page, setPage] = useState(1);

  const { data, isPending, isError, error, isPlaceholderData } = useProcessingFailures(
    { worker: worker || undefined, limit: PAGE_SIZE, offset: (page - 1) * PAGE_SIZE },
    { enabled: isAdmin, refetchInterval: POLL_MS },
  );
  const status = useWorkerFigures(isAdmin);
  const retry = useRetryProcessing();

  const items = data?.items ?? [];
  const total = data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  // A retry or the workers can empty the page being looked at.
  if (data && !isPlaceholderData && page > totalPages) setPage(totalPages);

  if (!isMeLoading && !isAdmin) {
    return (
      <div className="p-6">
        <div className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-8 text-center text-sm text-neutral-400">
          <p className="mb-1 font-medium text-neutral-200">Access Restricted</p>
          <p className="text-xs">Administrator privileges are required to view processing status.</p>
        </div>
      </div>
    );
  }

  const retrying = (w: ProcessingWorker, assetId?: number, eventId?: number) =>
    retry.isPending &&
    retry.variables?.worker === w &&
    retry.variables?.assetId === assetId &&
    retry.variables?.eventId === eventId;

  return (
    <div className="space-y-6 p-6">
      <div>
        <h1 className="text-xl font-semibold text-neutral-100">Processing</h1>
        <p className="mt-0.5 text-xs text-neutral-400">Background processing per worker, and the items that failed.</p>
      </div>

      <section aria-labelledby="processing-workers-heading">
        <h2 id="processing-workers-heading" className="mb-2 text-sm font-medium text-neutral-400">
          Workers
        </h2>
        {status.isError && (
          <p role="alert" className="mb-2 text-xs text-red-400">
            Some worker status figures could not be loaded.
          </p>
        )}
        {/* Scrolls on narrow screens, so it takes focus for keyboard users. */}
        <div
          role="region"
          aria-label="Worker status"
          tabIndex={0}
          className="relative overflow-x-auto"
          data-figures-loading={status.isLoading || undefined}
        >
          <table className="w-full min-w-[560px] text-left text-sm">
            <thead className="border-b border-neutral-800 text-neutral-400">
              <tr>
                <th className="py-2 pr-4">Worker</th>
                <th className="py-2 pr-4 text-right">Done</th>
                <th className="py-2 pr-4 text-right">Backlog</th>
                <th className="py-2 pr-4 text-right">Skipped</th>
                <th className="py-2 pr-4 text-right">Failed</th>
                <th className="py-2">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-900">
              {PROCESSING_WORKERS.map((w) => {
                const failed = data?.counts[w];
                const figures = status.figures[w];
                return (
                  <tr key={w} data-testid={`processing-worker-${w}`}>
                    <th scope="row" className="py-2 pr-4 font-medium text-neutral-200">
                      {PROCESSING_WORKER_LABELS[w]}
                      {figures?.off && (
                        <>
                          {" "}
                          <span className="ml-1 rounded bg-neutral-800 px-1.5 py-0.5 text-xs text-neutral-300">Off</span>
                        </>
                      )}
                      {figures?.off && Boolean(failed) && (
                        <p className="mt-1 max-w-44 text-xs font-normal text-neutral-400">
                          Turn this worker on in Settings to process failed items.
                        </p>
                      )}
                    </th>
                    <td className="py-2 pr-4 text-right text-neutral-300">{figures?.done ?? "—"}</td>
                    <td className="py-2 pr-4 text-right text-neutral-300">{figures?.backlog ?? "—"}</td>
                    <td className="py-2 pr-4 text-right text-neutral-300">{figures?.skipped ?? "—"}</td>
                    <td className={`py-2 pr-4 text-right ${failed ? "font-semibold text-red-400" : "text-neutral-300"}`}>
                      {failed ?? "—"}
                    </td>
                    <td className="py-2 text-right">
                      {failed ? (
                        <button
                          type="button"
                          aria-label={`Retry all failed: ${PROCESSING_WORKER_LABELS[w]}`}
                          onClick={() => retry.mutate({ worker: w })}
                          disabled={retry.isPending}
                          className={buttonClass}
                        >
                          {retrying(w) ? "Retrying…" : "Retry all"}
                        </button>
                      ) : null}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>

      <section aria-labelledby="processing-failures-heading" className="space-y-3">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <h2 id="processing-failures-heading" className="text-sm font-medium text-neutral-400">
            Failed items{data ? ` (${total})` : ""}
          </h2>
          <div className="flex items-center gap-2 text-xs">
            <label htmlFor="processing-worker-filter" className="text-neutral-400">
              Worker
            </label>
            <select
              id="processing-worker-filter"
              value={worker}
              onChange={(e) => {
                setWorker(e.target.value as ProcessingWorker | "");
                setPage(1);
              }}
              className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-200 focus:border-neutral-500 focus:outline-none"
            >
              <option value="">All workers</option>
              {PROCESSING_WORKERS.map((w) => (
                <option key={w} value={w}>
                  {PROCESSING_WORKER_LABELS[w]}
                </option>
              ))}
            </select>
          </div>
        </div>

        {retry.isSuccess && (
          <p role="status" className="text-xs text-neutral-400">
            Re-queued {retry.data.requeued} item{retry.data.requeued === 1 ? "" : "s"}.
          </p>
        )}
        {retry.isError && (
          <p role="alert" className="text-xs text-red-400">
            Retry failed: {errorMessage(retry.error)}
          </p>
        )}

        {/* isPending, not isLoading: the query is disabled until /me says
            admin. A failed refetch keeps the last result on screen. */}
        {isError && (
          <p role="alert" className="text-sm text-red-400">
            Failed to load processing failures: {errorMessage(error)}
          </p>
        )}
        {isPending ? (
          isError ? null : <p className="text-sm text-neutral-400">Loading failed items…</p>
        ) : items.length === 0 ? (
          <p className="rounded-lg border border-neutral-800 bg-neutral-900 p-8 text-center text-sm text-neutral-400">
            {worker ? `No failed ${PROCESSING_WORKER_LABELS[worker]} items.` : "No failed items."}
          </p>
        ) : (
          <>
            <div
              role="region"
              aria-label="Failed items"
              tabIndex={0}
              className="relative overflow-x-auto"
            >
              <table className="w-full min-w-[720px] text-left text-sm">
                <thead className="border-b border-neutral-800 text-neutral-400">
                  <tr>
                    <th className="py-2 pr-4">Item</th>
                    <th className="py-2 pr-4">Worker</th>
                    <th className="py-2 pr-4">Error</th>
                    <th className="py-2 pr-4">Attempts</th>
                    <th className="py-2 pr-4">Last attempt</th>
                    <th className="py-2">
                      <span className="sr-only">Actions</span>
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-neutral-900">
                  {items.map((item) => {
                    const isEvent = item.worker === "agentEvents";
                    const assetId = isEvent ? undefined : item.assetId;
                    const name = isEvent ? `${item.eventType} from ${item.agentId}` : item.path;
                    return (
                      <tr
                        key={`${item.worker}:${item.eventId ?? item.assetId}`}
                        className="align-top hover:bg-neutral-900/50"
                      >
                        <td className="max-w-xs break-all py-2 pr-4 text-xs">
                          {isEvent ? (
                            <span className="text-neutral-200">{name}</span>
                          ) : (
                            <Link to={`/assets/${item.assetId}`} className="text-indigo-400 hover:underline">
                              {name}
                            </Link>
                          )}
                        </td>
                        <td className="whitespace-nowrap py-2 pr-4 text-xs text-neutral-300">
                          {PROCESSING_WORKER_LABELS[item.worker]}
                        </td>
                        <td className="max-w-sm break-words py-2 pr-4 text-xs text-red-400">{item.error}</td>
                        <td className="py-2 pr-4 text-xs text-neutral-300">{processingAttemptsLabel(item)}</td>
                        <td className="whitespace-nowrap py-2 pr-4 font-mono text-xs text-neutral-400">
                          {item.lastAttemptAt === null ? "—" : new Date(item.lastAttemptAt * 1000).toLocaleString()}
                        </td>
                        <td className="py-2 text-right">
                          {item.superseded ? (
                            <span className="text-xs text-neutral-400">Superseded by a later event</span>
                          ) : (
                            <button
                              type="button"
                              aria-label={`Retry ${PROCESSING_WORKER_LABELS[item.worker]} for ${name}`}
                              onClick={() => retry.mutate({ worker: item.worker, assetId, eventId: item.eventId })}
                              disabled={retry.isPending}
                              className={buttonClass}
                            >
                              {retrying(item.worker, assetId, item.eventId) ? "Retrying…" : "Retry"}
                            </button>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            <div className="flex items-center justify-between border-t border-neutral-800 pt-4 text-xs text-neutral-400">
              <div>
                Page {page} of {totalPages}
              </div>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  aria-label="Previous page"
                  disabled={page === 1}
                  onClick={() => setPage((p) => Math.max(1, p - 1))}
                  className={buttonClass}
                >
                  Previous
                </button>
                <button
                  type="button"
                  aria-label="Next page"
                  disabled={page >= totalPages}
                  onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                  className={buttonClass}
                >
                  Next
                </button>
              </div>
            </div>
          </>
        )}
      </section>
    </div>
  );
}
