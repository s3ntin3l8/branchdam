import type { PreviewStateCounts } from "../../api/types";
import { useThumbnailStatus } from "../../hooks/queries";

const counts = (c: PreviewStateCounts) =>
  `${c.pending} pending · ${c.ready} ready · ${c.unsupported} unsupported · ${c.failed} failed`;

export default function ThumbnailStatusCard() {
  const { data: status, isLoading, isError } = useThumbnailStatus({ refetchInterval: 5_000 });

  return (
    <section
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
      aria-labelledby="thumbnail-status-heading"
    >
      <h3 id="thumbnail-status-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Thumbnail status
      </h3>
      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading…</p>
      ) : isError || !status ? (
        <p role="alert" className="text-sm text-red-400">
          Could not load the thumbnail status.
        </p>
      ) : (
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
          <dt className="text-neutral-400">Thumbnails</dt>
          <dd className="text-neutral-200">{counts(status.thumbnails)}</dd>
          <dt className="text-neutral-400">Preview clips</dt>
          <dd className="text-neutral-200">{counts(status.previewClips)}</dd>
        </dl>
      )}
    </section>
  );
}
