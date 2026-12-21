import { useState } from "react";
import type { CollectionQuery } from "../../api/types";
import Dialog from "../../components/Dialog";
import { useCreateCollection } from "../../hooks/queries";

// SaveCollectionDialog saves the list's current filters (not page or
// sort) as a smart collection: a saved search that fills itself.
export default function SaveCollectionDialog({
  query,
  filtersPending,
  onClose,
  onSaved,
}: {
  query: CollectionQuery;
  filtersPending: boolean;
  onClose: () => void;
  onSaved: (id: number) => void;
}) {
  const create = useCreateCollection();
  const [name, setName] = useState("");
  const [shared, setShared] = useState(false);
  const trimmed = name.trim();
  const submit = () => {
    if (!trimmed || filtersPending) return;
    create.mutate(
      { name: trimmed, shared, query },
      { onSuccess: (c) => onSaved(c.id) },
    );
  };
  return (
    <Dialog title="Save as collection" onClose={onClose} dismissible={!create.isPending}>
      <form
        className="space-y-4 text-xs"
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        <p className="text-neutral-400">
          The collection keeps these filters, so footage that matches them later shows up in it on its own.
        </p>
        <div>
          <label htmlFor="collection-name" className="block text-neutral-400 mb-1">
            Name
          </label>
          <input
            id="collection-name"
            value={name}
            maxLength={80}
            onChange={(e) => setName(e.target.value)}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          />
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
            disabled={!trimmed || filtersPending || create.isPending}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {create.isPending ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
