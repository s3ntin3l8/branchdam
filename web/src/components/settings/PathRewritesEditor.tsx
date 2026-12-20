import { useContext, useEffect, useMemo, useRef, useState } from "react";
import type { SettingsField } from "../../api/types";
import { DirtyFormContext } from "../../hooks/useDirtyFormGuard";
import { ACTION_BUTTON_SIZE_CLASS } from "../form/inputStyles";
import { SaveStatusText } from "./SettingsFieldEditor";
import type { SaveCallbacks, SaveStatus } from "./SettingsFieldEditor";


export function PathRewritesEditor({
  field,
  saving,
  loading,
  loadFailed,
  onSave,
  onRevert,
}: {
  field?: SettingsField;
  saving: boolean;
  // The settings fetch is still in flight, or it failed. Either way
  // `field` is absent, which must not read as "no rules configured".
  loading: boolean;
  loadFailed: boolean;
  onSave: (key: string, value: unknown, cb: SaveCallbacks) => void;
  onRevert: (key: string, cb: SaveCallbacks) => void;
}) {
  const { register } = useContext(DirtyFormContext);
  const { markDirty, markClean } = register(field?.key ?? "pathRewrites");
  // Leaving the page unmounts the editor; clear its dirty mark so the shared
  // guard in the Settings layout does not block the next navigation.
  const markCleanRef = useRef(markClean);
  useEffect(() => {
    markCleanRef.current = markClean;
  });
  useEffect(() => () => markCleanRef.current(), []);
  const currentRules = useMemo(() => {
    if (!field || !Array.isArray(field.value)) return [] as Array<{ from: string; to: string }>;
    return field.value as Array<{ from: string; to: string }>;
  }, [field]);

  const [rules, setRules] = useState<Array<{ from: string; to: string }>>(currentRules);
  const [prevRules, setPrevRules] = useState(currentRules);
  const [dirty, setDirty] = useState(false);
  const [newFrom, setNewFrom] = useState("");
  const [newTo, setNewTo] = useState("");
  const [status, setStatus] = useState<SaveStatus>(null);
  const edit = () => {
    setDirty(true);
    setStatus(null);
  };

  if (currentRules !== prevRules) {
    setPrevRules(currentRules);
    if (!dirty) {
      setRules(currentRules);
    }
  }

  const handleAdd = () => {
    if (!newFrom.trim() || !newTo.trim()) return;
    setRules((prev) => [...prev, { from: newFrom.trim(), to: newTo.trim() }]);
    setNewFrom("");
    setNewTo("");
    edit();
  };

  const handleDelete = (index: number) => {
    setRules((prev) => prev.filter((_, i) => i !== index));
    edit();
  };

  const handleUpdate = (index: number, key: "from" | "to", val: string) => {
    setRules((prev) => {
      const copy = [...prev];
      copy[index] = { ...copy[index], [key]: val };
      return copy;
    });
    edit();
  };

  const canSave = field?.editable && dirty;

  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <div className="flex items-center justify-between mb-2">
        <div className="flex items-center gap-2">
          <h3 className="text-sm font-semibold uppercase tracking-wider text-neutral-400">
            Operator Path Rewrites (Tier-1 Resolution)
          </h3>
          {field && (
            <span
              className={`rounded px-1.5 py-0.5 text-[10px] font-medium tracking-wide uppercase ${
                field.source === "override"
                  ? "bg-amber-950/80 text-amber-300 border border-amber-800/60"
                  : "bg-neutral-800/80 text-neutral-400 border border-neutral-700/60"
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
                const submitted = rules;
                setDirty(false);
                markClean();
                setStatus(null);
                onSave("pathRewrites", submitted, {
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
              Save Rewrites
            </button>
          )}
          {field?.source === "override" && field.editable && (
            <button
              type="button"
              onClick={() => {
                setDirty(false);
                markClean();
                setStatus(null);
                onRevert("pathRewrites", {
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
      <p className="mb-4 text-xs text-neutral-500">
        Host-to-container path transformation rules used when resolving project-file references.
      </p>
      <SaveStatusText status={status} />

      {rules.length === 0 ? (
        loading ? (
          <p className="mb-4 text-sm text-neutral-500">Loading path rewrites…</p>
        ) : loadFailed ? (
          <p className="mb-4 text-sm text-red-400">Path rewrites are unavailable because settings failed to load.</p>
        ) : (
          <p className="mb-4 text-sm text-neutral-500">No operator path rewrites configured.</p>
        )
      ) : (
        <div className="overflow-x-auto mb-4">
          <table className="w-full text-left text-sm text-neutral-300">
            <thead className="border-b border-neutral-800 text-xs font-semibold text-neutral-400">
              <tr>
                <th className="pb-2">Original Host Prefix</th>
                <th className="pb-2">Target Container Prefix</th>
                <th className="pb-2 w-16 text-right">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-800/60 font-mono text-xs">
              {rules.map((rw, i) => (
                <tr key={i} className="hover:bg-neutral-800/30">
                  <td className="py-2 pr-4 text-amber-300">
                    <input
                      type="text"
                      aria-label={`Rule ${i + 1} original host prefix`}
                      value={rw.from}
                      onChange={(e) => handleUpdate(i, "from", e.target.value)}
                      className="w-full rounded border border-neutral-800 bg-neutral-950 px-2 py-1 text-xs text-amber-300 focus:border-indigo-500 focus:outline-none"
                    />
                  </td>
                  <td className="py-2 pr-4 text-emerald-300">
                    <input
                      type="text"
                      aria-label={`Rule ${i + 1} target container prefix`}
                      value={rw.to}
                      onChange={(e) => handleUpdate(i, "to", e.target.value)}
                      className="w-full rounded border border-neutral-800 bg-neutral-950 px-2 py-1 text-xs text-emerald-300 focus:border-indigo-500 focus:outline-none"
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
          aria-label="New rule original host prefix"
          placeholder="Original host prefix (e.g. D:\Footage\)"
          value={newFrom}
          onChange={(e) => setNewFrom(e.target.value)}
          className="flex-1 min-w-[200px] rounded border border-neutral-800 bg-neutral-950 px-2.5 py-1.5 font-mono text-xs text-neutral-200 placeholder:text-neutral-600 focus:border-indigo-500 focus:outline-none"
        />
        <input
          type="text"
          aria-label="New rule target container prefix"
          placeholder="Target container prefix (e.g. /storage/projects/Footage/)"
          value={newTo}
          onChange={(e) => setNewTo(e.target.value)}
          className="flex-1 min-w-[200px] rounded border border-neutral-800 bg-neutral-950 px-2.5 py-1.5 font-mono text-xs text-neutral-200 placeholder:text-neutral-600 focus:border-indigo-500 focus:outline-none"
        />
        <button
          type="button"
          onClick={handleAdd}
          disabled={!newFrom.trim() || !newTo.trim()}
          className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          Add Rule
        </button>
      </div>
    </div>
  );
}
