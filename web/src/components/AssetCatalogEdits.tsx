import type { AssetDetail } from "../api/types";
import { catalogAppName, toolDisplayNames } from "../lib/catalogEdits";
import { formatCaptureTime } from "../lib/captureTime";

const editedOnFormat: Intl.DateTimeFormatOptions = { dateStyle: "medium" };

// AssetCatalogEdits is one line per desktop photo catalog that marks the
// asset as edited: the app, the day and the tools it recorded.
export default function AssetCatalogEdits({ asset }: { asset: AssetDetail }) {
  const edits = asset.catalogEdits ?? [];
  if (edits.length === 0) return null;
  return (
    <ul aria-label="Catalog edits" className="space-y-1 text-sm text-neutral-300">
      {edits.map((edit, i) => {
        const date = new Date(edit.editedAt * 1000);
        const tools = toolDisplayNames(edit.tools);
        return (
          <li key={`${edit.app}-${i}`}>
            Edited in {catalogAppName(edit.app)}
            {" · "}
            <time dateTime={date.toISOString()}>{formatCaptureTime(edit.editedAt, undefined, editedOnFormat)}</time>
            {tools.length > 0 && ` · ${tools.join(", ")}`}
          </li>
        );
      })}
    </ul>
  );
}
