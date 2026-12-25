import { useState } from "react";
import { useInheritMetadata, usePreviewInheritMetadata } from "../../hooks/queries";
import ConfirmDialog from "../../components/ConfirmDialog";
import type { Asset, InheritMetadataResponse } from "../../api/types";
import { errorMessage } from "../../lib/errorMessage";

// identityTags are the two tags Plan (internal/metadata) always emits
// regardless of whether there was anything to inherit -- excluded from the
// "N tag(s) inherited" count so re-running against an already-fully-tagged
// child (or one with no eligible parent field at all) doesn't read as
// having inherited something.
const identityTags = new Set(["XMP-dc:Identifier", "XMP-xmpMM:DerivedFromDocumentID"]);

// AssetInheritMetadataControl backs POST /api/v1/assets/{id}/inherit-metadata
// (#54). The endpoint rewrites the child's file in place, so the button no
// longer fires it directly: it first asks for a ?dryRun=1 plan (same
// server-side eligibility checks, nothing written), shows the operator the
// exact tags and the parent they come from, and only writes on Confirm.
// Eligibility failures (no resolved parent, read-only location, ...) come
// back from the dry run with the server's own 409/422 message, surfaced
// as-is rather than re-derived client-side.
export default function AssetInheritMetadataControl({ asset }: { asset: Asset }) {
  const previewInherit = usePreviewInheritMetadata();
  const inheritMetadata = useInheritMetadata();
  const [plan, setPlan] = useState<InheritMetadataResponse | null>(null);
  const [message, setMessage] = useState<string | null>(null);

  const handlePreview = () => {
    setMessage(null);
    inheritMetadata.reset();
    previewInherit.mutate(asset.id, {
      onSuccess: (data) => {
        if (Object.keys(data.inherited).length === 0) {
          setMessage("Nothing new to inherit.");
          return;
        }
        setPlan(data);
      },
    });
  };

  const handleConfirm = () => {
    inheritMetadata.mutate(asset.id, {
      onSuccess: (data) => {
        setPlan(null);
        const count = Object.keys(data.inherited).filter((tag) => !identityTags.has(tag)).length;
        setMessage(count > 0 ? `Inherited ${count} tag${count === 1 ? "" : "s"}.` : "Nothing new to inherit.");
      },
    });
  };

  const plannedTags = plan ? Object.entries(plan.inherited).sort(([a], [b]) => a.localeCompare(b)) : [];

  return (
    <span className="flex items-center gap-2 text-xs">
      {previewInherit.isError && (
        <span className="text-red-400">Cannot inherit: {errorMessage(previewInherit.error)}</span>
      )}
      {message && <span className="text-neutral-400">{message}</span>}
      <button
        type="button"
        onClick={handlePreview}
        disabled={previewInherit.isPending || inheritMetadata.isPending}
        className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
      >
        {previewInherit.isPending ? "Checking…" : "Inherit Metadata"}
      </button>
      {plan && (
        <ConfirmDialog
          titleId="inherit-metadata-title"
          title="Inherit Metadata"
          body={
            <div className="space-y-3">
              <p>
                This rewrites <strong className="text-amber-300">{asset.fileName}</strong> in place, writing these
                tags
                {plan.parentFileName ? (
                  <>
                    {" "}
                    from <strong className="text-neutral-100">{plan.parentFileName}</strong>
                  </>
                ) : null}
                :
              </p>
              <table className="w-full text-left font-mono text-[11px]" aria-label="Tags to be written">
                <thead className="text-neutral-500">
                  <tr>
                    <th className="pr-3 font-normal">Tag</th>
                    <th className="font-normal">Value</th>
                  </tr>
                </thead>
                <tbody>
                  {plannedTags.map(([tag, value]) => (
                    <tr key={tag}>
                      <td className="pr-3 align-top text-neutral-400">{tag}</td>
                      <td className="break-all text-neutral-200">{value}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          }
          confirmLabel="Write Tags"
          pendingLabel="Writing…"
          isPending={inheritMetadata.isPending}
          error={inheritMetadata.isError ? inheritMetadata.error : undefined}
          errorLabel="Inherit failed"
          onConfirm={handleConfirm}
          onCancel={() => setPlan(null)}
        />
      )}
    </span>
  );
}
