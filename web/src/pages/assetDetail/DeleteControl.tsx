import { useState } from "react";
import { Link } from "react-router";
import { useConfig, useMe, usePairings, useRestoreAsset, useTrashAsset } from "../../hooks/queries";
import ConfirmDialog from "../../components/ConfirmDialog";
import type { Asset } from "../../api/types";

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

export default function AssetDeleteControl({ asset }: { asset: Asset }) {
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
