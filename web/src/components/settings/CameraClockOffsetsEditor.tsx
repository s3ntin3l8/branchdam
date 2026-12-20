import { useContext, useEffect, useMemo, useRef, useState } from "react";
import type { CameraClockOffset, SettingsField } from "../../api/types";
import { DirtyFormContext } from "../../hooks/useDirtyFormGuard";
import { ACTION_BUTTON_SIZE_CLASS } from "../form/inputStyles";
import { SaveStatusText } from "./SettingsFieldEditor";
import type { SaveCallbacks, SaveStatus } from "./SettingsFieldEditor";


interface CameraClockOffsetDraft {
  camera: string;
  offsetText: string;
}

function toOffsetDrafts(offsets: CameraClockOffset[]): CameraClockOffsetDraft[] {
  return offsets.map((entry) => ({
    camera: entry.camera,
    offsetText: String(entry.offsetSeconds),
  }));
}

function isValidOffsetText(raw: string): boolean {
  const trimmed = raw.trim();
  return trimmed !== "" && Number.isInteger(Number(trimmed));
}

export function CameraClockOffsetsEditor({
  field,
  saving,
  loading,
  loadFailed,
  onSave,
  onRevert,
}: {
  field?: SettingsField;
  saving: boolean;
  loading: boolean;
  loadFailed: boolean;
  onSave: (key: string, value: unknown, cb: SaveCallbacks) => void;
  onRevert: (key: string, cb: SaveCallbacks) => void;
}) {
  const { register } = useContext(DirtyFormContext);
  const { markDirty, markClean } = register(field?.key ?? "cameraClockOffsets");
  // Leaving the page unmounts the editor; clear its dirty mark so the shared
  // guard in the Settings layout does not block the next navigation.
  const markCleanRef = useRef(markClean);
  useEffect(() => {
    markCleanRef.current = markClean;
  });
  useEffect(() => () => markCleanRef.current(), []);
  const currentOffsets = useMemo(() => {
    if (!field || !Array.isArray(field.value)) return [] as CameraClockOffset[];
    return field.value as CameraClockOffset[];
  }, [field]);

  const [drafts, setDrafts] = useState<CameraClockOffsetDraft[]>(() => toOffsetDrafts(currentOffsets));
  const [prevOffsets, setPrevOffsets] = useState(currentOffsets);
  const [dirty, setDirty] = useState(false);
  const [newCamera, setNewCamera] = useState("");
  const [newOffsetSeconds, setNewOffsetSeconds] = useState("0");
  const [status, setStatus] = useState<SaveStatus>(null);
  const edit = () => {
    setDirty(true);
    markDirty();
    setStatus(null);
  };

  if (currentOffsets !== prevOffsets) {
    setPrevOffsets(currentOffsets);
    if (!dirty) {
      setDrafts(toOffsetDrafts(currentOffsets));
    }
  }

  const canAdd = newCamera.trim() !== "" && isValidOffsetText(newOffsetSeconds);

  const handleAdd = () => {
    if (!canAdd) return;
    setDrafts((prev) => [
      ...prev,
      { camera: newCamera.trim(), offsetText: String(Number(newOffsetSeconds.trim())) },
    ]);
    setNewCamera("");
    setNewOffsetSeconds("0");
    edit();
  };

  const handleDelete = (index: number) => {
    setDrafts((prev) => prev.filter((_, i) => i !== index));
    edit();
  };

  const handleCameraChange = (index: number, val: string) => {
    setDrafts((prev) => {
      const copy = [...prev];
      copy[index] = { ...copy[index], camera: val };
      return copy;
    });
    edit();
  };

  const handleOffsetChange = (index: number, val: string) => {
    setDrafts((prev) => {
      const copy = [...prev];
      copy[index] = { ...copy[index], offsetText: val };
      return copy;
    });
    edit();
  };

  const allOffsetsValid = drafts.every((d) => isValidOffsetText(d.offsetText));
  const canSave = Boolean(field?.editable && dirty && allOffsetsValid);

  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
      <div className="flex items-center justify-between mb-2">
        <div className="flex items-center gap-2">
          <h3 className="text-sm font-semibold uppercase tracking-wider text-neutral-300">
            Camera Clock Offsets
          </h3>
          {field && (
            <span
              className={`rounded px-1.5 py-0.5 text-[10px] font-medium tracking-wide uppercase ${
                field.source === "override"
                  ? "bg-amber-950/80 text-amber-300 border border-amber-800/60"
                  : "bg-neutral-800 text-neutral-300 border border-neutral-700/60"
              }`}
            >
              {field.source}
            </span>
          )}
        </div>
        <div className="flex gap-2">
          {canSave && (
            <button
              type="button"
              onClick={() => {
                const submitted: CameraClockOffset[] = drafts.map((d) => ({
                  camera: d.camera,
                  offsetSeconds: Number(d.offsetText.trim()),
                }));
                setDirty(false);
                markClean();
                setStatus(null);
                onSave("cameraClockOffsets", submitted, {
                  onSuccess: () => setStatus({ kind: "saved" }),
                  onError: (message) => {
                    setDirty(true);
                    markDirty();
                    setStatus({ kind: "error", message });
                  },
                });
              }}
              disabled={saving}
              className={`${ACTION_BUTTON_SIZE_CLASS} border-transparent bg-indigo-600 font-medium text-white hover:bg-indigo-500 disabled:opacity-50`}
            >
              Save Offsets
            </button>
          )}
          {field?.source === "override" && field.editable && (
            <button
              type="button"
              onClick={() => {
                setDirty(false);
                markClean();
                setStatus(null);
                onRevert("cameraClockOffsets", {
                  onSuccess: () => setStatus({ kind: "reverted" }),
                  onError: (message) => {
                    setDirty(true);
                    markDirty();
                    setStatus({ kind: "error", message });
                  },
                });
              }}
              disabled={saving}
              className={`${ACTION_BUTTON_SIZE_CLASS} border-neutral-700 text-neutral-300 hover:border-neutral-500 disabled:opacity-50`}
            >
              Revert to config
            </button>
          )}
        </div>
      </div>
      <p className="mb-4 text-xs text-neutral-400">
        Seconds added to a camera&apos;s recorded capture time. Keyed by camera serial, or by model for assets without a serial. Existing assets update in batches.
      </p>
      <SaveStatusText status={status} />

      {drafts.length === 0 ? (
        loading ? (
          <p className="mb-4 text-sm text-neutral-400">Loading camera clock offsets…</p>
        ) : loadFailed ? (
          <p className="mb-4 text-sm text-red-400">Camera clock offsets are unavailable because settings failed to load.</p>
        ) : (
          <p className="mb-4 text-sm text-neutral-400">No camera clock offsets configured.</p>
        )
      ) : (
        <div className="overflow-x-auto mb-4">
          <table className="w-full text-left text-sm text-neutral-300">
            <thead className="border-b border-neutral-800 text-xs font-semibold text-neutral-400">
              <tr>
                <th className="pb-2">Camera (Serial or Model)</th>
                <th className="pb-2 w-40">Offset (Seconds)</th>
                <th className="pb-2 w-16 text-right">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-800/60 font-mono text-xs">
              {drafts.map((entry, i) => (
                <tr key={i} className="hover:bg-neutral-800/30">
                  <td className="py-2 pr-4">
                    <input
                      type="text"
                      aria-label={`Offset ${i + 1} camera`}
                      value={entry.camera}
                      onChange={(e) => handleCameraChange(i, e.target.value)}
                      className="w-full rounded border border-neutral-800 bg-neutral-950 px-2 py-1 text-xs text-neutral-200 focus:border-indigo-500 focus:outline-none"
                    />
                  </td>
                  <td className="py-2 pr-4">
                    <input
                      type="number"
                      step={1}
                      aria-label={`Offset ${i + 1} seconds`}
                      value={entry.offsetText}
                      onChange={(e) => handleOffsetChange(i, e.target.value)}
                      className="w-full rounded border border-neutral-800 bg-neutral-950 px-2 py-1 text-xs text-neutral-200 focus:border-indigo-500 focus:outline-none"
                    />
                  </td>
                  <td className="py-2 text-right">
                    <button
                      type="button"
                      onClick={() => handleDelete(i)}
                      className="rounded px-2 py-1 text-xs text-red-400 hover:bg-red-950/40 hover:text-red-300"
                    >
                      Delete
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2 border-t border-neutral-800 pt-3">
        <input
          type="text"
          aria-label="New camera serial or model"
          placeholder="Camera serial or model (e.g. X100V)"
          value={newCamera}
          onChange={(e) => setNewCamera(e.target.value)}
          className="flex-1 min-w-[200px] rounded border border-neutral-800 bg-neutral-950 px-2.5 py-1.5 font-mono text-xs text-neutral-200 placeholder:text-neutral-400 focus:border-indigo-500 focus:outline-none"
        />
        <input
          type="number"
          step={1}
          aria-label="New camera offset in seconds"
          placeholder="Offset seconds (e.g. 7200)"
          value={newOffsetSeconds}
          onChange={(e) => setNewOffsetSeconds(e.target.value)}
          className="w-44 rounded border border-neutral-800 bg-neutral-950 px-2.5 py-1.5 font-mono text-xs text-neutral-200 placeholder:text-neutral-400 focus:border-indigo-500 focus:outline-none"
        />
        <button
          type="button"
          onClick={handleAdd}
          disabled={!canAdd}
          className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          Add Offset
        </button>
      </div>
    </div>
  );
}
