import { useRef, useState } from "react";
import type { LUTEntry } from "../../api/types";
import {
  useDeleteSettingsLUT,
  useSettingsLUTs,
  useUploadSettingsLUT,
} from "../../hooks/queries";

const DJI_LUT_DOWNLOAD_URL =
  "https://www.dji.com/mobile/downloads/softwares/dlog-m-to-rec709-lut";

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

interface LutRowProps {
  rowKey: string;
  profile: string;
  // Visible title of the row.
  title: string;
  subtitle: string;
  // Accessible-name suffix that tells rows of one profile apart; empty for the default row.
  scope: string;
  // Camera name the row targets; empty for the default row.
  camera: string;
  configured: boolean;
  unused?: boolean;
  inputLabel: string;
  busy: boolean;
  uploading: boolean;
  removing: boolean;
  error: string | null;
  onUpload: (profile: string, camera: string, files: FileList | null) => void;
  onRemove: (profile: string, camera: string) => void;
}

function LutRow(p: LutRowProps) {
  const isCamera = p.camera !== "";
  const inputRef = useRef<HTMLInputElement>(null);
  return (
    <div
      className={`rounded border border-neutral-800 bg-neutral-950/40 px-3 py-2 text-sm ${isCamera ? "ml-4" : ""}`}
      data-testid={`lut-row-${p.rowKey}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2 font-medium text-neutral-200">
            <span className="break-words">{p.title}</span>
            {p.unused && (
              <span className="rounded border border-neutral-700 px-1.5 py-0.5 text-[10px] font-normal uppercase tracking-wide text-neutral-400">
                Unused
              </span>
            )}
          </div>
          <div className="break-words text-xs text-neutral-400">
            {p.subtitle}
          </div>
        </div>
        <div className="flex items-center gap-2">
          <input
            ref={inputRef}
            type="file"
            accept=".cube"
            aria-label={p.inputLabel}
            className="hidden"
            onChange={(e) => {
              p.onUpload(p.profile, p.camera, e.target.files);
              e.target.value = "";
            }}
          />
          <button
            type="button"
            disabled={p.busy}
            onClick={() => inputRef.current?.click()}
            aria-label={
              isCamera
                ? `${p.configured ? "Replace" : "Upload"} LUT ${p.scope}`
                : undefined
            }
            className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
          >
            {p.uploading ? "Uploading…" : p.configured ? "Replace" : "Upload"}
          </button>
          {p.configured && (
            <button
              type="button"
              disabled={p.busy}
              onClick={() => p.onRemove(p.profile, p.camera)}
              aria-label={
                isCamera
                  ? `Remove LUT ${p.scope}; the camera falls back to the default LUT`
                  : undefined
              }
              title={
                isCamera
                  ? "Removes this camera's LUT; the camera falls back to the default LUT"
                  : undefined
              }
              className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-red-400 hover:border-red-500 disabled:opacity-50"
            >
              {p.removing ? "Removing…" : "Remove"}
            </button>
          )}
        </div>
      </div>
      {p.error && (
        <p role="alert" className="mt-2 text-xs text-red-400">
          {p.error}
        </p>
      )}
    </div>
  );
}

export default function ThumbnailLutsCard() {
  const { data, isLoading, isError } = useSettingsLUTs();
  const uploadLut = useUploadSettingsLUT();
  const deleteLut = useDeleteSettingsLUT();
  // The row the last failed action belongs to, with its message.
  const [rowError, setRowError] = useState<{
    key: string;
    message: string;
  } | null>(null);

  const allLuts = data?.luts ?? [];
  const defaults = allLuts.filter((l) => !l.camera);
  const busy = uploadLut.isPending || deleteLut.isPending;
  const rowKeyOf = (profile: string, camera: string) =>
    `${profile}\u0000${camera}`;
  const uploadingKey = uploadLut.isPending
    ? rowKeyOf(
        uploadLut.variables?.profile ?? "",
        uploadLut.variables?.camera ?? "",
      )
    : null;
  const removingKey = deleteLut.isPending
    ? rowKeyOf(
        deleteLut.variables?.profile ?? "",
        deleteLut.variables?.camera ?? "",
      )
    : null;

  const handleFileChange = (
    profile: string,
    camera: string,
    files: FileList | null,
  ) => {
    const file = files?.[0];
    if (!file) return;
    setRowError(null);
    uploadLut.mutate(
      { profile, file, camera },
      {
        onError: (err) => {
          setRowError({
            key: rowKeyOf(profile, camera),
            message:
              err instanceof Error ? err.message : "Could not upload LUT.",
          });
        },
      },
    );
  };

  const handleRemove = (profile: string, camera: string) => {
    setRowError(null);
    deleteLut.mutate(
      { profile, camera },
      {
        onError: (err) => {
          setRowError({
            key: rowKeyOf(profile, camera),
            message:
              err instanceof Error ? err.message : "Could not remove LUT.",
          });
        },
      },
    );
  };

  const renderRow = (
    lut: LUTEntry | undefined,
    profile: string,
    label: string,
    camera: string,
    extra: { title: string; subtitle: string; unused?: boolean },
  ) => {
    const key = rowKeyOf(profile, camera);
    const configured = lut?.configured ?? false;
    return (
      <LutRow
        key={key}
        rowKey={key}
        profile={profile}
        camera={camera}
        title={extra.title}
        subtitle={extra.subtitle}
        unused={extra.unused}
        scope={camera ? `for ${label} on ${camera}` : ""}
        configured={configured}
        inputLabel={
          camera
            ? `Select ${label} LUT file for ${camera}`
            : `Select ${label} LUT file`
        }
        busy={busy}
        uploading={uploadingKey === key}
        removing={removingKey === key}
        error={rowError?.key === key ? rowError.message : null}
        onUpload={handleFileChange}
        onRemove={handleRemove}
      />
    );
  };

  return (
    <section
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
      aria-labelledby="thumbnail-luts-heading"
    >
      <h3
        id="thumbnail-luts-heading"
        className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400"
      >
        Color LUTs
      </h3>
      <p className="mb-3 text-xs text-neutral-400">
        LUTs are applied to generated thumbnails and preview clips only, never
        to the original file. Download the official D-Log M to Rec.709{" "}
        <code className="text-neutral-300">.cube</code> LUT from{" "}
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
      <p className="mb-3 text-xs text-neutral-400">
        A camera LUT overrides the default LUT for that camera. Thumbnails and
        preview clips are regenerated in the background after a change. Renaming
        a camera under Camera names detaches its LUT.
      </p>

      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading…</p>
      ) : isError ? (
        <p role="alert" className="text-sm text-red-400">
          Could not load color LUT settings.
        </p>
      ) : (
        <div className="space-y-4">
          {defaults.map((lut) => {
            const footage =
              data?.footage?.find((f) => f.profile === lut.profile)?.cameras ??
              [];
            const cameraLuts = new Map(
              allLuts
                .filter((l) => l.profile === lut.profile && l.camera)
                .map((l) => [l.camera, l]),
            );
            // Cameras with footage first, then the ones with a LUT but no footage any more.
            const rows = footage.map((f) => ({
              camera: f.camera,
              count: f.count,
            }));
            for (const cam of cameraLuts.keys()) {
              if (!rows.some((r) => r.camera === cam))
                rows.push({ camera: cam, count: 0 });
            }
            return (
              <div key={lut.profile} className="space-y-2">
                {renderRow(lut, lut.profile, lut.label, "", {
                  title: `${lut.label} LUT`,
                  subtitle:
                    lut.configured && lut.fileName
                      ? `${lut.fileName} · ${formatBytes(lut.sizeBytes ?? 0)}`
                      : "No LUT uploaded",
                })}
                {rows.map(({ camera, count }) => {
                  const cam = cameraLuts.get(camera);
                  const unused = count === 0;
                  const lutText =
                    cam?.configured && cam.fileName
                      ? `${cam.fileName}${cam.updatedAt ? ` · ${new Date(cam.updatedAt * 1000).toISOString().slice(0, 10)}` : ""}`
                      : "Uses default";
                  return renderRow(cam, lut.profile, lut.label, camera, {
                    title: camera,
                    subtitle: `${unused ? "No footage" : `${count} ${count === 1 ? "clip" : "clips"}`} · ${lutText}`,
                    unused,
                  });
                })}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
