import { useState } from "react";
import Dialog from "../../components/Dialog";
import { useCreateSavedFilter } from "../../hooks/queries";
import { SAVED_FILTER_QUERY_MAX_BYTES } from "./savedFilterQuery";

// SaveFilterDialog saves the current URL filter query string (excluding view
// settings) under a name for the signed-in user.
export default function SaveFilterDialog({
  query,
  onClose,
  onSaved,
}: {
  query: string;
  onClose: () => void;
  onSaved?: () => void;
}) {
  const create = useCreateSavedFilter();
  const [name, setName] = useState("");
  const trimmed = name.trim();
  const queryBytes = new TextEncoder().encode(query).length;
  const tooLong = queryBytes > SAVED_FILTER_QUERY_MAX_BYTES;

  const submit = () => {
    if (!trimmed || tooLong || create.isPending) return;
    create.mutate(
      { name: trimmed, query },
      {
        onSuccess: () => {
          onSaved?.();
          onClose();
        },
      },
    );
  };

  return (
    <Dialog title="Save filter" onClose={onClose} dismissible={!create.isPending}>
      <form
        className="space-y-4 text-xs"
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        <p className="text-neutral-400">
          Saves the current filters for your account. Sort, sections, view and row height are not saved.
        </p>
        <div>
          <label htmlFor="saved-filter-name" className="mb-1 block text-neutral-400">
            Name
          </label>
          <input
            id="saved-filter-name"
            type="text"
            value={name}
            maxLength={80}
            placeholder='e.g. "Drone, 10-bit log, picks"'
            onChange={(e) => setName(e.target.value)}
            autoFocus
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:border-neutral-500 focus:outline-none"
          />
        </div>
        {tooLong && (
          <p role="alert" className="text-red-400">
            This filter is too long to save (maximum 2 KB).
          </p>
        )}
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
            disabled={!trimmed || tooLong || create.isPending}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {create.isPending ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
