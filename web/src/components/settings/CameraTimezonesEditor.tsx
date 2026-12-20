import { useContext, useEffect, useMemo, useRef, useState } from "react";
import type { CameraTimezone, SettingsField } from "../../api/types";
import { DirtyFormContext } from "../../hooks/useDirtyFormGuard";
import { ACTION_BUTTON_SIZE_CLASS } from "../form/inputStyles";
import { SaveStatusText } from "./SettingsFieldEditor";
import type { SaveCallbacks, SaveStatus } from "./SettingsFieldEditor";


interface CameraTimezoneDraft {
  camera: string;
  timezone: string;
}

export function CameraTimezonesEditor({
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
  const { markDirty, markClean } = register(field?.key ?? "cameraTimezones");
  // Leaving the page unmounts the editor; clear its dirty mark so the shared
  // guard in the Settings layout does not block the next navigation.
  const markCleanRef = useRef(markClean);
  useEffect(() => {
    markCleanRef.current = markClean;
  });
  useEffect(() => () => markCleanRef.current(), []);
  const current = useMemo(() => {
    if (!field || !Array.isArray(field.value)) return [] as CameraTimezone[];
    return field.value as CameraTimezone[];
  }, [field]);

  const [drafts, setDrafts] = useState<CameraTimezoneDraft[]>(() => current.map((c) => ({ ...c })));
  const [prev, setPrev] = useState(current);
  const [dirty, setDirty] = useState(false);
  const [newCamera, setNewCamera] = useState("");
  const [newZone, setNewZone] = useState("");
  const [status, setStatus] = useState<SaveStatus>(null);
  const edit = () => {
    setDirty(true);
    markDirty();
    setStatus(null);
  };

  if (current !== prev) {
    setPrev(current);
    if (!dirty) setDrafts(current.map((c) => ({ ...c })));
  }

  const canAdd = newCamera.trim() !== "" && newZone.trim() !== "";
  const allFilled = drafts.every((d) => d.camera.trim() !== "" && d.timezone.trim() !== "");
  const canSave = Boolean(field?.editable && dirty && allFilled);

  const update = (index: number, patch: Partial<CameraTimezoneDraft>) => {
    setDrafts((p) => p.map((d, i) => (i === index ? { ...d, ...patch } : d)));
    edit();
  };

  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
      <div className="flex items-center justify-between mb-2">
        <h3 className="text-sm font-semibold uppercase tracking-wider text-neutral-300">Camera Time Zones</h3>
        <div className="flex gap-2">
          {canSave && (
            <button
              type="button"
              onClick={() => {
                const submitted: CameraTimezone[] = drafts.map((d) => ({
                  camera: d.camera.trim(),
                  timezone: d.timezone.trim(),
                }));
                setDirty(false);
                markClean();
                setStatus(null);
                onSave("cameraTimezones", submitted, {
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
              Save Time Zones
            </button>
          )}
          {field?.source === "override" && field.editable && (
            <button
              type="button"
              onClick={() => {
                setDirty(false);
                markClean();
                setStatus(null);
                onRevert("cameraTimezones", {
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
        The IANA time zone (e.g. Europe/Berlin) a camera&apos;s clock shows, for capture times that carry no zone and
        whose file has no GPS position. Keyed by camera serial, falling back to camera model. Applies live to files
        indexed from now on; run the backfill below for the existing ones.
      </p>
      <SaveStatusText status={status} />

      {drafts.length === 0 ? (
        loading ? (
          <p className="mb-4 text-sm text-neutral-400">Loading camera time zones…</p>
        ) : loadFailed ? (
          <p className="mb-4 text-sm text-red-400">Camera time zones are unavailable because settings failed to load.</p>
        ) : (
          <p className="mb-4 text-sm text-neutral-400">No camera time zones configured.</p>
        )
      ) : (
        <div className="overflow-x-auto mb-4">
          <table className="w-full text-left text-sm text-neutral-300">
            <thead className="border-b border-neutral-800 text-xs font-semibold text-neutral-400">
              <tr>
                <th className="pb-2">Camera (Serial or Model)</th>
                <th className="pb-2 w-64">Time Zone</th>
                <th className="pb-2 w-16 text-right">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-800/60 font-mono text-xs">
              {drafts.map((entry, i) => (
                <tr key={i} className="hover:bg-neutral-800/30">
                  <td className="py-2 pr-4">
                    <input
                      type="text"
                      aria-label={`Time zone ${i + 1} camera`}
                      value={entry.camera}
                      onChange={(e) => update(i, { camera: e.target.value })}
                      className="w-full rounded border border-neutral-800 bg-neutral-950 px-2 py-1 text-xs text-neutral-200 focus:border-indigo-500 focus:outline-none"
                    />
                  </td>
                  <td className="py-2 pr-4">
                    <input
                      type="text"
                      aria-label={`Time zone ${i + 1} zone`}
                      value={entry.timezone}
                      onChange={(e) => update(i, { timezone: e.target.value })}
                      className="w-full rounded border border-neutral-800 bg-neutral-950 px-2 py-1 text-xs text-neutral-200 focus:border-indigo-500 focus:outline-none"
                    />
                  </td>
                  <td className="py-2 text-right">
                    <button
                      type="button"
                      onClick={() => {
                        setDrafts((p) => p.filter((_, j) => j !== i));
                        edit();
                      }}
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
          aria-label="New camera serial or model for time zone"
          placeholder="Camera serial or model (e.g. EOS 600D)"
          value={newCamera}
          onChange={(e) => setNewCamera(e.target.value)}
          className="flex-1 min-w-[200px] rounded border border-neutral-800 bg-neutral-950 px-2.5 py-1.5 font-mono text-xs text-neutral-200 placeholder:text-neutral-400 focus:border-indigo-500 focus:outline-none"
        />
        <input
          type="text"
          aria-label="New camera time zone"
          placeholder="IANA zone (e.g. Europe/Berlin)"
          value={newZone}
          onChange={(e) => setNewZone(e.target.value)}
          className="w-64 rounded border border-neutral-800 bg-neutral-950 px-2.5 py-1.5 font-mono text-xs text-neutral-200 placeholder:text-neutral-400 focus:border-indigo-500 focus:outline-none"
        />
        <button
          type="button"
          onClick={() => {
            if (!canAdd) return;
            setDrafts((p) => [...p, { camera: newCamera.trim(), timezone: newZone.trim() }]);
            setNewCamera("");
            setNewZone("");
            edit();
          }}
          disabled={!canAdd}
          className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          Add Time Zone
        </button>
      </div>
    </div>
  );
}
