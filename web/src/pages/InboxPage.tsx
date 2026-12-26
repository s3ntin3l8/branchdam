import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useAsset, useInbox, useInboxAction, useMe, usePairings } from "../hooks/queries";
import NodePickerModal from "../components/NodePickerModal";
import Thumbnail from "../components/Thumbnail";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { formatBytes } from "../lib/formatBytes";
import { errorMessage } from "../lib/errorMessage";
import type { InboxCandidate, InboxItem, InboxState } from "../api/types";

const DOCS_URL = "https://github.com/s3ntin3l8/branchdam/blob/main/docs/configuration.md#the-inbox";

const TABS: { id: InboxState; slug: string; label: string; empty: string }[] = [
  { id: "HELD", slug: "held", label: "Needs a decision", empty: "No file needs a decision." },
  { id: "WAITING", slug: "waiting", label: "Waiting", empty: "No file is waiting to be processed." },
  { id: "FILED", slug: "filed", label: "Filed", empty: "No file has been filed yet." },
  { id: "FAILED", slug: "failed", label: "Failed", empty: "No file has failed." },
  { id: "DISMISSED", slug: "dismissed", label: "Dismissed", empty: "No file has been dismissed." },
];

// The reason codes of internal/inbox, in plain words.
const REASONS: Record<string, string> = {
  no_match: "No original was found for this file.",
  several_matches: "More than one file could be the original.",
  too_many_candidates: "Too many files could be the original to list them.",
  missing_capture_data: "It names no original and has no capture time and camera to match one by.",
  duplicate_unverified: "The library lists these bytes already, but the archived copy could not be checked.",
  duplicate: "The archive already held this file.",
  edit: "Filed next to its original as an edit.",
  final: "Filed as a final.",
  final_manifest: "A render manifest waiting for its video to be filed.",
  render_missing: "A render manifest whose video is not here.",
  read_error: "The file could not be read.",
  filing_failed: "Filing did not finish, so nothing was filed.",
  remove_failed: "The file is archived, but it could not be removed from the inbox.",
};

const MANIFEST_REASONS = new Set(["final_manifest", "render_missing"]);

const BUTTON =
  "rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-300 hover:bg-neutral-700 disabled:opacity-50";

// The server's video extensions (internal/mediatype.IsVideo): only a video can be a final.
const VIDEO_EXTENSIONS = new Set([
  "mp4", "mov", "m4v", "mkv", "avi", "webm", "wmv", "mts", "m2ts", "ts", "3gp", "flv", "mpg", "mpeg", "lrf",
  "braw", "r3d", "crm", "ari", "mxf",
]);

function isVideoName(name: string): boolean {
  return VIDEO_EXTENSIONS.has(name.slice(name.lastIndexOf(".") + 1).toLowerCase());
}

function Candidate({
  candidate,
  disabled,
  onPick,
}: {
  candidate: InboxCandidate;
  disabled: boolean;
  onPick: () => void;
}) {
  const { data: asset } = useAsset(candidate.nodeId);
  return (
    <li className="flex items-center gap-3 rounded border border-neutral-800 bg-neutral-950/60 p-2">
      <Thumbnail
        assetId={candidate.nodeId}
        thumbState={asset?.thumbState ?? "PENDING"}
        version={asset ? thumbnailVersion(asset) : undefined}
        alt=""
        className="h-12 w-12 shrink-0 rounded object-cover"
      />
      <div className="min-w-0 flex-1">
        <Link to={`/assets/${candidate.nodeId}`} className="block truncate text-sm text-neutral-100 hover:underline">
          {candidate.fileName}
        </Link>
        <div className="truncate text-xs text-neutral-500" title={candidate.filePath}>
          {candidate.filePath}
        </div>
      </div>
      <button
        type="button"
        className={BUTTON}
        disabled={disabled}
        onClick={onPick}
        aria-label={`Use as original: ${candidate.fileName}`}
      >
        Use as original
      </button>
    </li>
  );
}

function ItemCard({ item, device }: { item: InboxItem; device: string }) {
  const action = useInboxAction(item.id);
  const [picking, setPicking] = useState(false);
  const fileAsEdit = (originalId: number) => action.mutate({ type: "file", as: "edit", originalId });

  // A file that is archived but stuck in the inbox cannot be filed again.
  const canFile =
    (item.state === "HELD" || (item.state === "FAILED" && item.reason !== "remove_failed")) &&
    !MANIFEST_REASONS.has(item.reason ?? "");
  const canDismiss = item.state !== "FILED" && item.state !== "DISMISSED";
  const canRetry = item.state === "HELD" || item.state === "FAILED" || item.state === "DISMISSED";
  const reason = item.reason ? (REASONS[item.reason] ?? item.reason) : "";

  return (
    <li className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
      <h2 className="break-all text-sm font-semibold text-neutral-100">{item.fileName}</h2>
      <p className="mt-1 text-xs text-neutral-400">
        {formatBytes(item.sizeBytes)} · {new Date(item.createdAt * 1000).toLocaleString()} · From {device}
      </p>
      {reason && <p className="mt-2 text-sm text-neutral-300">{reason}</p>}
      {item.filedNodeId ? (
        <p className="mt-2 text-sm">
          <Link to={`/assets/${item.filedNodeId}`} className="text-indigo-400 underline">
            Open the asset
          </Link>
        </p>
      ) : null}
      {canFile && item.candidates && item.candidates.length > 0 && (
        <ul className="mt-3 space-y-2" aria-label={`Suggested originals for ${item.fileName}`}>
          {item.candidates.map((candidate) => (
            <Candidate
              key={candidate.nodeId}
              candidate={candidate}
              disabled={action.isPending}
              onPick={() => fileAsEdit(candidate.nodeId)}
            />
          ))}
        </ul>
      )}
      {(canFile || canDismiss || canRetry) && (
        <div className="mt-3 flex flex-wrap gap-2">
          {canFile && (
            <button type="button" className={BUTTON} disabled={action.isPending} onClick={() => setPicking(true)}>
              Search for the original…
            </button>
          )}
          {canFile && isVideoName(item.fileName) && (
            <button
              type="button"
              className={BUTTON}
              disabled={action.isPending}
              onClick={() => action.mutate({ type: "file", as: "final" })}
            >
              This is a final
            </button>
          )}
          {canRetry && (
            <button type="button" className={BUTTON} disabled={action.isPending} onClick={() => action.mutate({ type: "retry" })}>
              Retry
            </button>
          )}
          {canDismiss && (
            <button type="button" className={BUTTON} disabled={action.isPending} onClick={() => action.mutate({ type: "dismiss" })}>
              Dismiss
            </button>
          )}
        </div>
      )}
      {action.isError && (
        <p role="alert" className="mt-2 text-sm text-red-400">
          {errorMessage(action.error)}
        </p>
      )}
      <NodePickerModal
        isOpen={picking}
        onClose={() => setPicking(false)}
        onSelect={(asset) => fileAsEdit(asset.id)}
        title={`Choose the original of ${item.fileName}`}
      />
    </li>
  );
}

export default function InboxPage() {
  const { data: me, isLoading: isMeLoading } = useMe();
  const isAdmin = me?.isAdmin === true;
  const { data, isLoading, error } = useInbox({ enabled: isAdmin });
  const { data: pairings } = usePairings({ enabled: isAdmin });
  const [params, setParams] = useSearchParams();
  const tab = TABS.find((t) => t.slug === params.get("tab")) ?? TABS[0];

  if (isMeLoading) return <div className="p-6 text-neutral-400">Loading inbox…</div>;
  if (!isAdmin) {
    return <div className="p-6 text-neutral-400">The inbox is managed by an administrator.</div>;
  }

  const deviceOf = (item: InboxItem) => {
    if (!item.agentId) return "the inbox folder";
    return pairings?.pairings.find((p) => p.agentId === item.agentId)?.friendlyLabel ?? item.agentId;
  };
  const items = data?.items ?? [];
  const shown = items.filter((item) => item.state === tab.id);

  return (
    <div className="w-full min-w-0 space-y-4 p-6">
      <div>
        <h1 className="text-xl font-semibold text-neutral-100">Inbox</h1>
        <p className="mt-1 text-sm text-neutral-400">
          Finished edits and renders are filed by themselves when exactly one original matches. The rest wait here.
        </p>
      </div>
      {isLoading && <p className="text-sm text-neutral-400">Loading inbox…</p>}
      {error && (
        <p role="alert" className="text-sm text-red-400">
          Failed to load the inbox: {errorMessage(error)}
        </p>
      )}
      {data && !data.configured && (
        <div className="max-w-2xl rounded-lg border border-neutral-800 bg-neutral-900 p-4 text-sm text-neutral-300">
          <h2 className="font-semibold text-neutral-100">No inbox is set up</h2>
          <p className="mt-2">
            Mark one writable storage location of tier <code>TIER1_LOCAL_SCRATCH</code> with <code>inbox: true</code> in{" "}
            <code>config.yaml</code>, then restart the server. Point your editor&apos;s export folder at it.
          </p>
          <p className="mt-2">
            <a href={DOCS_URL} target="_blank" rel="noreferrer" className="text-indigo-400 underline">
              Read how to set up the inbox
            </a>
          </p>
        </div>
      )}
      {data?.configured && (
        <>
          <div className="flex flex-wrap gap-2" role="group" aria-label="Inbox state">
            {TABS.map((t) => (
              <button
                key={t.id}
                type="button"
                aria-pressed={t.id === tab.id}
                onClick={() => setParams(t === TABS[0] ? {} : { tab: t.slug }, { replace: true })}
                className={`rounded px-3 py-1.5 text-sm font-medium ${
                  t.id === tab.id ? "bg-neutral-800 text-neutral-100" : "text-neutral-400 hover:bg-neutral-900"
                }`}
              >
                {t.label} ({items.filter((item) => item.state === t.id).length})
              </button>
            ))}
          </div>
          {shown.length === 0 ? (
            <p className="text-sm text-neutral-400">{tab.empty}</p>
          ) : (
            <ul className="space-y-3">
              {shown.map((item) => (
                <ItemCard key={item.id} item={item} device={deviceOf(item)} />
              ))}
            </ul>
          )}
        </>
      )}
    </div>
  );
}
