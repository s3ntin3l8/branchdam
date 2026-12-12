import { useState } from "react";
import { Link } from "react-router";
import type { Collection, CollectionQuery } from "../api/types";
import ConfirmDialog from "../components/ConfirmDialog";
import { collectionCaptureDays, collectionHref } from "../lib/collectionParams";
import { useCollectionCount, useCollections, useDeleteCollection, useMe, useUpdateCollection } from "../hooks/queries";

// The Collections page: smart collections are saved asset-list searches
// that fill themselves. It lists the caller's own and every shared one.
// Counts load per card (GET /api/v1/collections/{id}/count), so one slow
// collection never holds up the page.
export default function CollectionsPage() {
  const { data, isLoading, isError } = useCollections();
  const { data: me } = useMe();
  const myUserId = me?.attributionUserId ?? 0;
  const collections = data?.collections ?? [];

  return (
    <div className="p-6 space-y-6">
      <div>
        <h1 className="text-xl font-semibold text-neutral-100">Collections</h1>
        <p className="text-sm text-neutral-400">
          Saved searches that fill themselves. Save one from the asset list&apos;s filters.
        </p>
      </div>

      {isLoading ? (
        <p className="text-neutral-400">Loading collections…</p>
      ) : isError ? (
        <p role="alert" className="text-red-400">
          Could not load collections.
        </p>
      ) : collections.length === 0 ? (
        <p className="text-neutral-400">
          No collections yet. Filter the <Link to="/assets" className="text-indigo-400 hover:underline">asset list</Link>{" "}
          and choose &ldquo;Save as collection&rdquo;.
        </p>
      ) : (
        <ul className="grid grid-cols-[repeat(auto-fill,minmax(16rem,1fr))] gap-4">
          {collections.map((c) => (
            <CollectionCard key={c.id} collection={c} isOwner={c.ownerUserId === myUserId} isAdmin={me?.isAdmin === true} />
          ))}
        </ul>
      )}
    </div>
  );
}

const captureDay = { day: "numeric", month: "short" } as const;
const captureDate = { ...captureDay, year: "numeric" } as const;

function describeCaptureRange(query: CollectionQuery): string | undefined {
  const { from, to } = collectionCaptureDays(query);
  if (from && to) {
    if (from.toDateString() === to.toDateString()) return from.toLocaleDateString("en-GB", captureDate);
    const startFormat = from.getFullYear() === to.getFullYear() ? captureDay : captureDate;
    return `${from.toLocaleDateString("en-GB", startFormat)} – ${to.toLocaleDateString("en-GB", captureDate)}`;
  }
  if (from) return `from ${from.toLocaleDateString("en-GB", captureDate)}`;
  if (to) return `until ${to.toLocaleDateString("en-GB", captureDate)}`;
}

// describeQuery is the one-line summary of a collection's filters.
function describeQuery(query: CollectionQuery): string {
  const parts: string[] = [];
  if (query.q) parts.push(`“${query.q}”`);
  if (query.smart) parts.push(`“${query.smart}”`);
  if (query.person) parts.push(query.person);
  if (query.location) parts.push(query.location);
  const captureRange = describeCaptureRange(query);
  if (captureRange) parts.push(captureRange);
  if (query.tag) parts.push(`#${query.tag}`);
  if (query.cameraMake) parts.push(query.cameraMake);
  if (query.cameraModel) parts.push(query.cameraModel);
  if (query.graphStatus) parts.push(query.graphStatus.toLowerCase().replace("_", " "));
  if (query.lifecycleState) parts.push(query.lifecycleState.toLowerCase());
  if (query.unlinkedOnly) parts.push("unlinked");
  if (query.includeCompanions) parts.push("with companions");
  if (query.undescribed) parts.push("undescribed");
  if (query.storageLocationId) parts.push(`location #${query.storageLocationId}`);
  if (query.uploadedByUserId) parts.push(`uploads of user #${query.uploadedByUserId}`);
  if (query.minRating) parts.push(`rating ≥ ${query.minRating}`);
  if (query.label) parts.push(`label: ${query.label}`);
  if (query.hasMetadataConflicts) parts.push("has metadata conflicts");
  if (query.minQuality) parts.push(`quality ≥ ${query.minQuality}`);
  if (query.minAltitude) parts.push(`alt ≥ ${query.minAltitude} m`);
  if (query.maxAltitude) parts.push(`alt ≤ ${query.maxAltitude} m`);
  if (query.hdr) parts.push(query.hdr === "none" ? "SDR" : query.hdr.toUpperCase());
  if (query.fps) parts.push(`${query.fps} fps`);
  return parts.length > 0 ? parts.join(" · ") : "All assets";
}

function CollectionCount({ id }: { id: number }) {
  const { data, isLoading, isError } = useCollectionCount(id);
  if (isLoading) return <span data-count-loading className="text-neutral-500">Counting…</span>;
  if (isError || !data) return <span className="text-neutral-500">Count unavailable</span>;
  return (
    <span>
      {data.total} asset{data.total === 1 ? "" : "s"}
    </span>
  );
}

function CollectionCard({ collection, isOwner, isAdmin }: { collection: Collection; isOwner: boolean; isAdmin: boolean }) {
  const update = useUpdateCollection();
  const remove = useDeleteCollection();
  const [renaming, setRenaming] = useState(false);
  const [name, setName] = useState(collection.name);
  const [deleting, setDeleting] = useState(false);
  const canDelete = isOwner || (isAdmin && collection.shared);
  const canEdit = isOwner && collection.queryValid;
  const summary = collection.queryValid ? describeQuery(collection.query) : undefined;

  const save = (changes: { name?: string; shared?: boolean }) => {
    update.mutate(
      {
        id: collection.id,
        body: {
          name: changes.name ?? collection.name,
          query: collection.query,
          shared: changes.shared ?? collection.shared,
        },
      },
      { onSuccess: () => setRenaming(false) },
    );
  };

  return (
    <li
      className="flex flex-col gap-2 rounded-lg border border-neutral-800 bg-neutral-900 p-4 text-sm"
      data-testid={`collection-${collection.id}`}
    >
      <div className="flex items-start justify-between gap-2">
        {renaming ? (
          <form
            className="flex flex-1 gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (name.trim()) save({ name: name.trim() });
            }}
          >
            <input
              aria-label={`New name for ${collection.name}`}
              value={name}
              maxLength={80}
              onChange={(e) => setName(e.target.value)}
              className="min-w-0 flex-1 rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-200 focus:outline-none focus:border-neutral-500"
            />
            <button type="submit" disabled={!name.trim() || update.isPending} className="text-xs text-indigo-400 hover:underline disabled:opacity-50">
              Save
            </button>
            <button
              type="button"
              onClick={() => {
                setName(collection.name);
                setRenaming(false);
              }}
              className="text-xs text-neutral-400 hover:underline"
            >
              Cancel
            </button>
          </form>
        ) : collection.queryValid ? (
          <Link to={collectionHref(collection.id, collection.query)} className="truncate font-medium text-neutral-100 hover:underline">
            {collection.name}
          </Link>
        ) : (
          // An invalid query cannot be opened (its assets answer 422) nor
          // saved back (the PUT re-validates it), so the name is plain text
          // and only Delete is offered.
          <span className="truncate font-medium text-neutral-100">{collection.name}</span>
        )}
        {collection.shared && (
          <span className="shrink-0 rounded bg-sky-950 px-1.5 py-0.5 text-xs text-sky-300 border border-sky-800/60">Shared</span>
        )}
      </div>
      {summary ? (
        <p className="truncate text-xs text-neutral-400" title={summary}>
          {summary}
        </p>
      ) : (
        <p className="text-xs text-amber-400">Saved query is no longer valid</p>
      )}
      <p className="text-xs text-neutral-300">
        {collection.queryValid ? <CollectionCount id={collection.id} /> : <span className="text-neutral-500">No count</span>}
        <span className="text-neutral-400"> · by {isOwner ? "you" : collection.ownerName}</span>
      </p>
      {update.isError && (
        <p role="alert" className="text-xs text-red-400">
          Could not save: {String(update.error)}
        </p>
      )}
      {(canEdit || canDelete) && (
        <div className="mt-auto flex flex-wrap gap-3 pt-1 text-xs">
          {canEdit && !renaming && (
            <button type="button" onClick={() => setRenaming(true)} className="text-neutral-300 hover:underline">
              Rename
            </button>
          )}
          {canEdit && (
            <button
              type="button"
              onClick={() => save({ shared: !collection.shared })}
              disabled={update.isPending}
              className="text-neutral-300 hover:underline disabled:opacity-50"
            >
              {collection.shared ? "Stop sharing" : "Share with everyone"}
            </button>
          )}
          {canDelete && (
            <button type="button" onClick={() => setDeleting(true)} className="text-red-400 hover:underline">
              Delete
            </button>
          )}
        </div>
      )}
      {deleting && (
        <ConfirmDialog
          title={`Delete “${collection.name}”?`}
          body="The saved search is removed. The assets it showed are not touched."
          confirmLabel="Delete"
          pendingLabel="Deleting…"
          isPending={remove.isPending}
          error={remove.error}
          errorLabel="Could not delete"
          onConfirm={() => remove.mutate(collection.id, { onSuccess: () => setDeleting(false) })}
          onCancel={() => setDeleting(false)}
        />
      )}
    </li>
  );
}
