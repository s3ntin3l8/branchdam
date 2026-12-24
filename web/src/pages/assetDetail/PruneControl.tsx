import { useState } from "react";
import { usePruneCache, useStorageLocations } from "../../hooks/queries";
import type { Asset } from "../../api/types";
import { errorMessage } from "../../lib/errorMessage";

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
export default function AssetPruneControl({ asset }: { asset: Asset }) {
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
        {pruneCache.isError && <span className="text-red-400">Purge failed: {errorMessage(pruneCache.error)}</span>}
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
      {pruneCache.isError && <span className="mr-2 text-xs text-red-400">Check failed: {errorMessage(pruneCache.error)}</span>}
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
