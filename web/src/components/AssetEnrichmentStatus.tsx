import { Link } from "react-router";
import type { EnrichmentEntry, EnrichmentState } from "../api/types";
import { useAssetEnrichment } from "../hooks/queries";

const ENRICHMENTS = [
  ["faces", "Faces"],
  ["smartSearch", "Search"],
  ["transcript", "Transcript"],
  ["ocr", "OCR"],
  ["summary", "Summary"],
] as const;

const STATE_LABELS: Record<EnrichmentState, string> = {
  done: "done",
  failed: "failed",
  skipped: "skipped",
  pending: "pending",
  notApplicable: "n/a",
  disabled: "off",
};

const STATE_STYLES: Record<EnrichmentState, string> = {
  done: "border-emerald-800 text-emerald-300",
  failed: "border-red-800 text-red-400",
  skipped: "border-neutral-700 text-neutral-300",
  pending: "border-sky-800 text-sky-300",
  notApplicable: "border-neutral-800 text-neutral-400",
  disabled: "border-neutral-800 text-neutral-400",
};

function chipTitle(label: string, entry: EnrichmentEntry): string {
  const parts = [`${label}: ${STATE_LABELS[entry.state]}`];
  if (entry.reason) parts.push(entry.reason);
  if (entry.updatedAt) parts.push(new Date(entry.updatedAt * 1000).toLocaleString());
  return parts.join(" · ");
}

// A compact row of the background enrichments (faces, smart search,
// transcript, OCR, summary) and what each did for this asset. A failed chip
// links to the Processing page, where it can be retried.
export default function AssetEnrichmentStatus({ assetId }: { assetId: number }) {
  const { data } = useAssetEnrichment(assetId);
  if (!data) return null;

  return (
    <section aria-labelledby="asset-enrichment-heading">
      <h2 id="asset-enrichment-heading" className="mb-2 text-sm font-medium text-neutral-400">
        Processing
      </h2>
      <ul className="flex flex-wrap gap-2 text-xs">
        {ENRICHMENTS.map(([key, label]) => {
          const entry = data[key];
          const className = `inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 ${STATE_STYLES[entry.state]}`;
          const content = (
            <>
              <span className="font-medium">{label}</span>
              <span>{STATE_LABELS[entry.state]}</span>
            </>
          );
          return (
            <li key={key}>
              {entry.state === "failed" ? (
                <Link to="/processing" title={chipTitle(label, entry)} className={`${className} hover:bg-neutral-800`}>
                  {content}
                </Link>
              ) : (
                <span title={chipTitle(label, entry)} className={className}>
                  {content}
                </span>
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
