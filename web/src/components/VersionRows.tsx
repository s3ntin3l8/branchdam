import type { ReactNode } from "react";
import type { Asset, AssetQueryParams } from "../api/types";
import { useAssetStack } from "../hooks/queries";

// VersionRows are the rows under an expanded "+N versions" badge: the
// versions of one asset that match the list's filters.
export default function VersionRows({
  assetId,
  params,
  columnCount,
  renderRow,
}: {
  assetId: number;
  params: AssetQueryParams;
  columnCount: number;
  renderRow: (asset: Asset) => ReactNode;
}) {
  const { data, error } = useAssetStack(assetId, params);
  if (data) return <>{data.assets.map(renderRow)}</>;
  return (
    <tr className="border-b border-neutral-900">
      <td colSpan={columnCount} className="py-2 pl-12 text-xs text-neutral-400">
        {error ? (
          <span role="alert" className="text-red-400">
            Failed to load versions: {error.message}
          </span>
        ) : (
          <span role="status">Loading versions…</span>
        )}
      </td>
    </tr>
  );
}
