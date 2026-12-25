import { useState } from "react";
import { Link } from "react-router";
import type { Collection, CollectionQuery } from "../api/types";
import CollectionPublishSwitch from "../components/CollectionPublishSwitch";
import ConfirmDialog from "../components/ConfirmDialog";
import Dialog from "../components/Dialog";
import LocationSelect from "../components/LocationSelect";
import { collectionCaptureDays, collectionHref, collectionMapHref, collectionQueryFromParams, ORIGIN_OPTIONS, PUBLISHED_OPTIONS } from "../lib/collectionParams";
import { useCollectionCount, useCollections, useConfig, useCreateCollection, useDeleteCollection, useMe, useUpdateCollection } from "../hooks/queries";
import { errorMessage } from "../lib/errorMessage";

// The Collections page: smart collections are saved asset-list searches
// that fill themselves. It lists the caller's own and every shared one.
// Counts load per card (GET /api/v1/collections/{id}/count), so one slow
// collection never holds up the page.
export default function CollectionsPage() {
  const { data, isLoading, isError } = useCollections();
  const { data: me } = useMe();
  const myUserId = me?.attributionUserId ?? 0;
  const collections = data?.collections ?? [];
  const mapEnabled = useConfig().data?.map?.enabled === true;
  const [creating, setCreating] = useState(false);

  return (
    <div className="p-6 space-y-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">Collections</h1>
          <p className="text-sm text-neutral-400">
            Saved searches that fill themselves. Create one here or save the asset list&apos;s filters.
          </p>
        </div>
        <button
          type="button"
          onClick={() => setCreating(true)}
          className="rounded bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
        >
          New collection
        </button>
      </div>
      {creating && <NewCollectionDialog onClose={() => setCreating(false)} />}

      {isLoading ? (
        <p className="text-neutral-400">Loading collections…</p>
      ) : isError ? (
        <p role="alert" className="text-red-400">
          Could not load collections.
        </p>
      ) : collections.length === 0 ? (
        <p className="text-neutral-400">
          No collections yet. Choose &ldquo;New collection&rdquo;, or filter the{" "}
          <Link to="/assets" className="text-indigo-400 hover:underline">asset list</Link> and choose &ldquo;Save as
          collection&rdquo;.
        </p>
      ) : (
        <ul className="grid grid-cols-[repeat(auto-fill,minmax(16rem,1fr))] gap-4">
          {collections.map((c) => (
            <CollectionCard key={c.id} collection={c} mapEnabled={mapEnabled} isOwner={c.ownerUserId === myUserId} isAdmin={me?.isAdmin === true} />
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
    if (from.toDateString() === to.toDateString()) return from.toLocaleDateString(undefined, captureDate);
    const startFormat = from.getFullYear() === to.getFullYear() ? captureDay : captureDate;
    return `${from.toLocaleDateString(undefined, startFormat)} – ${to.toLocaleDateString(undefined, captureDate)}`;
  }
  if (from) return `from ${from.toLocaleDateString(undefined, captureDate)}`;
  if (to) return `until ${to.toLocaleDateString(undefined, captureDate)}`;
}

const fieldClass =
  "w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500";

// NewCollectionDialog creates a collection from a trip's capture days and
// place. Other filters are added afterwards with "Edit filters".
function NewCollectionDialog({ onClose }: { onClose: () => void }) {
  const create = useCreateCollection();
  const [name, setName] = useState("");
  const [shared, setShared] = useState(false);
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [location, setLocation] = useState("");
  const trimmed = name.trim();
  const submit = () => {
    if (!trimmed) return;
    // The same params the asset list keeps in its URL, so the inclusive
    // days convert exactly as its date filter does.
    const params = new URLSearchParams({ capturedFrom: from, capturedTo: to, location });
    create.mutate({ name: trimmed, shared, query: collectionQueryFromParams(params, 0) }, { onSuccess: onClose });
  };
  return (
    <Dialog title="New collection" onClose={onClose} dismissible={!create.isPending}>
      <form
        className="space-y-4 text-xs"
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        <div>
          <label htmlFor="new-collection-name" className="block text-neutral-400 mb-1">
            Name
          </label>
          <input
            id="new-collection-name"
            value={name}
            maxLength={80}
            onChange={(e) => setName(e.target.value)}
            className={fieldClass}
          />
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label htmlFor="new-collection-from" className="block text-neutral-400 mb-1">
              Captured from
            </label>
            <input
              id="new-collection-from"
              type="date"
              value={from}
              max={to || undefined}
              onChange={(e) => setFrom(e.target.value)}
              className={fieldClass}
            />
          </div>
          <div>
            <label htmlFor="new-collection-to" className="block text-neutral-400 mb-1">
              Captured to
            </label>
            <input
              id="new-collection-to"
              type="date"
              value={to}
              min={from || undefined}
              onChange={(e) => setTo(e.target.value)}
              className={fieldClass}
            />
          </div>
        </div>
        <div>
          <label htmlFor="new-collection-location" className="block text-neutral-400 mb-1">
            Location
          </label>
          <LocationSelect id="new-collection-location" value={location} onChange={setLocation} />
        </div>
        <label className="flex items-center gap-2 text-neutral-300">
          <input
            type="checkbox"
            checked={shared}
            onChange={(e) => setShared(e.target.checked)}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          Share with every user
        </label>
        {create.isError && (
          <p role="alert" className="text-red-400">
            Could not save: {create.error.message}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={create.isPending}
            className="rounded border border-neutral-700 px-3 py-1.5 text-neutral-300 hover:bg-neutral-800"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={!trimmed || create.isPending}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {create.isPending ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}

function listOf<T>(value: T | T[] | undefined): T[] {
  if (value === undefined) return [];
  return Array.isArray(value) ? value : [value];
}

// describeQuery is the one-line summary of a collection's filters.
function describeQuery(query: CollectionQuery): string {
  if (Object.keys(query).length === 0) return "Hand-picked";
  const parts: string[] = [];
  if (query.q) parts.push(`“${query.q}”`);
  if (query.smart) parts.push(`“${query.smart}”`);
  if (listOf(query.person).length > 0) parts.push(listOf(query.person).join(", "));
  if (listOf(query.location).length > 0) parts.push(listOf(query.location).join(", "));
  const captureRange = describeCaptureRange(query);
  if (captureRange) parts.push(captureRange);
  const addedRange = describeCaptureRange({ capturedFrom: query.addedFrom, capturedTo: query.addedTo });
  if (addedRange) parts.push(`added ${addedRange}`);
  if (query.tag) parts.push(`#${query.tag}`);
  const mediaLabels = { photo: "photos", video: "videos", audio: "audio", timelapse: "timelapses", panorama: "panoramas" };
  if (listOf(query.mediaType).length > 0) parts.push(listOf(query.mediaType).map((m) => mediaLabels[m]).join(", "));
  if (query.minDuration !== undefined) parts.push(`length ≥ ${query.minDuration} s`);
  if (query.maxDuration !== undefined) parts.push(`length ≤ ${query.maxDuration} s`);
  if (listOf(query.cameraMake).length > 0) parts.push(listOf(query.cameraMake).join(", "));
  if (listOf(query.cameraModel).length > 0) parts.push(listOf(query.cameraModel).join(", "));
  if (listOf(query.graphStatus).length > 0) parts.push(listOf(query.graphStatus).map((s) => s.toLowerCase().replace("_", " ")).join(", "));
  if (listOf(query.lifecycleState).length > 0) parts.push(listOf(query.lifecycleState).map((s) => s.toLowerCase()).join(", "));
  if (query.unlinkedOnly) parts.push("unlinked");
  if (query.includeCompanions) parts.push("with companions");
  if (query.undescribed) parts.push("undescribed");
  if (listOf(query.storageLocationId).length > 0) parts.push(listOf(query.storageLocationId).map((id) => `location #${id}`).join(", "));
  if (query.uploadedByUserId) parts.push(`uploads of user #${query.uploadedByUserId}`);
  if (query.minRating) parts.push(`rating ≥ ${query.minRating}`);
  if (listOf(query.pick).length > 0) parts.push(listOf(query.pick).map((p) => (p === "pick" ? "picked" : "rejected")).join(", "));
  if (listOf(query.published).length > 0) {
    parts.push(listOf(query.published).map((v) => PUBLISHED_OPTIONS.find((o) => o.value === v)?.label.toLowerCase() ?? v).join(", "));
  }
  if (listOf(query.origin).length > 0) {
    parts.push(`from ${listOf(query.origin).map((v) => ORIGIN_OPTIONS.find((o) => o.value === v)?.label ?? v).join(", ")}`);
  }
  if (listOf(query.device).length > 0) parts.push(`device: ${listOf(query.device).join(", ")}`);
  if (listOf(query.label).length > 0) parts.push(`label: ${listOf(query.label).join(", ")}`);
  if (query.hasMetadataConflicts) parts.push("has metadata conflicts");
  if (query.editedNotExported) parts.push("edited, not exported");
  if (query.final) parts.push("finals only");
  if (query.editOutdated) parts.push("export outdated");
  if (query.minQuality) parts.push(`quality ≥ ${query.minQuality}`);
  if (query.minAltitude) parts.push(`alt ≥ ${query.minAltitude} m`);
  if (query.maxAltitude) parts.push(`alt ≤ ${query.maxAltitude} m`);
  if (listOf(query.hdr).length > 0) parts.push(listOf(query.hdr).map((h) => (h === "none" ? "SDR" : h.toUpperCase())).join(", "));
  if (listOf(query.colorProfile).length > 0) {
    parts.push(listOf(query.colorProfile).map((c) => (c === "log" ? "Log" : c === "hlg" ? "HLG" : "Standard")).join(", "));
  }
  if (query.orientation) {
    parts.push(query.orientation === "landscape" ? "Landscape" : query.orientation === "portrait" ? "Portrait" : "Square");
  }
  if (listOf(query.fps).length > 0) parts.push(`${listOf(query.fps).join(", ")} fps`);
  return parts.length > 0 ? parts.join(" · ") : "All assets";
}

function CollectionCount({ id, includedCount, excludedCount }: Collection) {
  const { data, isLoading, isError } = useCollectionCount(id, `${includedCount}:${excludedCount}`);
  if (isLoading) return <span data-count-loading className="text-neutral-500">Counting…</span>;
  if (isError || !data) return <span className="text-neutral-500">Count unavailable</span>;
  return (
    <span>
      {data.total} asset{data.total === 1 ? "" : "s"}
    </span>
  );
}

function CollectionCard({
  collection,
  isOwner,
  isAdmin,
  mapEnabled,
}: {
  collection: Collection;
  isOwner: boolean;
  isAdmin: boolean;
  mapEnabled: boolean;
}) {
  const update = useUpdateCollection();
  const remove = useDeleteCollection();
  const [renaming, setRenaming] = useState(false);
  const [name, setName] = useState(collection.name);
  const [deleting, setDeleting] = useState(false);
  // A publishing collection is changed and deleted by admins only.
  const locked = collection.publishEnabled && !isAdmin;
  const canDelete = !locked && (isOwner || (isAdmin && collection.shared));
  const canEdit = !locked && (isOwner || collection.publishEnabled) && collection.queryValid;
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
        {collection.queryValid ? <CollectionCount {...collection} /> : <span className="text-neutral-500">No count</span>}
        <span className="text-neutral-400"> · by {isOwner ? "you" : collection.ownerName}</span>
      </p>
      {(collection.includedCount > 0 || collection.excludedCount > 0) && (
        <p className="text-xs text-neutral-400">+{collection.includedCount} added, −{collection.excludedCount} removed</p>
      )}
      {update.isError && (
        <p role="alert" className="text-xs text-red-400">
          Could not save: {errorMessage(update.error)}
        </p>
      )}
      {collection.publishEnabled && !isAdmin && <p className="text-xs text-emerald-300">Publishes to Immich</p>}
      {/* An invalid query cannot be previewed, only switched off. */}
      {isAdmin && (collection.queryValid || collection.publishEnabled) && (
        <CollectionPublishSwitch collection={collection} isOwner={isOwner} />
      )}
      {(canEdit || canDelete || (mapEnabled && collection.queryValid)) && (
        <div className="mt-auto flex flex-wrap gap-3 pt-1 text-xs">
          {mapEnabled && collection.queryValid && (
            <Link to={collectionMapHref(collection.id, collection.query)} className="text-neutral-300 hover:underline">
              Show on map
            </Link>
          )}
          {canEdit && (
            <Link to={`${collectionHref(collection.id, collection.query)}&edit=1`} className="text-neutral-300 hover:underline">
              Edit filters
            </Link>
          )}
          {canEdit && !renaming && (
            <button type="button" onClick={() => setRenaming(true)} className="text-neutral-300 hover:underline">
              Rename
            </button>
          )}
          {canEdit && !collection.publishEnabled && (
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
          body={
            collection.publishEnabled
              ? "The saved search is removed. Files only this collection publishes are removed from Immich; the archive is not touched."
              : "The saved search is removed. The assets it showed are not touched."
          }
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
