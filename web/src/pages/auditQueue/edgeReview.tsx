import { useId, useMemo, useState } from "react";
import { Link } from "react-router";
import { api } from "../../api/client";
import ConfirmDialog from "../../components/ConfirmDialog";
import Dialog from "../../components/Dialog";
import NodePickerModal from "../../components/NodePickerModal";
import Thumbnail from "../../components/Thumbnail";
import {
  useConfirmEdge,
  useCreateEdge,
  useInvalidateEdgeReviewQueries,
  useRejectEdge,
} from "../../hooks/queries";
import { captureTimeTitle } from "../../lib/captureTime";
import { formatEvidence, type EvidenceRow } from "../../lib/formatEvidence";
import type { AuditNode, EdgeAuditEntry, ReviewSort } from "../../api/types";
import { edgeSummary, formatTimestamp } from "./formatters";
import { sortFromUrl } from "./sort";
import type { RecentDecision, ReviewAction } from "./types";
import { thumbnailVersion } from "../../lib/thumbnailVersion";
import { errorMessage } from "../../lib/errorMessage";

function EvidenceRows({ rows }: { rows: EvidenceRow[] }) {
  return (
    <dl>
      {rows.map((row) => (
        <div key={row.key} className="flex justify-between gap-2">
          <dt className="text-neutral-500">{row.label}:</dt>
          <dd className="min-w-0 break-all text-right text-neutral-300">{row.value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function EvidencePanel({ evidenceJson }: { evidenceJson?: string }) {
  const headingId = useId();
  const evidence = useMemo(() => formatEvidence(evidenceJson), [evidenceJson]);
  if (evidence.kind === "empty") return null;
  if (evidence.kind === "raw") {
    return <div className="mt-2 break-all font-mono text-xs text-neutral-400">Evidence: {evidence.raw}</div>;
  }
  return (
    // role="group", not <section>: a labelled <section> is a region landmark,
    // and every audit row would add one (up to PAGE_SIZE identical landmarks).
    <div
      role="group"
      aria-labelledby={headingId}
      className="mt-2 rounded bg-neutral-950 p-2 font-mono text-xs text-neutral-400"
    >
      <div id={headingId} className="mb-1 font-semibold text-neutral-500">Evidence:</div>
      {evidence.flat.length > 0 && evidence.groups.length === 0 && <EvidenceRows rows={evidence.flat} />}
      {evidence.flat.length > 0 && evidence.groups.length > 0 && (
        // Mixed payload: give the flat rows their own heading so they line up
        // with the resolver groups instead of sitting at heading level.
        <div role="group" aria-labelledby={`${headingId}-flat`} className="mt-1">
          <div id={`${headingId}-flat`} className="font-semibold text-neutral-400">
            Other signals
          </div>
          <div className="pl-2">
            <EvidenceRows rows={evidence.flat} />
          </div>
        </div>
      )}
      {evidence.groups.map((group, i) => (
        <div
          key={group.key}
          role="group"
          aria-labelledby={`${headingId}-g${i}`}
          className="mt-1"
        >
          <div id={`${headingId}-g${i}`} className="font-semibold text-neutral-400">
            {group.label}
          </div>
          {group.rows.length > 0 ? (
            <div className="pl-2">
              <EvidenceRows rows={group.rows} />
            </div>
          ) : (
            <div className="pl-2 text-neutral-500">No signals recorded</div>
          )}
        </div>
      ))}
    </div>
  );
}

export function NodePanel({
  heading,
  headingClass,
  nodeId,
  node,
}: {
  heading: string;
  headingClass: string;
  nodeId: number;
  node?: AuditNode;
}) {
  const name = node?.fileName || `Node ${nodeId}`;
  return (
    <div className="rounded border border-neutral-800/60 bg-neutral-950/40 p-3">
      <div className={`mb-2 text-xs font-bold uppercase tracking-wider ${headingClass}`}>
        {heading} (Node #{nodeId})
      </div>
      <div className="mb-2 flex items-start gap-3">
        <Link to={`/assets/${nodeId}`} aria-hidden="true" tabIndex={-1} className="shrink-0">
          <Thumbnail
            assetId={nodeId}
            thumbState={node?.thumbState ?? "PENDING"}
            version={thumbnailVersion(node)}
            alt={name}
            className="h-20 w-20 shrink-0 rounded object-cover"
          />
        </Link>
        <div className="min-w-0">
          <Link
            to={`/assets/${nodeId}`}
            className="block truncate text-sm font-semibold text-sky-400 hover:underline"
            title={node?.fileName}
          >
            {name}
          </Link>
          <div className="truncate text-xs text-neutral-500" title={node?.filePath}>
            {node?.filePath || "—"}
          </div>
        </div>
      </div>
      <div className="mt-2 space-y-1 text-xs text-neutral-400">
        <div>
          <span className="text-neutral-500">Captured:</span>{" "}
          <span title={captureTimeTitle(node?.captureUtcOffsetMin)}>
            {formatTimestamp(node?.capturedAtUnix, node?.captureUtcOffsetMin)}
          </span>
        </div>
        <div>
          <span className="text-neutral-500">Camera:</span> {node?.cameraModel || "—"}
        </div>
        <div>
          <span className="text-neutral-500">pHash:</span>{" "}
          {node?.phash ? <code className="font-mono text-neutral-300">{node.phash}</code> : "—"}
        </div>
      </div>
    </div>
  );
}

export function AuditRow({
  entry,
  selected,
  onToggleSelected,
  onReviewed,
}: {
  entry: EdgeAuditEntry;
  selected: boolean;
  onToggleSelected: (entry: EdgeAuditEntry) => void;
  onReviewed: (decision: RecentDecision) => void;
}) {
  const confirm = useConfirmEdge();
  const reject = useRejectEdge();
  const [rejectOpen, setRejectOpen] = useState(false);
  const busy = confirm.isPending || reject.isPending;

  const record = (action: ReviewAction) => onReviewed({ id: entry.id, action, summary: edgeSummary(entry) });

  return (
    <div
      className={`rounded border bg-neutral-900/50 p-4 ${selected ? "border-indigo-600/70" : "border-neutral-800"}`}
      data-testid={`audit-row-${entry.id}`}
    >
      {/* Top Bar: Edge Meta & Action Buttons */}
      <div className="mb-3 flex items-center justify-between border-b border-neutral-800/80 pb-3">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <input
            type="checkbox"
            aria-label={`Select edge #${entry.id}`}
            checked={selected}
            onChange={() => onToggleSelected(entry)}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          <span className="font-semibold text-neutral-200">Edge #{entry.id}</span>
          <span className="rounded bg-indigo-900 px-2 py-0.5 text-xs text-indigo-200 font-medium">
            {entry.relationshipType}
          </span>
          {entry.reviewSource === "assistant" && (
            <span className="rounded bg-violet-900 px-2 py-0.5 text-xs text-violet-200">AI</span>
          )}
          {entry.resolver === "clip_similarity" && (
            <span className="rounded bg-sky-900 px-2 py-0.5 text-xs text-sky-200">visually similar</span>
          )}
          <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-400">
            Tier {entry.tier}
          </span>
          <span className="text-xs text-neutral-400">
            Confidence: <strong className="text-neutral-200">{(entry.confidence * 100).toFixed(0)}%</strong>
          </span>
          <span className="text-xs text-neutral-400">
            Resolver: <code className="text-neutral-300">{entry.resolver}</code>
          </span>
          {entry.parentMissing && (
            <span className="rounded bg-red-900 px-2 py-0.5 text-xs text-red-200">parent missing</span>
          )}
        </div>
        <div className="flex shrink-0 gap-2">
          <button
            type="button"
            disabled={busy}
            onClick={() => confirm.mutate(entry.id, { onSuccess: () => record("confirm") })}
            className="rounded bg-emerald-700 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-600 disabled:opacity-50"
          >
            Confirm
          </button>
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
      </div>

      {confirm.isError && (
        <div className="mb-3 text-xs text-red-400">Failed to confirm edge: {errorMessage(confirm.error)}</div>
      )}

      {/* Side-by-side comparison */}
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <NodePanel heading="Parent" headingClass="text-blue-400" nodeId={entry.sourceNodeId} node={entry.sourceNode} />

        {/* Signals / Deltas / Evidence */}
        <div className="flex flex-col justify-between rounded border border-neutral-800/60 bg-neutral-950/20 p-3">
          <div>
            <div className="mb-2 text-xs font-bold uppercase tracking-wider text-neutral-400">
              Matching Metrics
            </div>
            <div className="space-y-1 text-xs">
              <div className="flex justify-between">
                <span className="text-neutral-500">Timestamp Delta:</span>
                <span className="font-mono font-medium text-neutral-200">
                  {entry.captureDeltaSeconds !== undefined ? `${entry.captureDeltaSeconds}s` : "N/A"}
                </span>
              </div>
              <div className="flex justify-between">
                <span className="text-neutral-500">pHash Distance:</span>
                <span className="font-mono font-medium text-neutral-200">
                  {entry.phashDistance !== undefined ? `${entry.phashDistance} bits` : "N/A"}
                </span>
              </div>
            </div>
          </div>
          <EvidencePanel evidenceJson={entry.evidenceJson} />
        </div>

        <NodePanel heading="Child" headingClass="text-emerald-400" nodeId={entry.targetNodeId} node={entry.targetNode} />
      </div>

      {rejectOpen && (
        <ConfirmDialog
          titleId={`reject-edge-${entry.id}-title`}
          title={`Reject Edge #${entry.id}`}
          body={
            <>
              Reject <strong className="text-neutral-100">{edgeSummary(entry)}</strong>? The edge leaves the queue
              and automated resolvers will not re-propose it. An admin can undo this from{" "}
              <em>Recently reviewed</em> on this page.
            </>
          }
          confirmLabel="Reject Edge"
          pendingLabel="Rejecting…"
          isPending={reject.isPending}
          error={reject.isError ? reject.error : undefined}
          errorLabel="Failed to reject edge"
          onConfirm={() =>
            reject.mutate(entry.id, {
              onSuccess: () => {
                setRejectOpen(false);
                record("reject");
              },
            })
          }
          onCancel={() => setRejectOpen(false)}
        />
      )}
    </div>
  );
}

export function ManualLinkModal({ isOpen, onClose }: { isOpen: boolean; onClose: () => void }) {
  const [sourceId, setSourceId] = useState("");
  const [targetId, setTargetId] = useState("");
  const [relType, setRelType] = useState<EdgeAuditEntry["relationshipType"]>("DERIVED_FROM");
  const [errorMsg, setErrorMsg] = useState("");
  const [isSourcePickerOpen, setIsSourcePickerOpen] = useState(false);
  const [isTargetPickerOpen, setIsTargetPickerOpen] = useState(false);
  const createEdge = useCreateEdge();

  if (!isOpen) return null;

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setErrorMsg("");

    const src = Number(sourceId);
    const tgt = Number(targetId);

    if (!src || Number.isNaN(src) || !tgt || Number.isNaN(tgt)) {
      setErrorMsg("Please enter valid numeric Source and Target Node IDs.");
      return;
    }

    createEdge.mutate(
      { sourceNodeId: src, targetNodeId: tgt, relationshipType: relType },
      {
        onSuccess: () => {
          onClose();
          setSourceId("");
          setTargetId("");
        },
        onError: (err: unknown) => {
          setErrorMsg((err as { message?: string }).message || "Failed to create manual edge");
        },
      }
    );
  };

  return (
    <>
      <Dialog
        title="Manual Link Edge"
        onClose={onClose}
        dismissible={!createEdge.isPending}
        overlayClassName="z-50 bg-black/60 backdrop-blur-xs"
        titleClassName="mb-4 text-lg font-semibold text-neutral-100"
      >
          {errorMsg && (
            <div className="mb-4 rounded bg-red-900 p-3 text-xs text-red-200 border border-red-800">
              {errorMsg}
            </div>
          )}
          <form onSubmit={handleSubmit} className="space-y-4 text-sm">
            <div>
              <label htmlFor="manual-link-source" className="mb-1 block font-medium text-neutral-300">Parent (Source) Node ID</label>
              <div className="flex gap-2">
                <input
                  id="manual-link-source"
                  type="number"
                  value={sourceId}
                  onChange={(e) => setSourceId(e.target.value)}
                  placeholder="e.g. 42"
                  className="w-full rounded border border-neutral-800 bg-neutral-950 px-3 py-2 text-neutral-100 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                  required
                />
                <button
                  type="button"
                  onClick={() => setIsSourcePickerOpen(true)}
                  aria-label="Select Parent Node"
                  className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-3 py-2 text-xs font-medium text-neutral-200 hover:bg-neutral-700 hover:text-neutral-100"
                >
                  Pick Node
                </button>
              </div>
            </div>

            <div>
              <label htmlFor="manual-link-target" className="mb-1 block font-medium text-neutral-300">Child (Target) Node ID</label>
              <div className="flex gap-2">
                <input
                  id="manual-link-target"
                  type="number"
                  value={targetId}
                  onChange={(e) => setTargetId(e.target.value)}
                  placeholder="e.g. 108"
                  className="w-full rounded border border-neutral-800 bg-neutral-950 px-3 py-2 text-neutral-100 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                  required
                />
                <button
                  type="button"
                  onClick={() => setIsTargetPickerOpen(true)}
                  aria-label="Select Target Asset"
                  className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-3 py-2 text-xs font-medium text-neutral-200 hover:bg-neutral-700 hover:text-neutral-100"
                >
                  Pick Node
                </button>
              </div>
            </div>

            <div>
              <label htmlFor="manual-link-relationship" className="mb-1 block font-medium text-neutral-300">Relationship Type</label>
              <select
                id="manual-link-relationship"
                value={relType}
                onChange={(e) => setRelType(e.target.value as EdgeAuditEntry["relationshipType"])}
                aria-describedby={relType === "FRAME_OF" ? "manual-link-frame-hint" : undefined}
                className="w-full rounded border border-neutral-800 bg-neutral-950 px-3 py-2 text-neutral-100 focus:outline-none focus:ring-1 focus:ring-indigo-500"
              >
                <option value="DERIVED_FROM">DERIVED_FROM</option>
                <option value="FINAL_EXPORT">FINAL_EXPORT</option>
                <option value="PROXY_OF">PROXY_OF</option>
                <option value="PROJECT_SIDECAR">PROJECT_SIDECAR</option>
                <option value="DUPLICATE_OF">DUPLICATE_OF</option>
                <option value="FRAME_OF">FRAME_OF</option>
                <option value="USED_IN">USED_IN (clip to film)</option>
              </select>
              {relType === "FRAME_OF" && (
                <p id="manual-link-frame-hint" className="mt-1 text-xs text-neutral-400">
                  Source must be the set&apos;s first frame; target is another frame of that set.
                </p>
              )}
            </div>

            <div className="flex justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={onClose}
                className="rounded bg-neutral-800 px-4 py-2 text-neutral-300 hover:bg-neutral-700"
              >
                Cancel
              </button>
              <button
                type="submit"
                disabled={createEdge.isPending}
                className="rounded bg-indigo-600 px-4 py-2 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {createEdge.isPending ? "Linking…" : "Create Link"}
              </button>
            </div>
          </form>
      </Dialog>

      <NodePickerModal
        isOpen={isSourcePickerOpen}
        onClose={() => setIsSourcePickerOpen(false)}
        onSelect={(asset) => {
          setSourceId(String(asset.id));
        }}
        selectedAssetId={sourceId}
        title="Select Parent (Source) Node"
      />

      <NodePickerModal
        isOpen={isTargetPickerOpen}
        onClose={() => setIsTargetPickerOpen(false)}
        onSelect={(asset) => {
          setTargetId(String(asset.id));
        }}
        selectedAssetId={targetId}
        title="Select Child (Target) Node"
      />
    </>
  );
}

export function BatchConfirmModal({
  action,
  edges,
  onClose,
  onComplete,
}: {
  action: ReviewAction;
  edges: EdgeAuditEntry[];
  onClose: () => void;
  // Called once the run settles, with the ids that succeeded (failed ones
  // stay selected so they can be retried).
  onComplete: (succeeded: EdgeAuditEntry[], failedCount: number) => void;
}) {
  const [running, setRunning] = useState(false);
  const [progress, setProgress] = useState(0);
  const [errorMsg, setErrorMsg] = useState("");
  // The batch calls the API directly and refreshes once at the end: going
  // through useConfirmEdge/useRejectEdge would run the full invalidation
  // fan-out (queue, list, 3 detail keys, unlinked count) after EVERY edge.
  const invalidateEdgeReview = useInvalidateEdgeReviewQueries();

  const handleExecute = async () => {
    setRunning(true);
    setErrorMsg("");
    const succeeded: EdgeAuditEntry[] = [];
    let failed = 0;
    try {
      for (const edge of edges) {
        try {
          if (action === "confirm") {
            await api.confirmEdge(edge.id);
          } else {
            await api.rejectEdge(edge.id);
          }
          succeeded.push(edge);
        } catch {
          failed++;
        }
        setProgress(succeeded.length + failed);
      }
    } finally {
      setRunning(false);
      invalidateEdgeReview();
      if (failed > 0) {
        setErrorMsg(`${failed} of ${edges.length} edges failed to ${action}.`);
      }
      onComplete(succeeded, failed);
    }
  };

  const percent = edges.length > 0 ? Math.round((progress / edges.length) * 100) : 0;
  const verb = action === "confirm" ? "confirm" : "reject";

  return (
    <Dialog
      title={`Batch ${action === "confirm" ? "Confirm" : "Reject"} Edges`}
      onClose={onClose}
      dismissible={!running}
      titleClassName="text-base font-semibold text-neutral-100"
      panelClassName="max-w-md w-full rounded-lg border border-neutral-800 bg-neutral-900 p-6 space-y-4"
    >
        <p className="text-xs text-neutral-300">
          {verb === "confirm" ? "Confirm" : "Reject"} the{" "}
          <strong className="text-neutral-100">{edges.length}</strong> selected edge
          {edges.length === 1 ? "" : "s"}? Only the selected edges are changed, not the rest of the queue. An admin
          can undo each one from <em>Recently reviewed</em> afterwards.
        </p>

        {running && (
          <div className="space-y-1">
            <div className="flex justify-between text-xs text-neutral-400">
              <span>Progress</span>
              <span>{progress} / {edges.length}</span>
            </div>
            <div className="h-1.5 w-full bg-neutral-800 rounded-full overflow-hidden">
              <div
                className={`h-full ${action === "confirm" ? "bg-emerald-500" : "bg-red-500"}`}
                style={{ width: `${percent}%` }}
              />
            </div>
          </div>
        )}

        {errorMsg && (
          <p className="text-xs text-red-400">{errorMsg}</p>
        )}

        <div className="flex justify-end gap-2 pt-2">
          <button
            type="button"
            disabled={running}
            onClick={onClose}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
          >
            {errorMsg ? "Close" : "Cancel"}
          </button>
          {!errorMsg && (
            <button
              type="button"
              disabled={running || edges.length === 0}
              onClick={handleExecute}
              className={`rounded px-3 py-1.5 text-xs font-medium disabled:opacity-50 ${
                action === "confirm"
                  ? "bg-emerald-600 text-white hover:bg-emerald-500"
                  : "bg-red-600 text-white hover:bg-red-500"
              }`}
            >
              {running ? "Processing…" : action === "confirm" ? "Confirm Selected" : "Reject Selected"}
            </button>
          )}
        </div>
    </Dialog>
  );
}

// The review queues' sort select. The default order is per panel: "Confidence"
// for the edge queues, "Closest in time" for location suggestions, whose
// confidence option is relabelled via defaultLabel ("Newest first") because
// those proposals carry no confidence. "Closest in time" lists the pairs
// captured nearest each other first, so the likeliest matches can be confirmed
// first. The choice lives in the URL (?sort=delta|confidence); a panel's own
// default is the absent-param state.
export function ReviewSortSelect({
  id,
  value,
  onChange,
  defaultLabel = "Confidence",
}: {
  id: string;
  value: ReviewSort;
  onChange: (sort: ReviewSort) => void;
  // What the "confidence" value is called. Location suggestions have no
  // confidence: that order is simply the newest proposal first.
  defaultLabel?: string;
}) {
  return (
    <div>
      <label htmlFor={id} className="block text-neutral-400 mb-1">Sort</label>
      <select
        id={id}
        value={value}
        onChange={(e) => onChange(sortFromUrl(e.target.value))}
        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
      >
        <option value="confidence">{defaultLabel}</option>
        <option value="delta">Closest in time</option>
      </select>
    </div>
  );
}
