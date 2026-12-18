import { useRef, useState } from "react";
import { useDeleteSettingsLUT, useSettingsLUTs, useUploadSettingsLUT } from "../../hooks/queries";

const DJI_LUT_DOWNLOAD_URL = "https://www.dji.com/mobile/downloads/softwares/dlog-m-to-rec709-lut";

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export default function ThumbnailLutsCard() {
  const { data, isLoading, isError } = useSettingsLUTs();
  const uploadLut = useUploadSettingsLUT();
  const deleteLut = useDeleteSettingsLUT();
  const fileInputsRef = useRef<Record<string, HTMLInputElement | null>>({});
  const [actionError, setActionError] = useState<string | null>(null);

  // Camera LUTs are managed by a later change to this card; show the defaults.
  const luts = (data?.luts ?? []).filter((l) => !l.camera);
  const busy = uploadLut.isPending || deleteLut.isPending;

  const handleFileChange = (profile: string, files: FileList | null) => {
    const file = files?.[0];
    if (!file) return;
    setActionError(null);
    uploadLut.mutate(
      { profile, file },
      {
        onError: (err) => {
          setActionError(err instanceof Error ? err.message : "Could not upload LUT.");
        },
      },
    );
  };

  const handleRemove = (profile: string) => {
    setActionError(null);
    deleteLut.mutate(profile, {
      onError: (err) => {
        setActionError(err instanceof Error ? err.message : "Could not remove LUT.");
      },
    });
  };

  return (
    <section
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
      aria-labelledby="thumbnail-luts-heading"
    >
      <h3 id="thumbnail-luts-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Color LUTs
      </h3>
      <p className="mb-3 text-xs text-neutral-400">
        LUTs are applied to generated thumbnails and preview clips only, never to the original file. Download the
        official D-Log M to Rec.709 <code className="text-neutral-300">.cube</code> LUT from{" "}
        <a
          href={DJI_LUT_DOWNLOAD_URL}
          target="_blank"
          rel="noopener noreferrer"
          className="text-neutral-300 underline hover:text-neutral-200"
        >
          DJI Downloads
        </a>
        .
      </p>

      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading…</p>
      ) : isError ? (
        <p role="alert" className="text-sm text-red-400">
          Could not load color LUT settings.
        </p>
      ) : (
        <div className="space-y-2">
          {luts.map((lut) => (
            <div
              key={lut.profile}
              className="flex flex-wrap items-center justify-between gap-3 rounded border border-neutral-800 bg-neutral-950/40 px-3 py-2 text-sm"
            >
              <div>
                <div className="font-medium text-neutral-200">{lut.label} LUT</div>
                <div className="text-xs text-neutral-400">
                  {lut.configured && lut.fileName
                    ? `${lut.fileName} · ${formatBytes(lut.sizeBytes ?? 0)}`
                    : "No LUT uploaded"}
                </div>
              </div>
              <div className="flex items-center gap-2">
                <input
                  ref={(el) => {
                    fileInputsRef.current[lut.profile] = el;
                  }}
                  type="file"
                  accept=".cube"
                  aria-label={`Select ${lut.label} LUT file`}
                  className="hidden"
                  onChange={(e) => {
                    handleFileChange(lut.profile, e.target.files);
                    e.target.value = "";
                  }}
                />
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => fileInputsRef.current[lut.profile]?.click()}
                  className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
                >
                  {uploadLut.isPending ? "Uploading…" : lut.configured ? "Replace" : "Upload"}
                </button>
                {lut.configured && (
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => handleRemove(lut.profile)}
                    className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-red-400 hover:border-red-500 disabled:opacity-50"
                  >
                    {deleteLut.isPending ? "Removing…" : "Remove"}
                  </button>
                )}
              </div>
            </div>
          ))}
        </div>
      )}

      {actionError && (
        <p role="alert" className="mt-2 text-xs text-red-400">
          {actionError}
        </p>
      )}
    </section>
  );
}
