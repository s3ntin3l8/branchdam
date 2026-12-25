import MoveToArchive from "./MoveToArchive";
import type { Asset, PublishAction } from "../api/types";
import { useAssetPublish, useMe, usePublishStatus, useSetPublishOverrides } from "../hooks/queries";
import { errorMessage } from "../lib/errorMessage";
import { PUBLISHING_OFF_NOTE, publishReasonText } from "../lib/publishText";

const COPY_STATES = {
  yes: "Published to Immich",
  pending: "Publishing change pending",
  conflict: "Publish conflict: the file in Immich's folder was changed, so it is left as it is",
} as const;

const buttonClass =
  "rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700 disabled:opacity-40";

// AssetPublishPanel shows whether a file is in Immich and why. Only an admin
// gets the reason and the actions (docs/curation.md 7.1).
export default function AssetPublishPanel({ assetId, publishState }: { assetId: number; publishState: Asset["publishState"] }) {
  const isAdmin = useMe().data?.isAdmin === true;
  const { data, isError, error } = useAssetPublish(assetId, isAdmin);
  const status = usePublishStatus({ enabled: isAdmin });
  const apply = useSetPublishOverrides();
  const off = status.data?.enabled === false;

  let state = publishState ? COPY_STATES[publishState] : "Not published to Immich";
  // While publishing is off the decision is only what would happen.
  if (off && !publishState && data?.state === "published") state = "Will be published once publishing is on";

  const act = (action: PublishAction) => apply.mutate({ ids: [assetId], action });
  const failure = apply.data?.errors[0]?.error;

  return (
    <section aria-label="Publishing" className="space-y-2 rounded-lg border border-neutral-800 bg-neutral-900 p-4 text-xs">
      <h2 className="text-sm font-semibold text-neutral-100">Publishing</h2>
      <p className="text-neutral-200">{state}</p>
      {isAdmin && (
        <>
          {data && <p className="text-neutral-400">{publishReasonText(data)}</p>}
          {data?.detail && data.reason !== "awaiting_export" && <p className="text-amber-300">{data.detail}</p>}
          {isError && (
            <p role="alert" className="text-red-400">
              Could not load the publish state: {errorMessage(error)}
            </p>
          )}
          {data?.awaitingExport && data.reason !== "awaiting_export" && <p className="text-amber-300">Awaiting export: this file has edits that are not exported yet.</p>}
          {data?.outdated && <p className="text-amber-300">Outdated: the edit settings changed after the latest export.</p>}
          {off && <p className="text-amber-300">{PUBLISHING_OFF_NOTE}</p>}
          <div className="flex flex-wrap gap-2">
            <button type="button" className={buttonClass} disabled={apply.isPending} onClick={() => act("publish")}>
              Publish
            </button>
            <button type="button" className={buttonClass} disabled={apply.isPending} onClick={() => act("unpublish")}>
              Unpublish
            </button>
            <button type="button" className={buttonClass} disabled={apply.isPending} onClick={() => act(data?.pinned ? "unpin" : "pin")}>
              {data?.pinned ? "Unpin" : "Pin"}
            </button>
            <button type="button" className={buttonClass} disabled={apply.isPending || !data?.choice} onClick={() => act("clear")}>
              Clear choice
            </button>
          </div>
          <p className="text-neutral-400">Pin keeps the original visible next to its edits.</p>
          {data?.moveNote && <p className="text-amber-300">Moving it to the archive: {data.moveNote}.</p>}
          {data?.move && <MoveToArchive assetId={assetId} state={data.move} canBeFinal={data.moveFinal === true} publishingOff={off} />}
          {(apply.isError || failure) && (
            <p role="alert" className="text-red-400">
              Could not save: {apply.isError ? errorMessage(apply.error) : failure}
            </p>
          )}
        </>
      )}
    </section>
  );
}
