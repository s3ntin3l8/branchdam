import { useState, type FormEvent } from "react";
import { api } from "../api/client";
import type { FaceCluster } from "../api/types";
import Dialog from "./Dialog";
import { errorMessage } from "../lib/errorMessage";

// Shared pieces of the face recognition UI (docs/people.md): the People
// page, a person's page, the Faces review tab and the asset face strip.

/** A face crop (256 px JPEG). An id of 0 means "no crop" (the DTOs coalesce). */
export function FaceCrop({ appearanceId, className = "h-24 w-24" }: { appearanceId?: number; className?: string }) {
  if (!appearanceId) {
    return <div aria-hidden="true" className={`${className} shrink-0 rounded bg-neutral-800`} />;
  }
  return (
    <img
      src={api.faceCropUrl(appearanceId)}
      alt=""
      loading="lazy"
      className={`${className} shrink-0 rounded bg-neutral-800 object-cover`}
    />
  );
}

/**
 * Inline rename: Enter saves, Escape cancels. onSave gets the trimmed name;
 * an existing name merges server-side, which the caller handles.
 */
export function NameEditor({
  current,
  pending,
  onSave,
  onCancel,
  label,
}: {
  current?: string;
  pending: boolean;
  onSave: (name: string) => void;
  onCancel: () => void;
  label: string;
}) {
  const [draft, setDraft] = useState(current ?? "");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const name = draft.trim();
    if (!name || name === current) {
      onCancel();
      return;
    }
    onSave(name);
  };
  return (
    <form onSubmit={submit} className="flex min-w-0 items-center gap-1">
      <input
        aria-label={label}
        autoFocus
        value={draft}
        maxLength={128}
        disabled={pending}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") onCancel();
        }}
        className="min-w-0 flex-1 rounded border border-neutral-700 bg-neutral-950 px-2 py-1 text-sm text-neutral-100 focus:border-indigo-500 focus:outline-none"
      />
    </form>
  );
}

/**
 * A picker of named people, for "Merge into…" and "Move to…". `exclude`
 * drops the current person from the choices.
 */
export function PersonPickerDialog({
  title,
  people,
  exclude,
  confirmLabel,
  pending,
  error,
  onPick,
  onClose,
}: {
  title: string;
  people: FaceCluster[];
  exclude?: number;
  confirmLabel: string;
  pending: boolean;
  error?: unknown;
  onPick: (cluster: FaceCluster) => void;
  onClose: () => void;
}) {
  const choices = people.filter((p) => p.name && p.id !== exclude);
  // The first entry is preselected the first time the list is non-empty (so a
  // list that arrives after the dialog opened still preselects someone), and
  // that default is latched like an explicit pick. Either way the selection is
  // sticky: if that person drops out of a refetched list, nobody is selected
  // and the confirm button stays disabled until the user picks again, rather
  // than silently acting on whoever is now first.
  const [picked, setPicked] = useState<number | null>(null);
  if (picked === null && choices.length > 0) setPicked(choices[0].id);
  const target = choices.find((p) => p.id === picked);
  return (
    <Dialog title={title} onClose={onClose} dismissible={!pending}>
      <div className="space-y-4 text-xs">
        {choices.length === 0 ? (
          <p className="text-neutral-400">There is no named person to choose. Name someone first.</p>
        ) : (
          <label className="block space-y-1 text-neutral-300">
            <span>Person</span>
            <select
              value={target ? target.id : ""}
              onChange={(e) => setPicked(Number(e.target.value))}
              disabled={pending}
              className="block w-full rounded border border-neutral-700 bg-neutral-950 px-2 py-1.5 text-sm text-neutral-100"
            >
              {!target && (
                <option value="" disabled>
                  Choose a person…
                </option>
              )}
              {choices.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </label>
        )}
        {error !== undefined && error !== null && <p className="text-red-400">Failed: {errorMessage(error)}</p>}
        <div className="flex justify-end gap-2 pt-2">
          <button
            type="button"
            onClick={onClose}
            disabled={pending}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-300 hover:bg-neutral-700"
          >
            Cancel
          </button>
          <button
            type="button"
            disabled={!target || pending}
            onClick={() => target && onPick(target)}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {confirmLabel}
          </button>
        </div>
      </div>
    </Dialog>
  );
}

/** A dismissable status line, e.g. "Merged into Anna". */
export function Toast({
  message,
  onDismiss,
  tone = "success",
  action,
}: {
  message: string;
  onDismiss: () => void;
  tone?: "success" | "error";
  action?: { label: string; onClick: () => void; disabled?: boolean };
}) {
  const error = tone === "error";
  return (
    <div
      role={error ? "alert" : "status"}
      className={`flex items-center justify-between gap-3 rounded border px-3 py-2 text-sm ${
        error ? "border-red-800 bg-red-950 text-red-300" : "border-emerald-800 bg-emerald-950 text-emerald-300"
      }`}
    >
      <span>{message}</span>
      <span className="flex shrink-0 items-center gap-3">
        {action && (
          <button
            type="button"
            onClick={action.onClick}
            disabled={action.disabled}
            className="text-xs font-medium underline disabled:opacity-50"
          >
            {action.label}
          </button>
        )}
        <button type="button" onClick={onDismiss} className={`text-xs hover:underline ${error ? "text-red-300" : "text-emerald-400"}`}>
          Dismiss
        </button>
      </span>
    </div>
  );
}
