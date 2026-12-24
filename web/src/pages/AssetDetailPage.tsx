import { useCallback, useRef, useState } from "react";
import { useParams, useSearchParams, Link } from "react-router";
import {
  useAsset,
  useAssetLineage,
  useAssetMetadata,
  useAssetSyncStatus,
  useConfig,
  useMe,
  usePairings,
  useTrashAsset,
  useInheritMetadata,
  usePreviewInheritMetadata,
  usePruneCache,
  useRestoreAsset,
  useRetrySync,
  useSimilarAssets,
  useSmartSearchStatus,
  useStorageLocations,
} from "../hooks/queries";
import AssetGraphCanvas from "../components/AssetGraphCanvas";
import AssetCaptureTime from "../components/AssetCaptureTime";
import AssetCatalogEdits from "../components/AssetCatalogEdits";
import AssetMediaPreview from "../components/AssetMediaPreview";
import FrameSetPreview from "../components/FrameSetPreview";
import ConfirmDialog from "../components/ConfirmDialog";
import ListStepper from "../components/ListStepper";
import Thumbnail from "../components/Thumbnail";
import AssetEnrichmentStatus from "../components/AssetEnrichmentStatus";
import AssetPeoplePanel from "../components/AssetPeoplePanel";
import AssetCompanionsPanel from "../components/AssetCompanionsPanel";
import AssetProcessingPanel from "../components/AssetProcessingPanel";
import AssetFieldsPanel from "../components/AssetFieldsPanel";
import AssetLocationPanel from "../components/AssetLocationPanel";
import AssetTagsPanel from "../components/AssetTagsPanel";
import AddToCollectionButton from "../components/AddToCollectionButton";
import { AssetQualityBadge, AssetQualityBreakdown } from "../components/AssetQuality";
import type { Asset, InheritMetadataResponse, MetadataConflict } from "../api/types";
import { formatBytes } from "../lib/formatBytes";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { parseKeywords, summarizeFileMetadata } from "../lib/fileMetadata";
import { summarizeVideoProduction } from "../lib/videoMetadata";
import { storedAssetsPath } from "../lib/assetView";

// identityTags are the two tags Plan (internal/metadata) always emits
// regardless of whether there was anything to inherit -- excluded from the
// "N tag(s) inherited" count so re-running against an already-fully-tagged
// child (or one with no eligible parent field at all) doesn't read as
// having inherited something.
const identityTags = new Set(["XMP-dc:Identifier", "XMP-xmpMM:DerivedFrom"]);

// AssetInheritMetadataControl backs POST /api/v1/assets/{id}/inherit-metadata
// (#54). The endpoint rewrites the child's file in place, so the button no
// longer fires it directly: it first asks for a ?dryRun=1 plan (same
// server-side eligibility checks, nothing written), shows the operator the
// exact tags and the parent they come from, and only writes on Confirm.
// Eligibility failures (no resolved parent, read-only location, ...) come
// back from the dry run with the server's own 409/422 message, surfaced
// as-is rather than re-derived client-side.
function AssetInheritMetadataControl({ asset }: { asset: Asset }) {
  const previewInherit = usePreviewInheritMetadata();
  const inheritMetadata = useInheritMetadata();
  const [plan, setPlan] = useState<InheritMetadataResponse | null>(null);
  const [message, setMessage] = useState<string | null>(null);

  const handlePreview = () => {
    setMessage(null);
    inheritMetadata.reset();
    previewInherit.mutate(asset.id, {
      onSuccess: (data) => {
        if (Object.keys(data.inherited).length === 0) {
          setMessage("Nothing new to inherit.");
          return;
        }
        setPlan(data);
      },
    });
  };

  const handleConfirm = () => {
    inheritMetadata.mutate(asset.id, {
      onSuccess: (data) => {
        setPlan(null);
        const count = Object.keys(data.inherited).filter((tag) => !identityTags.has(tag)).length;
        setMessage(count > 0 ? `Inherited ${count} tag${count === 1 ? "" : "s"}.` : "Nothing new to inherit.");
      },
    });
  };

  const plannedTags = plan ? Object.entries(plan.inherited).sort(([a], [b]) => a.localeCompare(b)) : [];

  return (
    <span className="flex items-center gap-2 text-xs">
      {previewInherit.isError && (
        <span className="text-red-400">Cannot inherit: {String(previewInherit.error)}</span>
      )}
      {message && <span className="text-neutral-400">{message}</span>}
      <button
        type="button"
        onClick={handlePreview}
        disabled={previewInherit.isPending || inheritMetadata.isPending}
        className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
      >
        {previewInherit.isPending ? "Checking…" : "Inherit Metadata"}
      </button>
      {plan && (
        <ConfirmDialog
          titleId="inherit-metadata-title"
          title="Inherit Metadata"
          body={
            <div className="space-y-3">
              <p>
                This rewrites <strong className="text-amber-300">{asset.fileName}</strong> in place, writing these
                tags
                {plan.parentFileName ? (
                  <>
                    {" "}
                    from <strong className="text-neutral-100">{plan.parentFileName}</strong>
                  </>
                ) : null}
                :
              </p>
              <table className="w-full text-left font-mono text-[11px]" aria-label="Tags to be written">
                <thead className="text-neutral-500">
                  <tr>
                    <th className="pr-3 font-normal">Tag</th>
                    <th className="font-normal">Value</th>
                  </tr>
                </thead>
                <tbody>
                  {plannedTags.map(([tag, value]) => (
                    <tr key={tag}>
                      <td className="pr-3 align-top text-neutral-400">{tag}</td>
                      <td className="break-all text-neutral-200">{value}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          }
          confirmLabel="Write Tags"
          pendingLabel="Writing…"
          isPending={inheritMetadata.isPending}
          error={inheritMetadata.isError ? inheritMetadata.error : undefined}
          errorLabel="Inherit failed"
          onConfirm={handleConfirm}
          onCancel={() => setPlan(null)}
        />
      )}
    </span>
  );
}

function Field({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="grid grid-cols-3 gap-2 py-1 text-sm">
      <dt className="text-neutral-500">{label}</dt>
      <dd className="col-span-2 break-all font-mono text-neutral-200">{value ?? "—"}</dd>
    </div>
  );
}

// AssetPruneControl is the per-asset counterpart to StorageHealthPage's
// location-level purge control: same dry-run-then-confirm flow, narrowed
// to this one node via nodeIds. A plan that comes back empty means the
// asset isn't eligible (no verified Tier-3 ancestor, or not yet past its
// location's TTL) -- reported as a message, not an error, since "not
// eligible" is an expected outcome, not a failure.
//
// Renders nothing at all for an asset on a non-prunable location (the
// common case: any Tier-2/3 asset), mirroring StorageHealthPage's own
// loc.prunable gate rather than showing a button that always resolves to
// "Not eligible" -- the Asset DTO carries no tier/prunable field of its
// own, so this cross-references the already-fetched storage-locations
// list instead of adding one.
function AssetPruneControl({ asset }: { asset: Asset }) {
  const { data: locationsData } = useStorageLocations();
  const location = locationsData?.locations.find((l) => l.id === asset.storageLocationId);

  const [checked, setChecked] = useState<"eligible" | "ineligible" | null>(null);
  // null = not attempted; otherwise the actual outcome for THIS asset's
  // candidate, not just "the request succeeded" -- Execute re-verifies
  // eligibility right before deleting, so a 200 response can still report
  // purged=false (e.g. the Tier-3 master went MISSING between the dry-run
  // and this click), which must not be shown as "Cache purged."
  const [purgeResult, setPurgeResult] = useState<{ purged: boolean; gone?: boolean; error?: string } | null>(null);
  const pruneCache = usePruneCache();

  // Storage locations are always fetched at app startup elsewhere, so this
  // is normally already cached; while genuinely unresolved (location ===
  // undefined, not yet loaded) the control stays hidden rather than
  // flashing a button that would immediately turn out to be ineligible.
  if (!location?.prunable) {
    return null;
  }

  const checkEligibility = () => {
    setPurgeResult(null);
    pruneCache.mutate(
      { storageLocationId: asset.storageLocationId, nodeIds: [asset.id] },
      { onSuccess: (res) => setChecked(res.candidates.length > 0 ? "eligible" : "ineligible") },
    );
  };

  const confirmPurge = () => {
    pruneCache.mutate(
      { storageLocationId: asset.storageLocationId, nodeIds: [asset.id], execute: true },
      {
        onSuccess: (res) => {
          setChecked(null);
          const outcome = res.candidates.find((c) => c.nodeId === asset.id);
          setPurgeResult(outcome ?? { purged: false });
        },
      },
    );
  };

  if (purgeResult) {
    if (purgeResult.gone) {
      return <span className="text-xs text-neutral-400">Cache file was already gone.</span>;
    }
    return purgeResult.purged ? (
      <span className="text-xs text-neutral-400">Cache purged.</span>
    ) : (
      <span className="text-xs text-red-400">
        Purge failed{purgeResult.error ? `: ${purgeResult.error}` : ""}.{" "}
        <button type="button" onClick={() => setPurgeResult(null)} className="underline hover:text-red-300">
          Dismiss
        </button>
      </span>
    );
  }

  if (checked === "ineligible") {
    return (
      <span className="text-xs text-neutral-500">
        Not eligible for pruning.{" "}
        <button type="button" onClick={() => setChecked(null)} className="underline hover:text-neutral-300">
          Dismiss
        </button>
      </span>
    );
  }

  if (checked === "eligible") {
    return (
      <span className="flex items-center gap-2 text-xs">
        {pruneCache.isError && <span className="text-red-400">Purge failed: {String(pruneCache.error)}</span>}
        <button
          type="button"
          onClick={confirmPurge}
          disabled={pruneCache.isPending}
          className="rounded bg-red-900 px-2 py-1 text-red-200 hover:bg-red-800 disabled:opacity-50"
        >
          {pruneCache.isPending ? "Purging…" : "Confirm Purge"}
        </button>
        <button
          type="button"
          onClick={() => setChecked(null)}
          className="rounded bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700"
        >
          Cancel
        </button>
      </span>
    );
  }

  return (
    <span>
      {pruneCache.isError && <span className="mr-2 text-xs text-red-400">Check failed: {String(pruneCache.error)}</span>}
      <button
        type="button"
        onClick={checkEligibility}
        disabled={pruneCache.isPending}
        className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
      >
        {pruneCache.isPending ? "Checking…" : "Purge Cache"}
      </button>
    </span>
  );
}

function TrashAssetDialog({
  asset,
  trashAsset,
  onClose,
}: {
  asset: Asset;
  trashAsset: ReturnType<typeof useTrashAsset>;
  onClose: () => void;
}) {
  const frameSet = asset.frameSet;
  const config = useConfig();
  const me = useMe();
  // The pairings list is admin-only, so other users never see the choice.
  const isAdmin = me.data?.isAdmin === true;
  const pairings = usePairings({ enabled: isAdmin });
  const hasDevices = isAdmin && (pairings.data?.pairings ?? []).some((p) => !p.revokedAtUnix);
  // null until the user ticks or unticks it: the box follows the server
  // default, which may arrive after the dialog opens.
  const [choice, setChoice] = useState<boolean | null>(null);
  const removeFromDevices = choice ?? config.data?.trash?.removeFromDevicesDefault ?? false;

  return (
    <ConfirmDialog
      titleId="trash-asset-title"
      title={frameSet ? `Trash all ${frameSet.frameCount} frames?` : "Trash Asset"}
      body={
        <>
          {frameSet && `This is the first frame of a ${frameSet.kind}: the whole set is trashed together. `}
          Move <strong className="text-amber-300">{asset.fileName}</strong> to <code className="text-amber-300">.trash/</code>?
          The master file and any linked Tier-2 export copies will be removed from their original locations.
          The media node is marked <code className="text-amber-300">TRASHED</code> and the bytes are auto-purged after 30 days unless restored.
          {hasDevices && (
            <label className="mt-3 flex items-start gap-2 text-neutral-200">
              <input
                type="checkbox"
                className="mt-0.5"
                checked={removeFromDevices}
                onChange={(e) => setChoice(e.target.checked)}
              />
              <span>
                Also remove from my devices
                <span className="block text-neutral-400">
                  Phones ask before deleting. The desktop app removes only its local edit copy.
                </span>
              </span>
            </label>
          )}
        </>
      }
      confirmLabel="Confirm Trash"
      pendingLabel="Trashing…"
      isPending={trashAsset.isPending}
      error={trashAsset.isError ? trashAsset.error : undefined}
      errorLabel="Failed to trash"
      onConfirm={() => {
        trashAsset.mutate(
          hasDevices
            ? { id: asset.id, keepExports: false, removeFromDevices }
            : { id: asset.id, keepExports: false },
          { onSuccess: onClose },
        );
      }}
      onCancel={onClose}
    />
  );
}

function AssetDeleteControl({ asset }: { asset: Asset }) {
  const [trashOpen, setTrashOpen] = useState(false);
  const [freeUpOpen, setFreeUpOpen] = useState(false);
  const trashAsset = useTrashAsset();
  const restoreAsset = useRestoreAsset();
  // Trash and restore take a set's frames along with its first frame.
  const frameSet = asset.frameSet;

  if (asset.lifecycleState === "ARCHIVED" || asset.lifecycleState === "TRASHED") {
    if (asset.supersededBy) {
      return (
        <div className="flex items-center gap-2">
          <span className="rounded border border-neutral-700 bg-neutral-800/80 px-2.5 py-1 text-xs text-neutral-400">
            {asset.lifecycleState === "ARCHIVED" ? "Archived (Superseded)" : "Trashed (Superseded)"}
          </span>
          <Link
            to={`/assets/${asset.supersededBy}`}
            className="rounded border border-neutral-700 bg-neutral-800/80 px-2.5 py-1 text-xs font-medium text-neutral-300 hover:bg-neutral-700"
          >
            View Successor (Asset #{asset.supersededBy})
          </Link>
        </div>
      );
    }
    if (asset.purged) {
      return (
        <span className="rounded border border-neutral-700 bg-neutral-800/80 px-2.5 py-1 text-xs text-neutral-400">
          Permanently deleted
        </span>
      );
    }
    const label = asset.lifecycleState === "ARCHIVED" ? "Archived" : "Trashed";
    const spanClass =
      asset.lifecycleState === "ARCHIVED"
        ? "rounded border border-neutral-700 bg-neutral-800/80 px-2.5 py-1 text-xs text-neutral-400"
        : "rounded border border-orange-800/80 bg-orange-950/60 px-2.5 py-1 text-xs text-orange-300";
    return (
      <div className="flex items-center gap-2">
        <span className={spanClass}>{label}</span>
        <button
          type="button"
          onClick={() => restoreAsset.mutate(asset.id)}
          disabled={restoreAsset.isPending}
          className="rounded border border-emerald-800/80 bg-emerald-950/60 px-2.5 py-1 text-xs font-medium text-emerald-300 hover:bg-emerald-900/60 disabled:opacity-50"
        >
          {restoreAsset.isPending
            ? "Restoring…"
            : frameSet && asset.lifecycleState === "TRASHED"
              ? `Restore all ${frameSet.frameCount} frames`
              : "Restore Asset"}
        </button>
        {restoreAsset.isError && (
          <span className="text-xs text-red-400">
            Failed to restore: {restoreAsset.error instanceof Error ? restoreAsset.error.message : String(restoreAsset.error)}
          </span>
        )}
      </div>
    );
  }

  // A MISSING asset's file is already gone from its recorded path (the
  // scanner couldn't find it), so there is nothing for Trash or Free Up
  // Space to move into .trash/ -- offering them would only produce a
  // server error, or worse, read as "this will free space". The row is
  // kept (invariant 1) and recovers on its own if the file reappears.
  if (asset.lifecycleState === "MISSING") {
    return (
      <span
        className="rounded border border-amber-800/80 bg-amber-950/60 px-2.5 py-1 text-xs text-amber-300"
        title="The file was not found at its recorded path on the last scan. It is kept in the catalog and relinked if it reappears."
      >
        Missing on disk
      </span>
    );
  }

  return (
    <div className="flex flex-wrap items-center gap-2">
      <button
        type="button"
        onClick={() => setTrashOpen(true)}
        disabled={trashAsset.isPending}
        className="rounded border border-red-800/80 bg-red-950/60 px-2.5 py-1 text-xs font-medium text-red-300 hover:bg-red-900/60 disabled:opacity-50"
      >
        Trash
      </button>
      <button
        type="button"
        onClick={() => setFreeUpOpen(true)}
        disabled={trashAsset.isPending}
        className="rounded border border-amber-800/80 bg-amber-950/60 px-2.5 py-1 text-xs font-medium text-amber-300 hover:bg-amber-900/60 disabled:opacity-50"
        title="Trash the master file but keep Tier-2 export copies on disk."
      >
        Free Up Space
      </button>

      {trashOpen && (
        <TrashAssetDialog
          asset={asset}
          trashAsset={trashAsset}
          onClose={() => setTrashOpen(false)}
        />
      )}

      {freeUpOpen && (
        <ConfirmDialog
          titleId="free-up-space-title"
          title="Free Up Space"
          body={
            <>
              {frameSet && `This moves all ${frameSet.frameCount} frames of the ${frameSet.kind}. `}
              Move <strong className="text-amber-300">{asset.fileName}</strong> to <code className="text-amber-300">.trash/</code> but keep any Tier-2 export copies on disk?
              The master file is removed from the archive; cloud galleries are left untouched. Auto-purged after 30 days unless restored.
            </>
          }
          confirmLabel="Confirm Free Up Space"
          pendingLabel="Trashing…"
          isPending={trashAsset.isPending}
          error={trashAsset.isError ? trashAsset.error : undefined}
          errorLabel="Failed to trash"
          onConfirm={() => {
            trashAsset.mutate(
              { id: asset.id, keepExports: true },
              { onSuccess: () => setFreeUpOpen(false) },
            );
          }}
          onCancel={() => setFreeUpOpen(false)}
        />
      )}
    </div>
  );
}

const conflictLabels: Record<string, string> = {
  rating: "Rating",
  label: "Colour label",
  keywords: "Keywords",
  title: "Title",
  description: "Description",
  captureTime: "Capture time",
  gps: "GPS",
};

function MetadataConflictWarning({ conflicts }: { conflicts: MetadataConflict[] }) {
  if (conflicts.length === 0) return null;

  return (
    <details className="mb-3 text-xs">
      <summary className="w-fit cursor-pointer rounded-full border border-amber-800/60 bg-amber-950 px-2.5 py-1 font-medium text-amber-300">
        {conflicts.length} {conflicts.length === 1 ? "metadata conflict" : "metadata conflicts"}
      </summary>
      <ul className="mt-2 w-fit space-y-3 rounded border border-neutral-800 bg-neutral-900 p-3">
        {conflicts.map(({ key, embedded, sidecar }) => (
          <li key={key} className="break-words">
            <p className="mb-1 font-medium text-neutral-200">{conflictLabels[key] ?? key}</p>
            <dl className="grid gap-x-3 gap-y-1 [grid-template-columns:auto_minmax(0,1fr)]">
              <dt className="text-neutral-400">Embedded</dt>
              <dd className="text-neutral-200">{key === "keywords" ? parseKeywords(embedded).join(", ") : embedded}</dd>
              <dt className="text-neutral-400">{key === "captureTime" ? "Sidecar" : "Sidecar (used)"}</dt>
              <dd className="text-neutral-200">{key === "keywords" ? parseKeywords(sidecar).join(", ") : sidecar}</dd>
            </dl>
          </li>
        ))}
      </ul>
    </details>
  );
}

function AssetMetadataInspector({ assetId, conflicts }: { assetId: number; conflicts: MetadataConflict[] }) {
  const { data, isLoading, isError } = useAssetMetadata(assetId);
  const [filter, setFilter] = useState("");
  const metadata = data?.metadata.filter((m) =>
    m.source !== "internal" ||
    (!m.key.startsWith("internal:conflict:") && !m.key.startsWith("internal:conflict-sidecar:"))
  ) ?? [];
  const summary = summarizeFileMetadata(metadata);
  const hasSummary = summary.rating !== null || summary.label !== "" || summary.keywords.length > 0;
  const production = summarizeVideoProduction(metadata);

  const filtered = filter.trim()
    ? metadata.filter((m) =>
        m.key.toLowerCase().includes(filter.toLowerCase()) ||
        m.value.toLowerCase().includes(filter.toLowerCase()) ||
        m.source.toLowerCase().includes(filter.toLowerCase())
      )
    : metadata;

  return (
    <section>
      <AssetQualityBreakdown metadata={metadata} />
      <div className="mb-2 flex items-center justify-between">
        <h2 className="text-sm font-medium text-neutral-400">
          Extracted Tags & EXIF ({metadata.length})
        </h2>
        {metadata.length > 0 && (
          <input
            type="search"
            aria-label="Filter tags"
            placeholder="Filter tags…"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            className="rounded border border-neutral-800 bg-neutral-900 px-2 py-1 text-xs text-neutral-200 placeholder:text-neutral-500 focus:outline-none focus:border-neutral-600"
          />
        )}
      </div>

      {hasSummary && (
        // The file's own rating, colour label and keywords, each linking to
        // the asset list filtered by it.
        <div className="mb-2 flex flex-wrap items-center gap-2 text-xs" aria-label="Embedded rating, label and keywords">
          {summary.rating !== null && (
            <Link
              to={summary.rating > 0 ? `/assets?minRating=${summary.rating}` : "/assets"}
              className="rounded border border-neutral-700 px-2 py-0.5 text-amber-300 hover:border-neutral-500"
              title={summary.rating < 0 ? "Rejected" : `${summary.rating} of 5 stars`}
            >
              {summary.rating < 0 ? "Rejected" : summary.rating === 0 ? "No stars" : "★".repeat(summary.rating)}
            </Link>
          )}
          {summary.label && (
            <Link
              to={`/assets?label=${encodeURIComponent(summary.label)}`}
              className="rounded border border-neutral-700 px-2 py-0.5 text-neutral-200 hover:border-neutral-500"
            >
              Label: {summary.label}
            </Link>
          )}
          {summary.keywords.map((kw) => (
            <Link
              key={kw}
              to={`/assets?q=${encodeURIComponent(kw)}`}
              className="rounded-full border border-neutral-700 bg-neutral-900 px-2.5 py-0.5 text-neutral-300 hover:border-neutral-500"
            >
              {kw}
            </Link>
          ))}
        </div>
      )}

      {production.length > 0 && (
        // Frame rate, timecode, HDR and the reel/scene/take naming a video
        // was recorded with (#741), ahead of the raw rows they come from.
        <dl
          className="mb-2 grid grid-cols-[max-content_1fr] gap-x-3 gap-y-0.5 rounded border border-neutral-800 bg-neutral-900/50 px-3 py-2 text-xs"
          aria-label="Video production"
        >
          {production.map((f) => (
            <div key={f.label} className="contents">
              <dt className="text-neutral-500">{f.label}</dt>
              <dd className="font-mono text-neutral-200">
                {f.href ? (
                  <Link to={f.href} className="underline decoration-neutral-600 underline-offset-2 hover:decoration-neutral-300">
                    {f.value}
                  </Link>
                ) : (
                  f.value
                )}
              </dd>
            </div>
          ))}
        </dl>
      )}
      <MetadataConflictWarning conflicts={conflicts} />

      {/* Scrolls on narrow screens, so it takes focus for keyboard users. */}
      <div
        role="region"
        aria-label="Extracted metadata"
        tabIndex={0}
        className="rounded border border-neutral-800 p-3 max-h-96 overflow-y-auto focus:outline-none focus-visible:ring-1 focus-visible:ring-neutral-500"
      >
        {isLoading ? (
          <p className="text-xs text-neutral-500">Loading extracted metadata…</p>
        ) : isError ? (
          <p className="text-xs text-red-400">Failed to load metadata tags.</p>
        ) : metadata.length === 0 ? (
          <p className="text-xs text-neutral-500">No extracted metadata rows found for this asset.</p>
        ) : filtered.length === 0 ? (
          <p className="text-xs text-neutral-500">No tags match &quot;{filter}&quot;.</p>
        ) : (
          <table className="w-full text-left text-xs font-mono">
            <thead className="border-b border-neutral-800 text-neutral-500">
              <tr>
                <th className="py-1 pr-3">Source</th>
                <th className="py-1 pr-3">Key</th>
                <th className="py-1">Value</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-900">
              {filtered.map((m, idx) => (
                <tr key={`${m.source}-${m.key}-${idx}`} className="hover:bg-neutral-900/50">
                  <td className="py-1 pr-3 text-indigo-400">{m.source}</td>
                  <td className="py-1 pr-3 text-neutral-300 font-semibold">{m.key}</td>
                  <td className="py-1 text-neutral-200 break-all">{m.value}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </section>
  );
}

function DetailMessage({
  title,
  tone = "neutral",
  children,
}: {
  title: string;
  tone?: "neutral" | "error";
  children: React.ReactNode;
}) {
  return (
    <div className="p-6">
      <h1 className={`mb-2 text-lg font-semibold ${tone === "error" ? "text-red-400" : "text-neutral-100"}`}>{title}</h1>
      <div className="mb-4 text-sm text-neutral-400">{children}</div>
      <Link to={storedAssetsPath()} className="text-sm text-brand hover:underline">
        Back to assets
      </Link>
    </div>
  );
}

// The route reuses this page across /assets/:id changes, so every control's
// local state (an open inherit preview, a planned purge, a trash dialog, the
// metadata filter) would otherwise carry over to the next asset and its
// confirm would act on that asset under the previous one's plan. Keying the
// page by the id remounts it per asset (which also stops a playing video).
export default function AssetDetailPage() {
  const { id } = useParams<{ id: string }>();
  return (
    <div>
      <ListStepper assetId={assetIdFrom(id)} />
      <AssetDetailPageForAsset key={id} id={id} />
    </div>
  );
}

// Only a positive integer is an asset id; anything else (a node UUID, a
// typo) stays undefined so no query fires for /assets/NaN.
function assetIdFrom(id: string | undefined): number | undefined {
  const parsed = id ? Number(id) : NaN;
  return Number.isInteger(parsed) && parsed > 0 ? parsed : undefined;
}

function AssetDetailPageForAsset({ id }: { id: string | undefined }) {
  const assetId = assetIdFrom(id);
  const [searchParams, setSearchParams] = useSearchParams();

  // The lineage route takes `Depth int`: a fractional ?depth=2.5 would
  // be a 400, so like the id it must be a whole number in range.
  const rawDepth = Number(searchParams.get("depth"));
  const depth = Number.isInteger(rawDepth) && rawDepth >= 1 && rawDepth <= 5 ? rawDepth : 2;
  const rawStartMs = searchParams.get("startMs");
  const startMs = rawStartMs && /^\d+$/.test(rawStartMs) ? Number(rawStartMs) : NaN;
  const initialStartMs = Number.isSafeInteger(startMs) ? startMs : 0;

  const [playbackState, setPlaybackState] = useState<{ assetId: number | undefined; ms: number }>({
    assetId,
    ms: initialStartMs,
  });
  const seekRef = useRef<((ms: number) => void) | null>(null);
  const currentTimeMs = playbackState.assetId === assetId ? playbackState.ms : initialStartMs;

  const handleTimeUpdate = useCallback(
    (ms: number) => setPlaybackState({ assetId, ms }),
    [assetId],
  );
  const handleRegisterSeek = useCallback((seek: ((ms: number) => void) | null) => {
    seekRef.current = seek;
  }, []);
  const handleSeek = useCallback(
    (ms: number) => {
      seekRef.current?.(ms);
      setPlaybackState({ assetId, ms });
    },
    [assetId],
  );

  const { data: asset, isLoading, isError, error, refetch, isFetching } = useAsset(assetId);
  const { data: lineage, isLoading: isLineageLoading } = useAssetLineage(assetId, depth);
  const { data: sync, isLoading: isSyncLoading } = useAssetSyncStatus(assetId);
  const { data: similar, isLoading: isSimilarLoading, isError: isSimilarError } = useSimilarAssets(assetId);
  const { data: smartStatus } = useSmartSearchStatus({ enabled: Boolean(similar?.assets.length) });
  const retrySync = useRetrySync();

  if (assetId === undefined) {
    return (
      <DetailMessage title="Invalid asset id">
        Asset pages are addressed by numeric id (for example <code>/assets/42</code>).
      </DetailMessage>
    );
  }
  if (isLoading) return <div className="p-6 text-neutral-400">Loading…</div>;
  if (isError || !asset) {
    // Only a 404 means the asset doesn't exist. Anything else (a 5xx, a
    // dropped connection, a 403) says nothing about the asset, so it gets
    // its own message and a retry rather than a misleading "not found".
    // Duck-typed on .status (as App.tsx does) rather than instanceof
    // ApiError, so a mocked api module needn't re-export the class.
    if ((error as { status?: unknown } | null)?.status === 404) {
      return <DetailMessage title="Asset not found">There is no asset with id {assetId}.</DetailMessage>;
    }
    return (
      <DetailMessage title="Couldn't load this asset" tone="error">
        <span className="block">{error instanceof Error ? error.message : "The server didn't return the asset."}</span>
        <button
          type="button"
          onClick={() => void refetch()}
          disabled={isFetching}
          className="mt-3 rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          {isFetching ? "Retrying…" : "Retry"}
        </button>
      </DetailMessage>
    );
  }

  const handleDepthChange = (newDepth: number) => {
    setSearchParams((prev) => {
      prev.set("depth", String(newDepth));
      return prev;
    });
  };

  return (
    <div className="space-y-6 p-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 items-start gap-4">
          <Thumbnail
            assetId={asset.id}
            thumbState={asset.thumbState}
            alt={asset.fileName}
            version={thumbnailVersion(asset)}
            className="h-24 w-24 shrink-0 rounded-lg object-cover"
          />
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="break-all text-xl font-semibold text-neutral-100">{asset.fileName}</h1>
              {asset.orphanedCompanion && (
                <span
                  className="rounded px-1.5 py-0.5 text-[10px] font-medium bg-amber-950 text-amber-300 border border-amber-800/60"
                  title="Companion file whose parent is missing, trashed or archived"
                >
                  Orphaned
                </span>
              )}
            </div>
            <p className="break-all text-sm text-neutral-400">{asset.filePath}</p>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {asset.lifecycleState !== "ARCHIVED" && asset.lifecycleState !== "TRASHED" && (
            <AddToCollectionButton resolveIds={async () => [asset.id]} />
          )}
          <AssetPruneControl asset={asset} />
          <AssetDeleteControl asset={asset} />
        </div>
      </div>

      {asset.duplicateCopies.length > 0 && (
        <section aria-labelledby="asset-copies-heading">
          <h2 id="asset-copies-heading" className="mb-2 text-sm font-medium text-neutral-400">Also stored at</h2>
          <ul className="divide-y divide-neutral-800 rounded border border-neutral-800 px-3 text-sm">
            {asset.duplicateCopies.map((copy) => (
              <li key={`${copy.storageLocation}:${copy.path}`} className="py-2">
                <p className="font-medium text-neutral-200">{copy.storageLocation}</p>
                <p className="break-all text-neutral-400">{copy.path}</p>
              </li>
            ))}
          </ul>
        </section>
      )}

      <AssetCompanionsPanel assetId={asset.id} lineage={lineage} />
      <AssetEnrichmentStatus assetId={asset.id} />

      <AssetProcessingPanel assetId={asset.id} />

      <AssetCatalogEdits asset={asset} />

      <AssetFieldsPanel assetId={asset.id} />

      <AssetTagsPanel assetId={asset.id} />

      <AssetLocationPanel
        assetId={asset.id}
        currentTimeMs={currentTimeMs}
        onSeek={handleSeek}
      />
      <AssetPeoplePanel assetId={asset.id} />

      <section>
        <h2 className="mb-2 text-sm font-medium text-neutral-400">Media Preview</h2>
        {asset.frameSet ? (
          <FrameSetPreview
            asset={asset}
            lineage={lineage}
            startMs={Number.isSafeInteger(startMs) ? startMs : undefined}
            onTimeUpdate={handleTimeUpdate}
            onRegisterSeek={handleRegisterSeek}
          />
        ) : (
          <AssetMediaPreview
            asset={asset}
            lineage={lineage}
            startMs={Number.isSafeInteger(startMs) ? startMs : undefined}
            onTimeUpdate={handleTimeUpdate}
            onRegisterSeek={handleRegisterSeek}
          />
        )}
        <AssetCaptureTime asset={asset} />
      </section>

      <section>
        <h2 className="mb-2 text-sm font-medium text-neutral-400">Similar</h2>
        {isSimilarLoading ? (
          <p className="text-sm text-neutral-500">Loading similar assets…</p>
        ) : isSimilarError ? (
          <p className="text-sm text-neutral-500">Couldn't load similar assets.</p>
        ) : similar?.reason === "no_perceptual_hash" ? (
          <p className="text-sm text-neutral-500">This asset has no perceptual hash.</p>
        ) : similar && similar.assets.length > 0 ? (
          <ul className="grid grid-cols-2 gap-3 sm:grid-cols-4 lg:grid-cols-6">
            {similar.assets.map((item) => (
              <li key={item.id}>
                <Link
                  to={`/assets/${item.id}`}
                  className="block rounded border border-neutral-800 p-2 hover:border-neutral-600"
                >
                  <Thumbnail
                    assetId={item.id}
                    thumbState={item.thumbState}
                    version={item.thumbUpdatedAt?.toString()}
                    alt={item.fileName}
                    className="h-20 w-full rounded object-cover"
                  />
                  <span className="mt-1 block truncate text-xs text-neutral-200">{item.fileName}</span>
                  <span className="block text-xs text-neutral-500">distance {item.distance}</span>
                  {smartStatus?.enabled && (
                    <AssetQualityBadge assetId={item.id} className="mt-1" />
                  )}
                </Link>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-neutral-500">No similar assets.</p>
        )}
      </section>

      <section>
        <div className="mb-2 flex items-center justify-between">
          <h2 className="text-sm font-medium text-neutral-400">Metadata</h2>
          {/* MISSING and TRASHED files aren't at their recorded path, so
              there is nothing to write inherited tags into (Restore first). */}
          {asset.lifecycleState !== "ARCHIVED" &&
            asset.lifecycleState !== "MISSING" &&
            asset.lifecycleState !== "TRASHED" && <AssetInheritMetadataControl asset={asset} />}
        </div>
        <dl className="rounded border border-neutral-800 p-3">
          <Field label="Node UUID" value={asset.nodeUuid} />
          <Field
            label="Size"
            value={<span title={`${asset.sizeBytes.toLocaleString()} bytes`}>{formatBytes(asset.sizeBytes)}</span>}
          />
          <Field label="Indexing status" value={asset.indexingStatus} />
          <Field label="Graph status" value={asset.graphStatus} />
          <Field label="Lifecycle" value={asset.lifecycleState} />
          <Field label="Camera make" value={asset.cameraMake} />
          <Field label="Camera model" value={asset.cameraModel} />
          <Field label="Fast hash (xxHash64)" value={asset.fastHash} />
          <Field label="Full hash (BLAKE3-256)" value={asset.fullHash} />
        </dl>
      </section>

      <AssetMetadataInspector assetId={asset.id} conflicts={asset.metadataConflicts ?? []} />

      <section>
        <h2 className="mb-2 text-sm font-medium text-neutral-400">Sync status</h2>
        <div className="rounded border border-neutral-800 p-3">
          {isSyncLoading ? (
            <p className="text-sm text-neutral-500">Loading sync status…</p>
          ) : sync?.sync && sync.sync.length > 0 ? (
            <div className="space-y-3">
              {sync.sync.map((s) => (
                <div key={s.remote} className="flex items-start justify-between gap-4 text-sm">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium text-neutral-200">{s.remote}</span>
                      <span className="rounded bg-neutral-800 px-2 py-0.5 font-mono text-xs text-neutral-300">
                        {s.syncStatus}
                      </span>
                      {s.exhausted && (
                        <span className="rounded border border-red-800 bg-red-950 px-2 py-0.5 text-xs font-medium text-red-300">
                          Exhausted (max retries reached)
                        </span>
                      )}
                    </div>
                    {s.retryCount !== undefined && s.retryCount > 0 && (
                      <p className="mt-1 text-xs text-neutral-400">Retries: {s.retryCount}</p>
                    )}
                    {s.lastError && <p className="mt-1 break-all text-xs text-red-400">Error: {s.lastError}</p>}
                    {s.lastAttemptAt !== undefined && (
                      <p className="mt-1 text-xs text-neutral-500">
                        Last attempt: {new Date(s.lastAttemptAt * 1000).toLocaleString()}
                      </p>
                    )}
                  </div>
                  {(s.syncStatus === "PUSH_FAILED" || s.exhausted) && asset.lifecycleState !== "ARCHIVED" && (
                    <button
                      onClick={() => retrySync.mutate(asset.id)}
                      disabled={retrySync.isPending}
                      className="shrink-0 rounded border border-neutral-700 bg-neutral-900 px-3 py-1 text-xs text-neutral-200 transition hover:bg-neutral-800 disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      {retrySync.isPending ? "Retrying…" : "Retry"}
                    </button>
                  )}
                </div>
              ))}
            </div>
          ) : (
            <p className="text-sm text-neutral-500">No sync state yet.</p>
          )}
          {retrySync.isError && (
            <p className="mt-3 text-xs text-red-400">Failed to retry sync: {String(retrySync.error)}</p>
          )}
        </div>
      </section>

      <section>
        <div className="mb-2 flex items-center justify-between">
          <h2 className="text-sm font-medium text-neutral-400">Multi-hop Lineage Graph</h2>
          <div className="flex items-center gap-2 text-sm text-neutral-400">
            <label htmlFor="lineage-depth">Traversal depth</label>
            <select
              id="lineage-depth"
              value={depth}
              onChange={(e) => handleDepthChange(Number(e.target.value))}
              className="rounded border border-neutral-800 bg-neutral-900 px-2 py-1 text-sm text-neutral-100 focus:outline-none focus:ring-1 focus:ring-indigo-500"
            >
              <option value={1}>1 hop</option>
              <option value={2}>2 hops</option>
              <option value={3}>3 hops</option>
              <option value={4}>4 hops</option>
              <option value={5}>5 hops</option>
            </select>
          </div>
        </div>
        {isLineageLoading ? (
          <p className="text-sm text-neutral-500">Loading lineage graph…</p>
        ) : lineage ? (
          <AssetGraphCanvas assetId={asset.id} lineage={lineage} />
        ) : (
          <p className="text-sm text-neutral-500">No known lineage data.</p>
        )}
      </section>
    </div>
  );
}
