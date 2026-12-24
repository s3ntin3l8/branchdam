import { useState } from "react";
import { Link } from "react-router";
import { useAssetMetadata } from "../../hooks/queries";
import { AssetQualityBreakdown } from "../../components/AssetQuality";
import type { MetadataConflict } from "../../api/types";
import { parseKeywords, summarizeFileMetadata } from "../../lib/fileMetadata";
import { summarizeVideoProduction } from "../../lib/videoMetadata";

const conflictLabels: Record<string, string> = {
  rating: "Rating",
  label: "Colour label",
  keywords: "Keywords",
  title: "Title",
  description: "Description",
  captureTime: "Capture time",
  gps: "GPS",
};

function MetadataConflictWarning({ conflicts }: { conflicts: MetadataConflict[] }) {
  if (conflicts.length === 0) return null;

  return (
    <details className="mb-3 text-xs">
      <summary className="w-fit cursor-pointer rounded-full border border-amber-800/60 bg-amber-950 px-2.5 py-1 font-medium text-amber-300">
        {conflicts.length} {conflicts.length === 1 ? "metadata conflict" : "metadata conflicts"}
      </summary>
      <ul className="mt-2 w-fit space-y-3 rounded border border-neutral-800 bg-neutral-900 p-3">
        {conflicts.map(({ key, embedded, sidecar }) => (
          <li key={key} className="break-words">
            <p className="mb-1 font-medium text-neutral-200">{conflictLabels[key] ?? key}</p>
            <dl className="grid gap-x-3 gap-y-1 [grid-template-columns:auto_minmax(0,1fr)]">
              <dt className="text-neutral-400">Embedded</dt>
              <dd className="text-neutral-200">{key === "keywords" ? parseKeywords(embedded).join(", ") : embedded}</dd>
              <dt className="text-neutral-400">{key === "captureTime" ? "Sidecar" : "Sidecar (used)"}</dt>
              <dd className="text-neutral-200">{key === "keywords" ? parseKeywords(sidecar).join(", ") : sidecar}</dd>
            </dl>
          </li>
        ))}
      </ul>
    </details>
  );
}

export default function AssetMetadataInspector({ assetId, conflicts }: { assetId: number; conflicts: MetadataConflict[] }) {
  const { data, isLoading, isError } = useAssetMetadata(assetId);
  const [filter, setFilter] = useState("");
  const metadata = data?.metadata.filter((m) =>
    m.source !== "internal" ||
    (!m.key.startsWith("internal:conflict:") && !m.key.startsWith("internal:conflict-sidecar:"))
  ) ?? [];
  const summary = summarizeFileMetadata(metadata);
  const hasSummary = summary.rating !== null || summary.label !== "" || summary.keywords.length > 0;
  const production = summarizeVideoProduction(metadata);

  const filtered = filter.trim()
    ? metadata.filter((m) =>
        m.key.toLowerCase().includes(filter.toLowerCase()) ||
        m.value.toLowerCase().includes(filter.toLowerCase()) ||
        m.source.toLowerCase().includes(filter.toLowerCase())
      )
    : metadata;

  return (
    <section>
      <AssetQualityBreakdown metadata={metadata} />
      <div className="mb-2 flex items-center justify-between">
        <h2 className="text-sm font-medium text-neutral-400">
          Extracted Tags & EXIF ({metadata.length})
        </h2>
        {metadata.length > 0 && (
          <input
            type="search"
            aria-label="Filter tags"
            placeholder="Filter tags…"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            className="rounded border border-neutral-800 bg-neutral-900 px-2 py-1 text-xs text-neutral-200 placeholder:text-neutral-500 focus:outline-none focus:border-neutral-600"
          />
        )}
      </div>

      {hasSummary && (
        // The file's own rating, colour label and keywords, each linking to
        // the asset list filtered by it.
        <div className="mb-2 flex flex-wrap items-center gap-2 text-xs" aria-label="Embedded rating, label and keywords">
          {summary.rating !== null && (
            <Link
              to={summary.rating > 0 ? `/assets?minRating=${summary.rating}` : "/assets"}
              className="rounded border border-neutral-700 px-2 py-0.5 text-amber-300 hover:border-neutral-500"
              title={summary.rating < 0 ? "Rejected" : `${summary.rating} of 5 stars`}
            >
              {summary.rating < 0 ? "Rejected" : summary.rating === 0 ? "No stars" : "★".repeat(summary.rating)}
            </Link>
          )}
          {summary.label && (
            <Link
              to={`/assets?label=${encodeURIComponent(summary.label)}`}
              className="rounded border border-neutral-700 px-2 py-0.5 text-neutral-200 hover:border-neutral-500"
            >
              Label: {summary.label}
            </Link>
          )}
          {summary.keywords.map((kw) => (
            <Link
              key={kw}
              to={`/assets?q=${encodeURIComponent(kw)}`}
              className="rounded-full border border-neutral-700 bg-neutral-900 px-2.5 py-0.5 text-neutral-300 hover:border-neutral-500"
            >
              {kw}
            </Link>
          ))}
        </div>
      )}

      {production.length > 0 && (
        // Frame rate, timecode, HDR and the reel/scene/take naming a video
        // was recorded with (#741), ahead of the raw rows they come from.
        <dl
          className="mb-2 grid grid-cols-[max-content_1fr] gap-x-3 gap-y-0.5 rounded border border-neutral-800 bg-neutral-900/50 px-3 py-2 text-xs"
          aria-label="Video production"
        >
          {production.map((f) => (
            <div key={f.label} className="contents">
              <dt className="text-neutral-500">{f.label}</dt>
              <dd className="font-mono text-neutral-200">
                {f.href ? (
                  <Link to={f.href} className="underline decoration-neutral-600 underline-offset-2 hover:decoration-neutral-300">
                    {f.value}
                  </Link>
                ) : (
                  f.value
                )}
              </dd>
            </div>
          ))}
        </dl>
      )}
      <MetadataConflictWarning conflicts={conflicts} />

      {/* Scrolls on narrow screens, so it takes focus for keyboard users. */}
      <div
        role="region"
        aria-label="Extracted metadata"
        tabIndex={0}
        className="rounded border border-neutral-800 p-3 max-h-96 overflow-y-auto focus:outline-none focus-visible:ring-1 focus-visible:ring-neutral-500"
      >
        {isLoading ? (
          <p className="text-xs text-neutral-500">Loading extracted metadata…</p>
        ) : isError ? (
          <p className="text-xs text-red-400">Failed to load metadata tags.</p>
        ) : metadata.length === 0 ? (
          <p className="text-xs text-neutral-500">No extracted metadata rows found for this asset.</p>
        ) : filtered.length === 0 ? (
          <p className="text-xs text-neutral-500">No tags match &quot;{filter}&quot;.</p>
        ) : (
          <table className="w-full text-left text-xs font-mono">
            <thead className="border-b border-neutral-800 text-neutral-500">
              <tr>
                <th className="py-1 pr-3">Source</th>
                <th className="py-1 pr-3">Key</th>
                <th className="py-1">Value</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-900">
              {filtered.map((m, idx) => (
                <tr key={`${m.source}-${m.key}-${idx}`} className="hover:bg-neutral-900/50">
                  <td className="py-1 pr-3 text-indigo-400">{m.source}</td>
                  <td className="py-1 pr-3 text-neutral-300 font-semibold">{m.key}</td>
                  <td className="py-1 text-neutral-200 break-all">{m.value}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </section>
  );
}
