import { Link } from "react-router";
import type { Asset, LineageResponse } from "../api/types";
import { formatBytes } from "../lib/formatBytes";

const COMPANION_EXTENSIONS = new Set(["srt", "lrf", "xmp"]);
const COMPANION_EDGE_TYPES = new Set(["PROXY_OF", "PROJECT_SIDECAR"]);

function isCompanionExt(fileExt: string): boolean {
  return COMPANION_EXTENSIONS.has(fileExt.toLowerCase().replace(/^\./, ""));
}

/**
 * Lists companion files (.srt, .lrf, .xmp) linked from the current asset via
 * non-rejected PROXY_OF or PROJECT_SIDECAR edges in the already-loaded lineage response.
 */
function selectCompanionAssets(assetId: number, lineage?: LineageResponse): Asset[] {
  if (!lineage) return [];
  const nodeById = new Map<number, Asset>();
  for (const node of lineage.nodes) {
    nodeById.set(node.id, node);
  }
  const seen = new Set<number>();
  const companions: Asset[] = [];
  for (const edge of lineage.edges) {
    if (
      !COMPANION_EDGE_TYPES.has(edge.relationshipType) ||
      edge.sourceNodeId !== assetId ||
      edge.reviewState === "REJECTED" ||
      seen.has(edge.targetNodeId)
    ) {
      continue;
    }
    const target = nodeById.get(edge.targetNodeId);
    if (!target || !isCompanionExt(target.fileExt)) {
      continue;
    }
    seen.add(target.id);
    companions.push(target);
  }
  companions.sort((a, b) => a.fileName.localeCompare(b.fileName) || a.id - b.id);
  return companions;
}

interface AssetCompanionsPanelProps {
  assetId: number;
  lineage?: LineageResponse;
}

export default function AssetCompanionsPanel({ assetId, lineage }: AssetCompanionsPanelProps) {
  const companions = selectCompanionAssets(assetId, lineage);
  if (companions.length === 0) return null;

  return (
    <section aria-labelledby="asset-companions-heading">
      <h2 id="asset-companions-heading" className="mb-2 text-sm font-medium text-neutral-400">
        Companion files
      </h2>
      <ul className="divide-y divide-neutral-800 rounded border border-neutral-800 px-3 text-sm">
        {companions.map((companion) => (
          <li key={companion.id} className="flex items-center justify-between gap-4 py-2">
            <Link
              to={`/assets/${companion.id}`}
              className="min-w-0 truncate font-medium text-neutral-200 hover:underline"
            >
              {companion.fileName}
            </Link>
            <span
              className="shrink-0 text-xs text-neutral-400"
              title={`${companion.sizeBytes.toLocaleString()} bytes`}
            >
              {formatBytes(companion.sizeBytes)}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
