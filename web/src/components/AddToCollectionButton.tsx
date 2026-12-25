import { useId, useState, type FormEvent } from "react";
import type { Collection } from "../api/types";
import { useCollections, useCreateCollection, useMe, useUpdateCollectionItems } from "../hooks/queries";
import { MAX_COLLECTION_ITEM_IDS } from "../hooks/queries/collections";
import Dialog from "./Dialog";
import PublishConfirmDialog from "./PublishConfirmDialog";
import { Toast } from "./faces";
import { errorMessage } from "../lib/errorMessage";
import { publishingLimitText } from "../lib/publishText";

const TITLE = "Add to collection…";

export default function AddToCollectionButton({
  resolveIds,
  disabledReason,
}: {
  resolveIds: () => Promise<number[]>;
  disabledReason?: string;
}) {
  const [open, setOpen] = useState(false);
  const [message, setMessage] = useState("");

  return (
    <>
      <span title={disabledReason}>
        <button
          type="button"
          disabled={Boolean(disabledReason)}
          onClick={() => setOpen(true)}
          className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-40"
        >
          {TITLE}
        </button>
      </span>
      {open && (
        <AddToCollectionDialog
          resolveIds={resolveIds}
          onClose={() => setOpen(false)}
          onAdded={(count, name) => {
            setMessage(`Included ${count} ${count === 1 ? "asset" : "assets"} in ${name}.`);
            setOpen(false);
          }}
        />
      )}
      {message && (
        <div className="fixed bottom-4 right-4 z-50 max-w-md">
          <Toast message={message} onDismiss={() => setMessage("")} />
        </div>
      )}
    </>
  );
}

function AddToCollectionDialog({
  resolveIds,
  onClose,
  onAdded,
}: {
  resolveIds: () => Promise<number[]>;
  onClose: () => void;
  onAdded: (count: number, name: string) => void;
}) {
  const { data: me, isPending: mePending, isError: meError } = useMe();
  const { data, isPending: collectionsPending, isError: collectionsError } = useCollections();
  const create = useCreateCollection();
  const updateItems = useUpdateCollectionItems();
  const fieldId = useId();
  const [choice, setChoice] = useState("");
  const [name, setName] = useState("");
  const [created, setCreated] = useState<Collection>();
  const [resolvedIds, setResolvedIds] = useState<number[]>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  // Set while a publishing collection's preview waits for confirmation.
  const [confirming, setConfirming] = useState<{ collection: Collection; nodeIds: number[] }>();
  const myId = me?.attributionUserId;
  // Only an admin may change a publishing collection.
  const owned = data?.collections.filter((c) => myId && c.ownerUserId === myId && (!c.publishEnabled || me?.isAdmin)) ?? [];
  const target = created ?? owned.find((c) => String(c.id) === choice);
  const creating = choice === "new" && !created;
  const trimmed = name.trim();
  const canSubmit = !pending && Boolean(myId) && (target !== undefined || (creating && trimmed.length > 0));

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    setError("");
    setPending(true);
    try {
      const nodeIds = resolvedIds ?? await resolveIds();
      if (nodeIds.length === 0) throw new Error("No matching asset IDs were found.");
      setResolvedIds(nodeIds);
      const collection = target ?? await create.mutateAsync({ name: trimmed, query: {} });
      if (collection.publishEnabled) {
        if (nodeIds.length > MAX_COLLECTION_ITEM_IDS) throw new Error(publishingLimitText(MAX_COLLECTION_ITEM_IDS));
        setConfirming({ collection, nodeIds });
        return;
      }
      // Keep the new collection as the target if writing its items fails.
      if (!target) setCreated(collection);
      const count = await updateItems.mutateAsync({ id: collection.id, action: "add", nodeIds });
      onAdded(count, collection.name);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setPending(false);
    }
  };

  // Shown in place of the picker, which keeps its state for a cancel.
  if (confirming) {
    const { collection, nodeIds } = confirming;
    return (
      <PublishConfirmDialog
        title={`Add to “${collection.name}”?`}
        change={{ collectionId: collection.id, add: nodeIds }}
        confirmLabel="Add"
        onApply={async (token) => {
          const count = await updateItems.mutateAsync({ id: collection.id, action: "add", nodeIds, token });
          onAdded(count, collection.name);
        }}
        onClose={() => setConfirming(undefined)}
      />
    );
  }

  return (
    <Dialog title={TITLE} onClose={onClose} dismissible={!pending}>
      <form className="space-y-4 text-sm" onSubmit={(e) => void submit(e)}>
        {(mePending || collectionsPending) && <p className="text-neutral-400">Loading collections…</p>}
        {(meError || collectionsError) && <p role="alert" className="text-red-400">Could not load collections.</p>}
        {me && !myId && <p className="text-neutral-400">Sign in with a user account to add assets to a collection.</p>}
        {created ? (
          <p className="text-neutral-200">Collection: {created.name}</p>
        ) : (
          <div>
            <label htmlFor={fieldId} className="mb-1 block text-neutral-400">Collection</label>
            <select
              id={fieldId}
              value={choice}
              onChange={(e) => setChoice(e.target.value)}
              disabled={pending || !myId || collectionsPending}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200"
            >
              <option value="" disabled>Choose a collection</option>
              {owned.map((collection) => <option key={collection.id} value={collection.id}>{collection.name}</option>)}
              <option value="new">New collection…</option>
            </select>
          </div>
        )}
        {creating && (
          <div>
            <label htmlFor={`${fieldId}-name`} className="mb-1 block text-neutral-400">Name</label>
            <input
              id={`${fieldId}-name`}
              value={name}
              onChange={(e) => setName(e.target.value)}
              maxLength={80}
              disabled={pending}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200"
            />
          </div>
        )}
        {error && <p role="alert" className="text-red-400">{error}</p>}
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={pending}
            className="rounded border border-neutral-700 px-3 py-1.5 text-neutral-300 hover:bg-neutral-800"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={!canSubmit}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {pending ? "Adding…" : "Add"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
