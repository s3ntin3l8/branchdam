import { useCallback, useEffect, useRef, useState } from "react";
import type { SavedFilter } from "../../api/types";
import { useDeleteSavedFilter, useRenameSavedFilter, useSavedFilters } from "../../hooks/queries";
import { type useAssetListFilters } from "./useAssetListFilters";

type Filters = ReturnType<typeof useAssetListFilters>;

// SavedFiltersMenu is the "Saved" button in the Assets filter row. Choosing
// an entry replaces the active filters while keeping view settings; each entry
// can also be renamed inline or deleted.
export function SavedFiltersMenu({
  idPrefix,
  filters,
  align = "left",
}: {
  idPrefix: string;
  filters: Filters;
  align?: "left" | "right";
}) {
  const [open, setOpen] = useState(false);
  const [renamingId, setRenamingId] = useState<number | null>(null);
  const [renameDraft, setRenameDraft] = useState("");
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);

  const savedQuery = useSavedFilters({ enabled: open });
  const renameMutation = useRenameSavedFilter();
  const deleteMutation = useDeleteSavedFilter();

  const resetRename = renameMutation.reset;
  const resetDelete = deleteMutation.reset;

  const close = useCallback(
    (returnFocus: boolean) => {
      setOpen(false);
      setRenamingId(null);
      setRenameDraft("");
      resetRename();
      resetDelete();
      if (returnFocus) triggerRef.current?.focus();
    },
    [resetRename, resetDelete],
  );

  useEffect(() => {
    if (!open) return;
    const onPointer = (event: MouseEvent) => {
      if (rootRef.current && event.target instanceof Node && !rootRef.current.contains(event.target)) {
        close(false);
      }
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        // The sticky toolbar also closes on Escape; this popover stops it first.
        event.stopPropagation();
        close(true);
      }
    };
    document.addEventListener("mousedown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, close]);

  const savedFilters = savedQuery.data?.filters ?? [];
  const mutError = renameMutation.error ?? deleteMutation.error;

  const startRename = (entry: SavedFilter) => {
    renameMutation.reset();
    deleteMutation.reset();
    setRenamingId(entry.id);
    setRenameDraft(entry.name);
  };

  const submitRename = (entry: SavedFilter) => {
    const trimmed = renameDraft.trim();
    if (!trimmed || renameMutation.isPending) return;
    renameMutation.mutate(
      { id: entry.id, body: { name: trimmed } },
      {
        onSuccess: () => {
          setRenamingId(null);
          setRenameDraft("");
        },
      },
    );
  };

  const remove = (entry: SavedFilter) => {
    renameMutation.reset();
    deleteMutation.reset();
    if (deleteMutation.isPending) return;
    deleteMutation.mutate(entry.id);
  };

  return (
    <div ref={rootRef} className={align === "right" ? "relative shrink-0" : "relative"}>
      <button
        ref={triggerRef}
        id={`${idPrefix}saved-filters-button`}
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => {
          if (open) close(false);
          else setOpen(true);
        }}
        className="whitespace-nowrap rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 hover:bg-neutral-700"
      >
        Saved
      </button>
      {open && (
        <div
          id={`${idPrefix}saved-filters-popover`}
          role="dialog"
          aria-label="Saved filters"
          className={`absolute ${align === "right" ? "right-0" : "left-0"} z-50 mt-1 w-80 max-w-[calc(100vw-2rem)] rounded border border-neutral-700 bg-neutral-900 p-2 text-xs shadow-lg`}
        >
          {savedQuery.isLoading ? (
            <p className="px-2 py-2 text-neutral-400">Loading…</p>
          ) : savedQuery.isError ? (
            <p role="alert" className="px-2 py-2 text-red-400">
              Could not load saved filters: {savedQuery.error.message}
            </p>
          ) : savedFilters.length === 0 ? (
            <p className="px-2 py-2 text-neutral-500">No saved filters yet.</p>
          ) : (
            <ul className="max-h-72 space-y-1 overflow-y-auto">
              {savedFilters.map((entry) => (
                <li key={entry.id} className="rounded px-1.5 py-1 hover:bg-neutral-800/80">
                  {renamingId === entry.id ? (
                    <form
                      className="flex items-center gap-1.5"
                      onSubmit={(e) => {
                        e.preventDefault();
                        submitRename(entry);
                      }}
                    >
                      <input
                        type="text"
                        aria-label={`Rename ${entry.name}`}
                        value={renameDraft}
                        maxLength={80}
                        autoFocus
                        onChange={(e) => setRenameDraft(e.target.value)}
                        className="min-w-0 flex-1 rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-200 focus:border-neutral-500 focus:outline-none"
                      />
                      <button
                        type="submit"
                        disabled={!renameDraft.trim() || renameMutation.isPending}
                        className="rounded bg-indigo-600 px-2 py-1 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
                      >
                        Save
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          setRenamingId(null);
                          setRenameDraft("");
                        }}
                        className="rounded border border-neutral-700 px-2 py-1 text-neutral-300 hover:bg-neutral-700"
                      >
                        Cancel
                      </button>
                    </form>
                  ) : (
                    <div className="flex items-center gap-1">
                      <button
                        type="button"
                        onClick={() => {
                          filters.applySavedFilter(entry.query);
                          close(false);
                        }}
                        className="min-w-0 flex-1 truncate px-1 py-0.5 text-left text-neutral-200 hover:text-neutral-100"
                      >
                        {entry.name}
                      </button>
                      <button
                        type="button"
                        aria-label={`Rename ${entry.name}`}
                        onClick={() => startRename(entry)}
                        className="shrink-0 rounded px-1.5 py-0.5 text-neutral-400 hover:bg-neutral-700 hover:text-neutral-200"
                      >
                        Rename
                      </button>
                      <button
                        type="button"
                        aria-label={`Delete ${entry.name}`}
                        onClick={() => remove(entry)}
                        disabled={deleteMutation.isPending}
                        className="shrink-0 rounded px-1.5 py-0.5 text-neutral-400 hover:bg-neutral-700 hover:text-red-300 disabled:opacity-50"
                      >
                        Delete
                      </button>
                    </div>
                  )}
                </li>
              ))}
            </ul>
          )}
          {mutError && (
            <p role="alert" className="mt-1 px-2 text-red-400">
              {mutError.message}
            </p>
          )}
        </div>
      )}
    </div>
  );
}
