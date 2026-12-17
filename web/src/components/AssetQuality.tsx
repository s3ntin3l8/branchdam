import type { NodeMetadatum } from "../api/types";
import { useAssetMetadata } from "../hooks/queries";

function qualityValue(metadata: NodeMetadatum[], key: string, max = Infinity) {
  const raw = metadata.find((row) => row.source === "internal" && row.key === `quality:${key}`)?.value.trim();
  const value = Number(raw);
  return raw && Number.isFinite(value) && value >= 0 && value <= max ? value : undefined;
}

function QualityBadge({ score, className = "" }: { score: number; className?: string }) {
  return (
    <span className={`inline-block whitespace-nowrap rounded border border-neutral-700 bg-neutral-800 px-1.5 py-0.5 text-xs tabular-nums text-neutral-300 ${className}`}>
      Quality {score}/100
    </span>
  );
}

/** Badge for a score the caller already has (e.g. `Asset.qualityScore` from a list response); makes no request. */
export function ListedQualityBadge({ score, className }: { score?: number | null; className?: string }) {
  return typeof score === "number" && Number.isFinite(score) && score >= 0 && score <= 100 ? <QualityBadge score={score} className={className} /> : null;
}

/** Fetching badge for responses that carry no score (the similar-assets list). Shares the per-asset metadata query with the detail page and its cache. */
export function AssetQualityBadge({ assetId, className }: { assetId: number; className?: string }) {
  const { data } = useAssetMetadata(assetId);
  const score = qualityValue(data?.metadata ?? [], "score", 100);
  return score === undefined ? null : <QualityBadge score={score} className={className} />;
}

export function AssetQualityBreakdown({ metadata }: { metadata: NodeMetadatum[] }) {
  const score = qualityValue(metadata, "score", 100);
  if (score === undefined) return null;

  const sharpness = qualityValue(metadata, "sharpness");
  const mean = qualityValue(metadata, "exposure_mean", 1);
  const clipped = qualityValue(metadata, "clipped_pct", 100);
  const face = qualityValue(metadata, "face_score", 1);

  return (
    <section aria-labelledby="asset-quality-heading" className="mb-6">
      <div className="mb-2 flex items-center gap-2">
        <h2 id="asset-quality-heading" className="text-sm font-medium text-neutral-400">Quality score</h2>
        <QualityBadge score={score} />
      </div>
      <dl className="grid gap-3 rounded border border-neutral-800 p-3 text-sm sm:grid-cols-3">
        <div>
          <dt className="font-medium text-neutral-200">Sharpness</dt>
          <dd className="text-neutral-300">{sharpness ?? "Unavailable"}</dd>
          <dd className="text-xs text-neutral-400">Higher means more detail in the sharpest sampled frame.</dd>
        </div>
        <div>
          <dt className="font-medium text-neutral-200">Exposure</dt>
          <dd className="text-neutral-300">
            {mean === undefined ? "Unavailable" : `${Number((mean * 100).toFixed(2))}% brightness`}
            {clipped !== undefined && ` · ${clipped}% clipped`}
          </dd>
          <dd className="text-xs text-neutral-400">Midrange brightness and fewer clipped highlights or shadows raise the score.</dd>
        </div>
        <div>
          <dt className="font-medium text-neutral-200">Face score</dt>
          <dd className="text-neutral-300">{face ?? "Unavailable"}</dd>
          <dd className="text-xs text-neutral-400">Larger, confidently detected faces contribute more.</dd>
        </div>
      </dl>
    </section>
  );
}
