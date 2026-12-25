import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "../api/client";
import type { Collection, CollectionQuery } from "../api/types";
import PublishConfirmDialog from "./PublishConfirmDialog";

// CollectionPublishSwitch turns a collection into a publish rule and back,
// always through the dry run. Admin only; the caller decides that.
export default function CollectionPublishSwitch({ collection, isOwner }: { collection: Collection; isOwner: boolean }) {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [photosOnly, setPhotosOnly] = useState(true);
  const enable = !collection.publishEnabled;
  // A new rule suggests photos only. Saving that filter is the owner's, and
  // a collection that already says which types it holds keeps them.
  const suggest = enable && isOwner && collection.query.mediaType === undefined;
  const query: CollectionQuery | undefined = suggest && photosOnly ? { ...collection.query, mediaType: "photo" } : undefined;

  const apply = async (token: string) => {
    try {
      // The collection is not publishing yet, so its filters save without a token.
      const save = (next: CollectionQuery) =>
        api.updateCollection(collection.id, { name: collection.name, query: next, shared: collection.shared });
      if (query) await save(query);
      try {
        await api.setCollectionPublish(collection.id, { enabled: enable, token });
      } catch (error) {
        // Not switched on, so the filter must not stay behind. The publish
        // error is the one to report, also when putting it back fails.
        if (query) await save(collection.query).catch(() => undefined);
        throw error;
      }
    } finally {
      for (const key of ["collections", "collection-count", "assets", "asset-publish"]) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
    }
  };

  return (
    <>
      <button
        type="button"
        role="switch"
        aria-checked={collection.publishEnabled}
        onClick={() => {
          setPhotosOnly(true);
          setOpen(true);
        }}
        className="inline-flex items-center gap-2 self-start text-xs text-neutral-200 hover:underline"
      >
        <span
          aria-hidden="true"
          className={`relative inline-block h-4 w-7 rounded-full ${collection.publishEnabled ? "bg-indigo-600" : "bg-neutral-700"}`}
        >
          <span className={`absolute top-0.5 h-3 w-3 rounded-full bg-neutral-100 ${collection.publishEnabled ? "left-3.5" : "left-0.5"}`} />
        </span>
        Publish to Immich
      </button>
      {open && (
        <PublishConfirmDialog
          title={enable ? `Publish “${collection.name}” to Immich?` : `Stop publishing “${collection.name}”?`}
          change={{ collectionId: collection.id, enabled: enable, ...(query ? { query } : {}) }}
          confirmLabel={enable ? "Publish" : "Stop publishing"}
          onApply={apply}
          onClose={() => setOpen(false)}
        >
          {enable && !collection.shared && <p>The collection becomes shared, so everyone can see why a file is public.</p>}
          {suggest && (
            <label className="flex items-center gap-2 text-neutral-200">
              <input type="checkbox" checked={photosOnly} onChange={(e) => setPhotosOnly(e.target.checked)} />
              Photos only (saved as a filter of this collection)
            </label>
          )}
        </PublishConfirmDialog>
      )}
    </>
  );
}
