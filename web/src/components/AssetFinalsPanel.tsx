import { Link } from "react-router";
import type { Asset, LineageResponse } from "../api/types";

/**
 * The clips a finished film is made from, and the films a clip is used in
 * (USED_IN edges, clip to film). Rejected links are ignored; an unreviewed one
 * is marked.
 */
export default function AssetFinalsPanel({ assetId, lineage }: { assetId: number; lineage?: LineageResponse }) {
  const nodes = new Map<number, Asset>((lineage?.nodes ?? []).map((node) => [node.id, node]));
  const edges = (lineage?.edges ?? []).filter((e) => e.relationshipType === "USED_IN" && e.reviewState !== "REJECTED");
  const list = (heading: string, id: string, mine: "sourceNodeId" | "targetNodeId") => {
    const other = mine === "sourceNodeId" ? "targetNodeId" : "sourceNodeId";
    const rows = edges
      .filter((e) => e[mine] === assetId)
      // A timeline linked to its film by name is not one of its clips.
      .filter((e) => !(mine === "targetNodeId" && e.resolver === "resolve_timeline_name" && e.confidence < 1))
      .flatMap((e) => {
        const asset = nodes.get(e[other]);
        return asset ? [{ asset, unreviewed: e.reviewState === "NEEDS_REVIEW" }] : [];
      })
      .sort((a, b) => a.asset.fileName.localeCompare(b.asset.fileName) || a.asset.id - b.asset.id);
    if (rows.length === 0) return null;
    return (
      <section aria-labelledby={id}>
        <h2 id={id} className="mb-2 text-sm font-medium text-neutral-400">
          {heading}
        </h2>
        <ul className="divide-y divide-neutral-800 rounded border border-neutral-800 px-3 text-sm">
          {rows.map(({ asset, unreviewed }) => (
            <li key={asset.id} className="flex items-center justify-between gap-4 py-2">
              <Link to={`/assets/${asset.id}`} className="min-w-0 truncate font-medium text-neutral-200 hover:underline">
                {asset.fileName}
              </Link>
              {unreviewed && <span className="shrink-0 text-xs text-neutral-400">needs review</span>}
            </li>
          ))}
        </ul>
      </section>
    );
  };
  return (
    <>
      {list("Made from", "asset-made-from-heading", "targetNodeId")}
      {list("Used in", "asset-used-in-heading", "sourceNodeId")}
    </>
  );
}
