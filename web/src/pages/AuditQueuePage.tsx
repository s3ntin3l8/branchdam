import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { captureTimeTitle, formatCaptureTime } from "../lib/captureTime";
import { formatRelativeCapture } from "../lib/locationSuggestion";
import { Link, useSearchParams } from "react-router";
import {
  useAuditQueue,
  useBulkLocationSuggestions,
  useConfirmEdge,
  useConfirmLocationSuggestion,
  useCreateEdge,
  useInvalidateEdgeReviewQueries,
  useLocationSuggestions,
  useMe,
  useRejectEdge,
  useRejectLocationSuggestion,
  useResetEdgeReview,
} from "../hooks/queries";
import { api } from "../api/client";
import Thumbnail from "../components/Thumbnail";
import NodePickerModal from "../components/NodePickerModal";
import Dialog from "../components/Dialog";
import ConfirmDialog from "../components/ConfirmDialog";
import FaceReviewPanel from "../components/FaceReviewPanel";
import Pagination from "../components/Pagination";
import { usePageParam } from "../hooks/usePageParam";
import type {
  AuditNode,
  AuditQueueParams,
  EdgeAuditEntry,
  LocationSuggestion,
  LocationSuggestionNode,
  ReviewSort,
} from "../api/types";
import { formatEvidence, type EvidenceRow } from "../lib/formatEvidence";

const PAGE_SIZE = 50;
// "Select all matching" pulls the filtered queue in pages of this size and
// stops at SELECT_ALL_CAP edges, so one click can't queue an unbounded batch.
const SELECT_ALL_PAGE_SIZE = 500;
const SELECT_ALL_CAP = 1000;
// How many recent decisions keep an Undo button -- at least a full
// "select all matching" batch, so every edge of a batch stays undoable.
const RECENT_LIMIT = SELECT_ALL_CAP;

const RELATIONSHIP_TYPES: {
  value: EdgeAuditEntry["relationshipType"];
  label: string;
}[] = [
  { value: "DERIVED_FROM", label: "Derived From" },
  { value: "FINAL_EXPORT", label: "Final Export" },
  { value: "PROXY_OF", label: "Proxy Of" },
  { value: "PROJECT_SIDECAR", label: "Project Sidecar" },
  { value: "DUPLICATE_OF", label: "Duplicate Of" },
  { value: "FRAME_OF", label: "Frame Of" },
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

type ReviewAction = "confirm" | "reject";

// A decision made on this page this session, kept so it can be undone
// (POST /edges/{id}/reset-review) after the edge has left the queue.
interface RecentDecision {
  id: number;
  action: ReviewAction;
  summary: string;
}

function edgeSummary(entry: EdgeAuditEntry): string {
  const src = entry.sourceNode?.fileName || `Node ${entry.sourceNodeId}`;
  const tgt = entry.targetNode?.fileName || `Node ${entry.targetNodeId}`;
  return `${src} -> ${tgt} (${entry.relationshipType})`;
}

// A node with a capture offset shows the local time at the place of capture
// plus its UTC offset; one without shows the browser zone.
function formatTimestamp(unix?: number, offsetMin?: number): string {
  if (!unix) return "—";
  return formatCaptureTime(unix, offsetMin);
}

// formatCaptureDelta renders the capture-time gap between a GPS-less clip
// and the basis clip its location was taken from ("10 min apart").
function formatCaptureDelta(seconds?: number): string {
  if (seconds === undefined || seconds === null) return "unknown time apart";
  const abs = Math.abs(seconds);
  if (abs < 60) return `${abs}s apart`;
  const minutes = Math.round(abs / 60);
  if (minutes < 60) return `${minutes} min apart`;
  return `${Math.round(minutes / 60)} h apart`;
}

// The suggested point's place names; both may be empty when the point
// resolved to no place.
function formatPlace(suggestion: LocationSuggestion): string {
  const place = [suggestion.city, suggestion.country]
    .filter(Boolean)
    .join(", ");
  return place || "Unknown place";
}

function EvidenceRows({ rows }: { rows: EvidenceRow[] }) {
  return (
    <dl>
      {rows.map((row) => (
        <div key={row.key} className="flex justify-between gap-2">
          <dt className="text-neutral-500">{row.label}:</dt>
          <dd className="min-w-0 break-all text-right text-neutral-300">
            {row.value}
          </dd>
        </div>
      ))}
    </dl>
  );
}

function EvidencePanel({ evidenceJson }: { evidenceJson?: string }) {
  const headingId = useId();
  const evidence = useMemo(() => formatEvidence(evidenceJson), [evidenceJson]);
  if (evidence.kind === "empty") return null;
  if (evidence.kind === "raw") {
    return (
      <div className="mt-2 break-all font-mono text-xs text-neutral-400">
        Evidence: {evidence.raw}
      </div>
    );
  }
  return (
    // role="group", not <section>: a labelled <section> is a region landmark,
    // and every audit row would add one (up to PAGE_SIZE identical landmarks).
    <div
      role="group"
      aria-labelledby={headingId}
      className="mt-2 rounded bg-neutral-950 p-2 font-mono text-xs text-neutral-400"
    >
      <div id={headingId} className="mb-1 font-semibold text-neutral-500">
        Evidence:
      </div>
      {evidence.flat.length > 0 && evidence.groups.length === 0 && (
        <EvidenceRows rows={evidence.flat} />
      )}
      {evidence.flat.length > 0 && evidence.groups.length > 0 && (
        // Mixed payload: give the flat rows their own heading so they line up
        // with the resolver groups instead of sitting at heading level.
        <div
          role="group"
          aria-labelledby={`${headingId}-flat`}
          className="mt-1"
        >
          <div
            id={`${headingId}-flat`}
            className="font-semibold text-neutral-400"
          >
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
          <div
            id={`${headingId}-g${i}`}
            className="font-semibold text-neutral-400"
          >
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

function NodePanel({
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
      <div
        className={`mb-2 text-xs font-bold uppercase tracking-wider ${headingClass}`}
      >
        {heading} (Node #{nodeId})
      </div>
      <div className="mb-2 flex items-start gap-3">
        <Link
          to={`/assets/${nodeId}`}
          aria-hidden="true"
          tabIndex={-1}
          className="shrink-0"
        >
          <Thumbnail
            assetId={nodeId}
            thumbState={node?.thumbState ?? "PENDING"}
            version={node?.thumbUpdatedAt?.toString()}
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
          <div
            className="truncate text-xs text-neutral-500"
            title={node?.filePath}
          >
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
          <span className="text-neutral-500">Camera:</span>{" "}
          {node?.cameraModel || "—"}
        </div>
        <div>
          <span className="text-neutral-500">pHash:</span>{" "}
          {node?.phash ? (
            <code className="font-mono text-neutral-300">{node.phash}</code>
          ) : (
            "—"
          )}
        </div>
      </div>
    </div>
  );
}

function AuditRow({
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

  const record = (action: ReviewAction) =>
    onReviewed({ id: entry.id, action, summary: edgeSummary(entry) });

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
          <span className="font-semibold text-neutral-200">
            Edge #{entry.id}
          </span>
          <span className="rounded bg-indigo-900 px-2 py-0.5 text-xs text-indigo-200 font-medium">
            {entry.relationshipType}
          </span>
          {entry.reviewSource === "assistant" && (
            <span className="rounded bg-violet-900 px-2 py-0.5 text-xs text-violet-200">
              AI
            </span>
          )}
          {entry.resolver === "clip_similarity" && (
            <span className="rounded bg-sky-900 px-2 py-0.5 text-xs text-sky-200">
              visually similar
            </span>
          )}
          <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-400">
            Tier {entry.tier}
          </span>
          <span className="text-xs text-neutral-400">
            Confidence:{" "}
            <strong className="text-neutral-200">
              {(entry.confidence * 100).toFixed(0)}%
            </strong>
          </span>
          <span className="text-xs text-neutral-400">
            Resolver: <code className="text-neutral-300">{entry.resolver}</code>
          </span>
          {entry.parentMissing && (
            <span className="rounded bg-red-900 px-2 py-0.5 text-xs text-red-200">
              parent missing
            </span>
          )}
        </div>
        <div className="flex shrink-0 gap-2">
          <button
            type="button"
            disabled={busy}
            onClick={() =>
              confirm.mutate(entry.id, { onSuccess: () => record("confirm") })
            }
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
        <div className="mb-3 text-xs text-red-400">
          Failed to confirm edge: {String(confirm.error)}
        </div>
      )}

      {/* Side-by-side comparison */}
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <NodePanel
          heading="Parent"
          headingClass="text-blue-400"
          nodeId={entry.sourceNodeId}
          node={entry.sourceNode}
        />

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
                  {entry.captureDeltaSeconds !== undefined
                    ? `${entry.captureDeltaSeconds}s`
                    : "N/A"}
                </span>
              </div>
              <div className="flex justify-between">
                <span className="text-neutral-500">pHash Distance:</span>
                <span className="font-mono font-medium text-neutral-200">
                  {entry.phashDistance !== undefined
                    ? `${entry.phashDistance} bits`
                    : "N/A"}
                </span>
              </div>
            </div>
          </div>
          <EvidencePanel evidenceJson={entry.evidenceJson} />
        </div>

        <NodePanel
          heading="Child"
          headingClass="text-emerald-400"
          nodeId={entry.targetNodeId}
          node={entry.targetNode}
        />
      </div>

      {rejectOpen && (
        <ConfirmDialog
          titleId={`reject-edge-${entry.id}-title`}
          title={`Reject Edge #${entry.id}`}
          body={
            <>
              Reject{" "}
              <strong className="text-neutral-100">{edgeSummary(entry)}</strong>
              ? The edge leaves the queue and automated resolvers will not
              re-propose it. An admin can undo this from{" "}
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
      <div
        className={`mb-2 text-xs font-bold uppercase tracking-wider ${headingClass}`}
      >
        {heading} (Node #{nodeId})
      </div>
      <div className="mb-2 flex items-start gap-3">
        <Link
          to={`/assets/${nodeId}`}
          aria-hidden="true"
          tabIndex={-1}
          className="shrink-0"
        >
          <Thumbnail
            assetId={nodeId}
            thumbState={node.thumbState}
            version={node.thumbUpdatedAt?.toString()}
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
          <div
            className="truncate text-xs text-neutral-500"
            title={node.filePath}
          >
            {node.filePath || "—"}
          </div>
        </div>
      </div>
      {footer && (
        <div className="mt-2 space-y-1 text-xs text-neutral-400">{footer}</div>
      )}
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
          <span className="font-semibold text-neutral-200">
            Suggestion #{suggestion.id}
          </span>
          <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-400">
            {state}
          </span>
          {suggestion.frameSet && pending && (
            <span
              className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300"
              title="Confirming this location also locates every frame of the set."
            >
              {suggestion.frameSet.kind} · {suggestion.frameSet.frameCount}{" "}
              frames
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
                onClick={() =>
                  confirm.mutate(
                    { id: suggestion.id },
                    { onSuccess: () => setDecided("CONFIRMED") },
                  )
                }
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
          Failed to confirm location suggestion: {String(confirm.error)}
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
                <span
                  title={captureTimeTitle(suggestion.node.captureUtcOffsetMin)}
                >
                  {formatTimestamp(
                    suggestion.node.capturedAtUnix,
                    suggestion.node.captureUtcOffsetMin,
                  )}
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
                <span className="text-right font-medium text-neutral-200">
                  {formatPlace(suggestion)}
                </span>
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
            <div className="text-xs font-bold uppercase tracking-wider text-neutral-400">
              Estimated between
            </div>
            {(
              [
                {
                  heading: "Shot before",
                  node: suggestion.basisNode,
                  side: "before",
                },
                {
                  heading: "Shot after",
                  node: suggestion.basisAfterNode,
                  side: "after",
                },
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
                        {formatTimestamp(
                          node.capturedAtUnix,
                          node.captureUtcOffsetMin,
                        )}
                      </span>
                    </div>
                    <div>
                      {formatRelativeCapture(
                        suggestion.node.capturedAtUnix,
                        node.capturedAtUnix,
                        side,
                      )}
                    </div>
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
                  <span
                    title={captureTimeTitle(
                      suggestion.basisNode.captureUtcOffsetMin,
                    )}
                  >
                    {formatTimestamp(
                      suggestion.basisNode.capturedAtUnix,
                      suggestion.basisNode.captureUtcOffsetMin,
                    )}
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
              Reject the suggested location for{" "}
              <strong className="text-neutral-100">{fileName}</strong> (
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

// RecentlyReviewed lists this session's decisions with an Undo each: the
// reset-review endpoint hands a CONFIRMED/REJECTED edge back to the queue.
// That endpoint is admin-only, so the page renders this only for admins.
// Undo changes the review state only: metadata a confirm already copied
// into the child's file (auto-inherit) stays, and the panel says so.
function RecentlyReviewed({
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
    if (failed > 0)
      setUndoAllError(`${failed} of ${decisions.length} could not be undone.`);
  };
  return (
    <section
      aria-label="Recently reviewed"
      className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 text-xs space-y-2"
    >
      <div className="flex items-center justify-between">
        <h2 className="font-semibold text-neutral-300 uppercase tracking-wider text-[11px]">
          Recently reviewed
        </h2>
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
          <button
            type="button"
            onClick={onDismiss}
            className="text-neutral-500 hover:text-neutral-300"
          >
            Dismiss
          </button>
        </div>
      </div>
      <p className="text-neutral-500">
        Undo returns an edge to the queue. It does not remove metadata a confirm
        already copied into the file.
      </p>
      <ul className="max-h-48 space-y-1 overflow-y-auto">
        {decisions.map((d) => (
          <li key={d.id} className="flex items-center justify-between gap-3">
            <span className="truncate text-neutral-300">
              <span
                className={
                  d.action === "confirm" ? "text-emerald-400" : "text-red-400"
                }
              >
                {d.action === "confirm" ? "Confirmed" : "Rejected"}
              </span>{" "}
              edge #{d.id}: {d.summary}
            </span>
            <span className="flex shrink-0 items-center gap-2">
              {reset.isError && targetId === d.id && (
                <span className="text-red-400">
                  Undo failed: {String(reset.error)}
                </span>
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

function ManualLinkModal({
  isOpen,
  onClose,
}: {
  isOpen: boolean;
  onClose: () => void;
}) {
  const [sourceId, setSourceId] = useState("");
  const [targetId, setTargetId] = useState("");
  const [relType, setRelType] =
    useState<EdgeAuditEntry["relationshipType"]>("DERIVED_FROM");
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
          setErrorMsg(
            (err as { message?: string }).message ||
              "Failed to create manual edge",
          );
        },
      },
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
            <label
              htmlFor="manual-link-source"
              className="mb-1 block font-medium text-neutral-300"
            >
              Parent (Source) Node ID
            </label>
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
            <label
              htmlFor="manual-link-target"
              className="mb-1 block font-medium text-neutral-300"
            >
              Child (Target) Node ID
            </label>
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
            <label
              htmlFor="manual-link-relationship"
              className="mb-1 block font-medium text-neutral-300"
            >
              Relationship Type
            </label>
            <select
              id="manual-link-relationship"
              value={relType}
              onChange={(e) =>
                setRelType(e.target.value as EdgeAuditEntry["relationshipType"])
              }
              aria-describedby={
                relType === "FRAME_OF" ? "manual-link-frame-hint" : undefined
              }
              className="w-full rounded border border-neutral-800 bg-neutral-950 px-3 py-2 text-neutral-100 focus:outline-none focus:ring-1 focus:ring-indigo-500"
            >
              <option value="DERIVED_FROM">DERIVED_FROM</option>
              <option value="FINAL_EXPORT">FINAL_EXPORT</option>
              <option value="PROXY_OF">PROXY_OF</option>
              <option value="PROJECT_SIDECAR">PROJECT_SIDECAR</option>
              <option value="DUPLICATE_OF">DUPLICATE_OF</option>
              <option value="FRAME_OF">FRAME_OF</option>
            </select>
            {relType === "FRAME_OF" && (
              <p
                id="manual-link-frame-hint"
                className="mt-1 text-xs text-neutral-400"
              >
                Source must be the set&apos;s first frame; target is another
                frame of that set.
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

function BatchConfirmModal({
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

  const percent =
    edges.length > 0 ? Math.round((progress / edges.length) * 100) : 0;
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
        <strong className="text-neutral-100">{edges.length}</strong> selected
        edge
        {edges.length === 1 ? "" : "s"}? Only the selected edges are changed,
        not the rest of the queue. An admin can undo each one from{" "}
        <em>Recently reviewed</em> afterwards.
      </p>

      {running && (
        <div className="space-y-1">
          <div className="flex justify-between text-xs text-neutral-400">
            <span>Progress</span>
            <span>
              {progress} / {edges.length}
            </span>
          </div>
          <div className="h-1.5 w-full bg-neutral-800 rounded-full overflow-hidden">
            <div
              className={`h-full ${action === "confirm" ? "bg-emerald-500" : "bg-red-500"}`}
              style={{ width: `${percent}%` }}
            />
          </div>
        </div>
      )}

      {errorMsg && <p className="text-xs text-red-400">{errorMsg}</p>}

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
            {running
              ? "Processing…"
              : action === "confirm"
                ? "Confirm Selected"
                : "Reject Selected"}
          </button>
        )}
      </div>
    </Dialog>
  );
}

// LocationSuggestionsPanel lists the backend's location proposals: a
// GPS-less clip, the point proposed for it and the clip that point came
// from. A person confirms (the location is written onto the clip) or
// rejects each one; a selection can be decided in bulk.
// The review queues' sort select. "Confidence" is the default order; "Closest
// in time" lists the pairs captured nearest each other first, so the likeliest
// matches can be confirmed first. The choice lives in the URL (?sort=delta).
function sortFromUrl(param: string | null): ReviewSort {
  return param === "delta" ? "delta" : "confidence";
}

function ReviewSortSelect({
  id,
  value,
  onChange,
}: {
  id: string;
  value: ReviewSort;
  onChange: (sort: ReviewSort) => void;
}) {
  return (
    <div>
      <label htmlFor={id} className="block text-neutral-400 mb-1">
        Sort
      </label>
      <select
        id={id}
        value={value}
        onChange={(e) => onChange(sortFromUrl(e.target.value))}
        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
      >
        <option value="confidence">Confidence</option>
        <option value="delta">Closest in time</option>
      </select>
    </div>
  );
}

function LocationSuggestionsPanel() {
  const [searchParams, setSearchParams] = useSearchParams();
  const sort = sortFromUrl(searchParams.get("sort"));
  const [page, setPage] = usePageParam();
  const offset = (page - 1) * PAGE_SIZE;
  const changeSort = (next: ReviewSort) => {
    const params = new URLSearchParams(searchParams);
    if (next === "confidence") params.delete("sort");
    else params.set("sort", next);
    // A new order starts again from the first page.
    params.delete("page");
    setSearchParams(params, { replace: true });
  };
  const { data, isLoading, isError, isFetching, isPlaceholderData } =
    useLocationSuggestions({
      limit: PAGE_SIZE,
      offset,
      sort: sort === "delta" ? sort : undefined,
    });
  const [selected, setSelected] = useState<Map<number, LocationSuggestion>>(
    () => new Map(),
  );
  const bulk = useBulkLocationSuggestions();
  const [bulkRejectOpen, setBulkRejectOpen] = useState(false);
  const [bulkSummary, setBulkSummary] = useState("");

  const suggestions = useMemo(
    () => data?.suggestions ?? [],
    [data?.suggestions],
  );
  const total = data?.total ?? 0;
  const pageCount = Math.ceil(total / PAGE_SIZE);
  // Deciding the last items of the last page empties it: step back to the
  // last page that still has suggestions instead of showing an empty page.
  const pastEnd =
    !isFetching && suggestions.length === 0 && total > 0 && page > pageCount;
  useEffect(() => {
    if (pastEnd) setPage(pageCount, { replace: true });
  }, [pastEnd, pageCount, setPage]);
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
    decidableSuggestions.length > 0 &&
    decidableSuggestions.every((s) => selected.has(s.id));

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
      if (pageAllSelected)
        decidableSuggestions.forEach((s) => next.delete(s.id));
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

  if (isLoading) return <div className="text-neutral-400">Loading…</div>;
  if (isError)
    return (
      <div className="text-red-400">Failed to load location suggestions.</div>
    );

  const firstOnPage = total === 0 ? 0 : offset + 1;
  const lastOnPage = offset + suggestions.length;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end gap-3 text-xs">
        <ReviewSortSelect
          id="location-sort"
          value={sort}
          onChange={changeSort}
        />
      </div>

      {decidableSuggestions.length > 0 && (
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
              <span className="text-indigo-200">
                {selectedIds.length} selected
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
        <p className="text-xs text-red-400">
          Bulk action failed: {String(bulk.error)}
        </p>
      )}

      {suggestions.length === 0 ? (
        <p className="text-neutral-500">
          No location suggestions awaiting review.
        </p>
      ) : (
        <div
          className={`space-y-4 ${isFetching && isPlaceholderData ? "opacity-70" : ""}`}
        >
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

      {bulkRejectOpen && (
        <ConfirmDialog
          titleId="bulk-reject-location-suggestions-title"
          title={`Reject ${selectedIds.length} Location Suggestion${selectedIds.length === 1 ? "" : "s"}`}
          body={
            <>
              Reject the suggested location for the{" "}
              <strong className="text-neutral-100">{selectedIds.length}</strong>{" "}
              selected clip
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
  const [activeTab, setActiveTab] = useState<AuditTab>(() =>
    tabFromUrl(tabParam),
  );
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
  const handleTabKeyDown = (
    e: KeyboardEvent<HTMLButtonElement>,
    index: number,
  ) => {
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
  const minConfFilter =
    minConfParam && minConfNum > 0 && minConfNum <= 1 ? minConfParam : "";
  const reviewSourceParam = searchParams.get("reviewSource") || "";
  const reviewSourceFilter =
    reviewSourceParam === "assistant" ? "assistant" : "";
  const sortFilter = sortFromUrl(searchParams.get("sort"));
  const hasActiveFilters = Boolean(
    tierFilter ||
    resolverFilter ||
    relFilter ||
    minConfFilter ||
    reviewSourceFilter,
  );

  // Offset paging by page number (?page=). An old ?trail= / ?beforeId=
  // link (keyset cursors) is no longer a position: it opens page 1 and the
  // param is dropped (see the effect below).
  const [page, setPage] = usePageParam();
  const offset = (page - 1) * PAGE_SIZE;
  const hasLegacyCursor =
    searchParams.has("trail") || searchParams.has("beforeId");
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

  const filterParams = useMemo<
    Omit<AuditQueueParams, "limit" | "beforeId" | "offset">
  >(
    () => ({
      tier: tierFilter ? Number(tierFilter) : undefined,
      resolver: resolverFilter || undefined,
      relationshipType: relFilter || undefined,
      minConfidence: minConfFilter ? Number(minConfFilter) : undefined,
      reviewSource: reviewSourceFilter || undefined,
      sort: sortFilter === "delta" ? sortFilter : undefined,
    }),
    [
      tierFilter,
      resolverFilter,
      relFilter,
      minConfFilter,
      reviewSourceFilter,
      sortFilter,
    ],
  );
  const { data, isLoading, isError, isFetching, isPlaceholderData } =
    useAuditQueue({ limit: PAGE_SIZE, offset, ...filterParams });
  const [isModalOpen, setIsModalOpen] = useState(false);
  const [batchAction, setBatchAction] = useState<ReviewAction | null>(null);

  const entries = useMemo(() => data?.entries ?? [], [data?.entries]);
  const total = data?.total ?? 0;
  const pageCount = Math.ceil(total / PAGE_SIZE);

  const resolvers = useMemo(() => {
    const fromServer =
      data?.resolvers ?? Array.from(new Set(entries.map((e) => e.resolver)));
    // Keep a URL-selected resolver selectable even if it has since drained.
    const all = new Set(fromServer);
    if (resolverFilter) all.add(resolverFilter);
    return Array.from(all).sort();
  }, [data?.resolvers, entries, resolverFilter]);

  // Selection spans pages within one filter set (so a batch can cover
  // more than the loaded page) and is cleared when the filters change --
  // a selection made under other filters would no longer be what the
  // batch buttons claim.
  const [selected, setSelected] = useState<Map<number, EdgeAuditEntry>>(
    () => new Map(),
  );
  const filterKey = JSON.stringify(filterParams);
  const [prevFilterKey, setPrevFilterKey] = useState(filterKey);
  if (filterKey !== prevFilterKey) {
    setPrevFilterKey(filterKey);
    setSelected(new Map());
  }
  const selectedEdges = useMemo(
    () => Array.from(selected.values()),
    [selected],
  );
  const pageAllSelected =
    entries.length > 0 && entries.every((e) => selected.has(e.id));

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
      setSelectAllError(err instanceof Error ? err.message : String(err));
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
      return [...decisions, ...prev.filter((d) => !ids.has(d.id))].slice(
        0,
        RECENT_LIMIT,
      );
    });
    setSelected((prev) => {
      if (!decisions.some((d) => prev.has(d.id))) return prev;
      const next = new Map(prev);
      decisions.forEach((d) => next.delete(d.id));
      return next;
    });
  }, []);
  const onReviewed = useCallback(
    (d: RecentDecision) => recordDecisions([d]),
    [recordDecisions],
  );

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
  const pastEnd =
    activeTab === "edges" &&
    !isFetching &&
    !isLoading &&
    !isError &&
    entries.length === 0 &&
    page > 1;
  useEffect(() => {
    if (pastEnd) setPage(Math.max(1, pageCount), { replace: true });
  }, [pastEnd, pageCount, setPage]);

  if (isLoading) return <div className="p-6 text-neutral-400">Loading…</div>;
  if (isError)
    return (
      <div className="p-6 text-red-400">Failed to load the audit queue.</div>
    );

  const firstOnPage = offset + 1;

  return (
    <div ref={topRef} className="p-6 space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">
            Audit Queue
          </h1>
          <p className="text-sm text-neutral-400">
            Review edge resolution candidates or manually link assets.
          </p>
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
      <div
        role="tablist"
        aria-label="Audit queue"
        className="flex border-b border-neutral-800"
      >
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

      <div
        role="tabpanel"
        id={panelId(activeTab)}
        aria-labelledby={tabId(activeTab)}
        className="space-y-6"
      >
        {activeTab === "edges" ? (
          <>
            {me?.isAdmin && (
              <RecentlyReviewed
                decisions={recent}
                onUndone={(id) =>
                  setRecent((prev) => prev.filter((d) => d.id !== id))
                }
                onDismiss={() => setRecent([])}
              />
            )}

            <div className="flex flex-wrap items-end gap-3 text-xs">
              <ReviewSortSelect
                id="edge-sort"
                value={sortFilter}
                onChange={(sort) =>
                  updateFilters({ sort: sort === "confidence" ? "" : sort })
                }
              />
            </div>

            {(entries.length > 0 || hasActiveFilters) && (
              <div className="space-y-3 rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 text-xs">
                <div className="flex flex-wrap items-end gap-3">
                  <div>
                    <label
                      htmlFor="tier-filter"
                      className="block text-neutral-400 mb-1"
                    >
                      Tier
                    </label>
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
                    <label
                      htmlFor="resolver-filter"
                      className="block text-neutral-400 mb-1"
                    >
                      Resolver
                    </label>
                    <select
                      id="resolver-filter"
                      value={resolverFilter}
                      onChange={(e) =>
                        updateFilters({ resolver: e.target.value })
                      }
                      className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                    >
                      <option value="">All Resolvers</option>
                      {resolvers.map((r) => (
                        <option key={r} value={r}>
                          {r}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div>
                    <label
                      htmlFor="relationship-filter"
                      className="block text-neutral-400 mb-1"
                    >
                      Relationship
                    </label>
                    <select
                      id="relationship-filter"
                      value={relFilter}
                      onChange={(e) =>
                        updateFilters({ relationshipType: e.target.value })
                      }
                      className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                    >
                      <option value="">All Relationships</option>
                      {RELATIONSHIP_TYPES.map((r) => (
                        <option key={r.value} value={r.value}>
                          {r.label}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div>
                    <label
                      htmlFor="min-confidence-filter"
                      className="block text-neutral-400 mb-1"
                    >
                      Min confidence
                    </label>
                    <select
                      id="min-confidence-filter"
                      value={minConfFilter}
                      onChange={(e) =>
                        updateFilters({ minConfidence: e.target.value })
                      }
                      className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                    >
                      <option value="">Any</option>
                      {MIN_CONFIDENCE_OPTIONS.map((v) => (
                        <option
                          key={v}
                          value={v}
                        >{`≥ ${Math.round(Number(v) * 100)}%`}</option>
                      ))}
                    </select>
                  </div>

                  <div>
                    <label
                      htmlFor="review-source-filter"
                      className="block text-neutral-400 mb-1"
                    >
                      Reviewed by
                    </label>
                    <select
                      id="review-source-filter"
                      value={reviewSourceFilter}
                      onChange={(e) =>
                        updateFilters({ reviewSource: e.target.value })
                      }
                      className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none"
                    >
                      <option value="">Needs review</option>
                      <option value="assistant">Assistant-reviewed</option>
                    </select>
                  </div>

                  {hasActiveFilters && (
                    <button
                      type="button"
                      onClick={() =>
                        updateFilters({
                          tier: "",
                          resolver: "",
                          relationshipType: "",
                          minConfidence: "",
                          reviewSource: "",
                        })
                      }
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
                    {total > entries.length &&
                      selected.size < Math.min(total, SELECT_ALL_CAP) && (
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
                    {selectAllError && (
                      <span className="text-red-400">
                        Could not select all: {selectAllError}
                      </span>
                    )}
                    {selected.size > 0 && (
                      <div className="ml-auto flex items-center gap-2">
                        <span className="text-indigo-200">
                          {selected.size} selected
                          {hasActiveFilters ? " (filtered)" : ""}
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
                  <button
                    type="button"
                    onClick={() => goToPage(1)}
                    className="text-sky-400 hover:underline"
                  >
                    Back to the first page
                  </button>
                </p>
              ) : (
                <p className="text-neutral-500">
                  Nothing needs review right now.
                </p>
              )
            ) : (
              <>
                <div
                  className={`space-y-4 ${isFetching && isPlaceholderData ? "opacity-70" : ""}`}
                >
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
                    {total} item{total === 1 ? "" : "s"} awaiting review
                    {hasActiveFilters ? " (filtered)" : ""}
                    {" · "}showing {firstOnPage}–
                    {firstOnPage + entries.length - 1}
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

      <ManualLinkModal
        isOpen={isModalOpen}
        onClose={() => setIsModalOpen(false)}
      />

      {batchAction && (
        <BatchConfirmModal
          action={batchAction}
          edges={selectedEdges}
          onClose={() => setBatchAction(null)}
          onComplete={(succeeded, failedCount) => {
            recordDecisions(
              succeeded.map((e) => ({
                id: e.id,
                action: batchAction,
                summary: edgeSummary(e),
              })),
            );
            if (failedCount === 0) setBatchAction(null);
          }}
        />
      )}
    </div>
  );
}
