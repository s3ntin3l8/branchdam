import { useState } from "react";
import { Link } from "react-router";
import Dialog from "./Dialog";
import NodePickerModal from "./NodePickerModal";
import type { Asset } from "../api/types";
import { useMoveToArchive } from "../hooks/queries";
import { errorMessage } from "../lib/errorMessage";

const buttonClass =
  "rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700 disabled:opacity-40";

// MoveToArchive files a render that is only in exports in the archive, as a
// final or as an edit of an original (docs/curation.md 5.4). Admin only; the
// server refuses anything publishing manages.
export default function MoveToArchive({
  assetId,
  state,
  canBeFinal,
  publishingOff,
}: {
  assetId: number;
  state: "available" | "pending";
  canBeFinal: boolean;
  publishingOff: boolean;
}) {
  const [open, setOpen] = useState(false);
  const move = useMoveToArchive(assetId);

  if (move.isSuccess || state === "pending") {
    return (
      <p className="text-neutral-200">
        Moved to the archive. This file is removed once the new copy is published.{" "}
        {move.data && (
          <Link to={`/assets/${move.data.nodeId}`} className="underline">
            Open the archive copy
          </Link>
        )}
      </p>
    );
  }
  return (
    <div className="space-y-1">
      <button type="button" className={buttonClass} disabled={publishingOff} onClick={() => setOpen(true)}>
        Move to archive
      </button>
      {publishingOff && <p className="text-neutral-400">Turn publishing on to move this file to the archive.</p>}
      {open && (
        <MoveDialog
          move={move}
          canBeFinal={canBeFinal}
          onClose={() => {
            move.reset();
            setOpen(false);
          }}
        />
      )}
    </div>
  );
}

function MoveDialog({
  move,
  canBeFinal,
  onClose,
}: {
  move: ReturnType<typeof useMoveToArchive>;
  canBeFinal: boolean;
  onClose: () => void;
}) {
  const [as, setAs] = useState<"final" | "edit">(canBeFinal ? "final" : "edit");
  const [original, setOriginal] = useState<Asset | null>(null);
  const [picking, setPicking] = useState(false);
  const ready = as === "final" || original !== null;

  const confirm = () => {
    if (as === "final") move.mutate({ as });
    else if (original) move.mutate({ as, originalId: original.id });
  };

  return (
    <>
      <Dialog title="Move to archive" onClose={onClose} dismissible={!move.isPending} portal>
        <div className="space-y-4 text-xs leading-relaxed text-neutral-300">
          <p>
            The file is copied to the archive and published from there. The file in the exports folder is removed only
            after the new copy is verified and published.
          </p>
          <fieldset className="space-y-2" disabled={move.isPending}>
            <legend className="mb-1 font-medium text-neutral-100">File it as</legend>
            {canBeFinal && (
              <label className="flex items-center gap-2">
                <input type="radio" name="move-as" checked={as === "final"} onChange={() => setAs("final")} />
                Final (a finished film)
              </label>
            )}
            <label className="flex items-center gap-2">
              <input type="radio" name="move-as" checked={as === "edit"} onChange={() => setAs("edit")} />
              Edit of an original
            </label>
            {as === "edit" && (
              <div className="flex items-center gap-2 pl-6">
                <button type="button" className={buttonClass} onClick={() => setPicking(true)}>
                  Choose original
                </button>
                <span className="min-w-0 truncate">{original ? original.fileName : "None chosen"}</span>
              </div>
            )}
          </fieldset>
          {move.isError && (
            <p role="alert" className="text-red-400">
              Could not move the file: {errorMessage(move.error)}
            </p>
          )}
          <div className="flex justify-end gap-2 pt-2">
            <button type="button" className={buttonClass} onClick={onClose} disabled={move.isPending}>
              Cancel
            </button>
            <button type="button" className={buttonClass} onClick={confirm} disabled={move.isPending || !ready}>
              {move.isPending ? "Moving…" : "Move"}
            </button>
          </div>
        </div>
      </Dialog>
      <NodePickerModal
        isOpen={picking}
        title="Choose the original"
        onClose={() => setPicking(false)}
        onSelect={(asset) => {
          setOriginal(asset);
          setPicking(false);
        }}
      />
    </>
  );
}
