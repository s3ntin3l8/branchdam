import { useContext, useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { CameraName, CameraSummary, SettingsField } from "../../api/types";
import { CAMERAS_QUERY_KEY } from "../../hooks/queries";
import { DirtyFormContext } from "../../hooks/useDirtyFormGuard";
import { ACTION_BUTTON_SIZE_CLASS } from "../form/inputStyles";

interface SaveCallbacks {
  onSuccess: () => void;
  onError: (message: string) => void;
}

// A row's edit: the text in its "Show as" input, or a reset that removes the
// user entry so the built-in default (or the raw model) applies again.
interface RowDraft {
  name: string;
  reset: boolean;
}

type Status = { kind: "saved" } | { kind: "error"; message: string; rawModel?: string } | null;

const INPUT_CLASS =
  "w-full min-w-40 rounded border border-neutral-700 bg-neutral-950 px-2 py-1 text-xs text-neutral-100 focus:border-indigo-500 focus:outline-none";

function canonical(list: CameraName[]): string {
  return JSON.stringify([...list].sort((a, b) => a.camera.localeCompare(b.camera)));
}

// entryFor is the cameraNames entry one row needs, or null when the stored
// table already gives the row its name without one.
function entryFor(row: CameraSummary, draft: RowDraft | undefined): CameraName | null {
  if (!draft) return row.source === "user" ? { camera: row.rawModel, name: row.name } : null;
  if (draft.reset) return null;
  const name = draft.name.trim();
  if (row.source === "default" && name === row.name) return null; // the default
  if (row.source === "none" && name === row.rawModel) return null; // no mapping at all
  return { camera: row.rawModel, name };
}

// errorRow maps a server message like `cameraNames[2]: duplicate camera "X"`
// to the camera of that entry in the submitted list.
function errorRow(message: string, submitted: CameraName[]): string | undefined {
  const m = /cameraNames\[(\d+)\]/.exec(message);
  return m ? submitted[Number(m[1])]?.camera : undefined;
}

export function CameraNamesSettings({
  field,
  saving,
  loadFailed,
  onSave,
}: {
  field?: SettingsField;
  saving: boolean;
  loadFailed: boolean;
  onSave: (key: string, value: unknown, cb: SaveCallbacks) => void;
}) {
  const queryClient = useQueryClient();
  const { register } = useContext(DirtyFormContext);
  const { markDirty, markClean } = register("cameraNames");
  // Leaving the page unmounts this editor; clear its dirty mark so the shared
  // guard in the Settings layout does not block the next navigation.
  const markCleanRef = useRef(markClean);
  useEffect(() => {
    markCleanRef.current = markClean;
  });
  useEffect(() => () => markCleanRef.current(), []);
  const cameras = useQuery({ queryKey: CAMERAS_QUERY_KEY, queryFn: () => api.getCameras() });
  const rows = useMemo(() => cameras.data?.cameras ?? [], [cameras.data]);
  const stored = useMemo(
    () => (field && Array.isArray(field.value) ? (field.value as CameraName[]) : []),
    [field],
  );
  const [drafts, setDrafts] = useState<Record<string, RowDraft>>({});
  const [status, setStatus] = useState<Status>(null);

  // Entries for cameras no live asset reports keep their place in the table.
  const submitted = useMemo(() => {
    const listed = new Set(rows.map((r) => r.rawModel));
    const out: CameraName[] = stored.filter((e) => !listed.has(e.camera));
    const seen = new Set<string>();
    for (const row of rows) {
      if (seen.has(row.rawModel)) continue; // one entry per raw model, whatever the make
      seen.add(row.rawModel);
      const entry = entryFor(row, drafts[row.rawModel]);
      if (entry) out.push(entry);
    }
    return out;
  }, [rows, stored, drafts]);

  const emptyRow = rows.some((r) => {
    const d = drafts[r.rawModel];
    return d && !d.reset && d.name.trim() === "";
  });
  const dirty = canonical(submitted) !== canonical(stored);
  const canSave = Boolean(field?.editable && dirty && !emptyRow && !saving);

  const nameOf = (row: CameraSummary): string => {
    const d = drafts[row.rawModel];
    return d ? d.name : row.name;
  };

  const edit = (rawModel: string, draft: RowDraft) => {
    setDrafts((prev) => ({ ...prev, [rawModel]: draft }));
    setStatus(null);
    markDirty();
  };

  const save = () => {
    const sent = submitted;
    setStatus(null);
    onSave("cameraNames", sent, {
      onSuccess: () => {
        setDrafts({});
        markClean();
        setStatus({ kind: "saved" });
        void queryClient.invalidateQueries({ queryKey: CAMERAS_QUERY_KEY });
      },
      onError: (message) => setStatus({ kind: "error", message, rawModel: errorRow(message, sent) }),
    });
  };

  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
      <div className="flex items-center justify-between mb-2 gap-2">
        <h3 className="text-sm font-semibold uppercase tracking-wider text-neutral-300">Camera names</h3>
        <button
          type="button"
          onClick={save}
          disabled={!canSave}
          className={`${ACTION_BUTTON_SIZE_CLASS} border-transparent bg-indigo-600 font-medium text-white hover:bg-indigo-500 disabled:opacity-50`}
        >
          Save camera names
        </button>
      </div>
      <p className="mb-4 text-xs text-neutral-400">
        The name each camera is stored and shown under. Give two raw models the same name to merge them into one
        camera.
      </p>
      {status?.kind === "saved" && (
        <p role="status" className="mb-2 text-xs text-emerald-400">
          Saved
        </p>
      )}
      {status?.kind === "error" && !status.rawModel && (
        <p role="alert" className="mb-2 text-xs text-red-400">
          {status.message}
        </p>
      )}

      {cameras.isLoading ? (
        <p className="mb-4 text-sm text-neutral-400">Loading cameras…</p>
      ) : cameras.isError || loadFailed ? (
        <p className="mb-4 text-sm text-red-400">Camera names are unavailable because they failed to load.</p>
      ) : rows.length === 0 ? (
        <p className="mb-4 text-sm text-neutral-400">No cameras in the library yet.</p>
      ) : (
        <div className="overflow-x-auto mb-4">
          <table className="w-full text-left text-sm text-neutral-300">
            <thead className="border-b border-neutral-800 text-xs font-semibold text-neutral-400">
              <tr>
                <th className="pb-2 pr-3">Make</th>
                <th className="pb-2 pr-3">Raw model</th>
                <th className="pb-2 pr-3 text-right">Files</th>
                <th className="pb-2">Show as</th>
                <th className="pb-2 pl-3 text-right">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-800/60 text-xs">
              {rows.map((row, i) => {
                const draft = drafts[row.rawModel];
                const listId = `camera-names-${i}`;
                const others = Array.from(
                  new Set(
                    rows
                      .filter((r) => r.rawModel !== row.rawModel)
                      .map(nameOf)
                      .filter((n) => n.trim() !== "" && n !== nameOf(row)),
                  ),
                );
                const rowError =
                  status?.kind === "error" && status.rawModel === row.rawModel ? status.message : null;
                const label = `${row.make ? `${row.make} ` : ""}${row.rawModel}`;
                const canReset =
                  row.source === "user" ? !draft?.reset : Boolean(draft) && nameOf(row) !== row.name;
                return (
                  <tr key={`${row.make}\u0000${row.rawModel}`} className="align-top">
                    <td className="py-2 pr-3">{row.make}</td>
                    <td className="py-2 pr-3 font-mono">{row.rawModel}</td>
                    <td className="py-2 pr-3 text-right tabular-nums">{row.count}</td>
                    <td className="py-2">
                      <input
                        type="text"
                        list={listId}
                        aria-label={`Show ${label} as`}
                        aria-invalid={rowError ? true : undefined}
                        placeholder={draft?.reset ? "Default applies after saving" : undefined}
                        value={draft ? draft.name : row.name}
                        disabled={!field?.editable}
                        onChange={(e) => edit(row.rawModel, { name: e.target.value, reset: false })}
                        className={INPUT_CLASS}
                      />
                      <datalist id={listId}>
                        {others.map((n) => (
                          <option key={n} value={n} />
                        ))}
                      </datalist>
                      {rowError && (
                        <p role="alert" className="mt-1 text-xs text-red-400">
                          {rowError}
                        </p>
                      )}
                    </td>
                    <td className="py-2 pl-3 text-right whitespace-nowrap">
                      {row.source === "default" && nameOf(row) === row.name && !draft?.reset && (
                        <span className="mr-2 rounded border border-neutral-700/60 bg-neutral-800 px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide text-neutral-300">
                          Default
                        </span>
                      )}
                      <button
                        type="button"
                        aria-label={`Reset ${label}`}
                        disabled={!field?.editable || !canReset}
                        onClick={() =>
                          edit(
                            row.rawModel,
                            row.source === "user"
                              ? { name: "", reset: true }
                              : { name: row.name, reset: false },
                          )
                        }
                        className={`${ACTION_BUTTON_SIZE_CLASS} border-neutral-700 text-neutral-300 hover:border-neutral-500 disabled:opacity-40`}
                      >
                        Reset
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <p className="text-xs text-neutral-400">
        Existing assets are updated in the background after you save. The original raw model is always kept, so every
        change can be undone.
      </p>
    </div>
  );
}
