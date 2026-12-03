import { useAssetOcr, useOcrStatus } from "../hooks/queries";
import { formatMediaTime } from "../lib/videoMetadata";

interface AssetOcrPanelProps {
  assetId: number;
  onSeek?: (frameMs: number) => void;
}

// AssetOcrPanel lists the text the OCR worker recognised in an asset's
// frames: a slate, a sign, a title card (docs/ocr.md). It stays out of the
// way until the feature is enabled and the asset has a scan.
export default function AssetOcrPanel({ assetId, onSeek }: AssetOcrPanelProps) {
  const { data: status } = useOcrStatus();
  const { data: ocr, isError } = useAssetOcr(assetId, status?.enabled === true);
  if (!status?.enabled || (!ocr && !isError)) return null;

  const lines = ocr?.lines ?? [];
  return (
    <section aria-labelledby="asset-ocr-heading" className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <h3 id="asset-ocr-heading" className="text-sm font-semibold text-neutral-200">On-screen text</h3>
      {isError && <p className="mt-3 text-sm text-red-400" role="alert">Could not load the on-screen text.</p>}
      {ocr && ocr.state !== "DONE" && (
        <p className="mt-3 text-sm text-neutral-400">
          {ocr.state === "FAILED" ? "Text recognition failed." : "Text recognition skipped."}
          {ocr.error && ` ${ocr.error}`}
        </p>
      )}
      {lines.length > 0 ? (
        <ol className="mt-3 max-h-80 divide-y divide-neutral-800 overflow-y-auto rounded border border-neutral-800">
          {lines.map(({ frameMs, text, confidence }, index) => {
            const time = formatMediaTime(frameMs);
            const content = (
              <>
                <span className={`tabular-nums ${onSeek ? "text-sky-400" : "text-neutral-400"}`}>{time}{" "}</span>
                <span className="text-neutral-200 [overflow-wrap:anywhere]">{text}</span>
                <span className="text-xs tabular-nums text-neutral-500">{Math.round(confidence * 100)}%</span>
              </>
            );
            return (
              <li key={`${frameMs}-${text}-${index}`}>
                {onSeek ? (
                  <button
                    type="button"
                    aria-label={`Seek to ${time} ${text}`}
                    onClick={() => onSeek(frameMs)}
                    className="grid w-full grid-cols-[auto_1fr_auto] items-baseline gap-3 px-3 py-2 text-left text-sm hover:bg-neutral-800 focus-visible:outline focus-visible:-outline-offset-2 focus-visible:outline-sky-400"
                  >
                    {content}
                  </button>
                ) : (
                  <div className="grid grid-cols-[auto_1fr_auto] items-baseline gap-3 px-3 py-2 text-sm">{content}</div>
                )}
              </li>
            );
          })}
        </ol>
      ) : ocr?.state === "DONE" ? (
        <p className="mt-3 text-sm text-neutral-400">No on-screen text detected.</p>
      ) : null}
    </section>
  );
}
