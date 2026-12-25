import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, ApiError } from "../api/client";
import type { PublishPreviewInput } from "../api/types";
import { usePublishStatus } from "../hooks/queries";
import { errorMessage } from "../lib/errorMessage";
import { PUBLISHING_OFF_NOTE } from "../lib/publishText";
import Dialog from "./Dialog";

const files = (n: number) => `${n.toLocaleString()} file${n === 1 ? "" : "s"}`;

// PublishConfirmDialog is the dry run every change to a publish rule goes
// through (docs/curation.md 7.2): it shows what the change moves and applies
// it only on confirmation, with that preview's token. A 409 means the set
// changed since, so it previews again.
export default function PublishConfirmDialog({
  title,
  change,
  confirmLabel,
  children,
  onApply,
  onClose,
}: {
  title: string;
  change: PublishPreviewInput;
  confirmLabel: string;
  children?: ReactNode;
  onApply: (token: string) => Promise<unknown>;
  onClose: () => void;
}) {
  const preview = useQuery({
    queryKey: ["publish-preview", change],
    queryFn: () => api.previewPublish(change),
    retry: false,
    gcTime: 0,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const off = usePublishStatus({ enabled: true }).data?.enabled === false;
  const [applying, setApplying] = useState(false);
  const [changed, setChanged] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const confirm = async () => {
    if (!preview.data) return;
    setApplying(true);
    setError(null);
    setChanged(false);
    try {
      await onApply(preview.data.token);
      onClose();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setChanged(true);
        await preview.refetch();
      } else {
        setError(err);
      }
      setApplying(false);
    }
  };

  return (
    <Dialog title={title} onClose={onClose} dismissible={!applying} portal>
      <div className="space-y-3 text-xs text-neutral-300">
        {children}
        {changed && (
          <p role="alert" className="text-amber-300">
            The library changed since the preview. This is the new one.
          </p>
        )}
        {preview.isFetching ? (
          <p role="status">Checking what would change…</p>
        ) : preview.isError ? (
          <p role="alert" className="text-red-400">
            Could not preview: {errorMessage(preview.error)}
          </p>
        ) : preview.data ? (
          <p className="text-sm text-neutral-100">
            {files(preview.data.toPublish)} will appear in Immich, {preview.data.toUnpublish.toLocaleString()} will be removed.
          </p>
        ) : null}
        {off && <p className="text-amber-300">{PUBLISHING_OFF_NOTE}</p>}
        {error !== null && (
          <p role="alert" className="text-red-400">
            Could not apply: {errorMessage(error)}
          </p>
        )}
        <div className="flex justify-end gap-2 pt-2">
          <button
            type="button"
            onClick={onClose}
            disabled={applying}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-300 hover:bg-neutral-700"
          >
            Cancel
          </button>
          <button
            type="button"
            onClick={() => void confirm()}
            disabled={applying || preview.isFetching || !preview.data}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {applying ? "Applying…" : confirmLabel}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
