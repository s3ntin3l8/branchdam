import { Fragment, useContext, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import { api, ApiError } from "../api/client";
import type { CameraClockOffset, CameraTimezone, SettingsField } from "../api/types";
import { DirtyFormContext, useDirtyFormProvider, useDirtyGuard } from "../hooks/useDirtyFormGuard";
import { useDebouncedValue } from "../hooks/useDebouncedValue";
import { FieldRow } from "../components/form/FieldRow";
import { NumberField } from "../components/form/NumberField";
import { StringListField } from "../components/form/StringListField";
import { SecretField } from "../components/form/SecretField";
import { SelectField } from "../components/form/SelectField";
import { TextField } from "../components/form/TextField";
import { ToggleField } from "../components/form/ToggleField";
import { CameraNamesSettings } from "../components/settings/CameraNamesSettings";
import { RestartServerCard } from "../components/RestartServerButton";
import { SettingsLayout } from "../components/settings/SettingsLayout";
import type { SettingsCategory } from "../components/settings/SettingsLayout";
import { AppearanceSettings } from "../components/settings/AppearanceSettings";
import { MapSettings } from "../components/settings/MapSettings";
import { PlacesSettings } from "../components/settings/PlacesSettings";
import { TagRulesSettings } from "../components/settings/TagRulesSettings";
import FaceStatusCard from "../components/settings/FaceStatusCard";
import SmartSearchStatusCard from "../components/settings/SmartSearchStatusCard";
import TranscribeStatusCard from "../components/settings/TranscribeStatusCard";
import LLMStatusCard from "../components/settings/LLMStatusCard";
import OcrStatusCard from "../components/settings/OcrStatusCard";
import ThumbnailStatusCard from "../components/settings/ThumbnailStatusCard";
import ThumbnailLutsCard from "../components/settings/ThumbnailLutsCard";
import RepathCard from "../components/settings/RepathCard";
import UploadRefileCard from "../components/settings/UploadRefileCard";
import { NamingTemplateBuilder } from "../components/settings/NamingTemplateBuilder";
import { LlmModelField } from "../components/settings/LlmModelField";
import { SmartSearchModelField, smartSearchModelError } from "../components/settings/SmartSearchModelField";
import { useConfig, usePutSettings, useSettings } from "../hooks/queries";
import Dialog from "../components/Dialog";
import AssistantTagRevert from "../components/AssistantTagRevert";
import { ACTION_BUTTON_SIZE_CLASS } from "../components/form/inputStyles";

// The registry's Field.Validate enum choices (internal/settings/registry.go)
// aren't part of the wire DTO -- there's no generated client here (see
// AGENTS.md), so this mirrors the server's two oneOf(...) validators by
// hand, same as api/types.ts itself. If a validator's allowed values ever
// change, this map needs updating alongside it; a mismatch only means a
// stale dropdown, since the server is still the one that enforces the rule.
const SELECT_OPTIONS: Record<string, string[]> = {
  logLevel: ["debug", "info", "warn", "error"],
  "workers.fullHashPolicy": ["always", "tier3_and_collision", "never"],
  "assetList.defaultView": ["table", "grid"],
  "assetList.defaultSections": ["day", "month", "year", "place", "camera", "none"],
};

// eslint-disable-next-line react-refresh/only-export-components
export const CATEGORIES: SettingsCategory[] = [
  { id: "server", label: "Server & Storage" },
  { id: "workers", label: "Workers & Indexing" },
  { id: "integrations", label: "Integrations" },
  { id: "security", label: "Security & Access" },
  { id: "places", label: "Places" },
  { id: "tag-rules", label: "Tag rules" },
  { id: "maintenance", label: "Maintenance" },
  { id: "appearance", label: "Appearance" },
];

// Maps each settings group name to its parent category id.
// eslint-disable-next-line react-refresh/only-export-components
export const GROUP_TO_CATEGORY: Record<string, string> = {
  Server: "server",
  HTTP: "server",
  "Hashing & indexing": "workers",
  Thumbnails: "workers",
  "Cameras & time": "workers",
  "Metadata & lineage": "workers",
  Immich: "integrations",
  "Path Resolution": "integrations",
  Agent: "security",
  Authorization: "security",
  Pruning: "maintenance",
  "Trash & Retention": "maintenance",
  Naming: "maintenance",
  Map: "appearance",
  "Asset list": "appearance",
  Faces: "integrations",
  "Smart search": "integrations",
  Transcription: "integrations",
  LLM: "integrations",
  OCR: "integrations",
};

function ReadOnlyValue({ field }: { field: SettingsField }) {
  let display: string;
  if (field.secret) {
    display = field.hasValue ? "Set (hidden)" : "Not set";
  } else if (field.type === "stringList" || Array.isArray(field.value)) {
    const list = Array.isArray(field.value) ? field.value : [];
    if (list.length > 0) {
      display = list.join(", ");
    } else if (field.key === "authz.groups") {
      display = "(empty -- every authenticated user is admin)";
    } else {
      display = "(empty)";
    }
  } else if (field.value === undefined || field.value === null || field.value === "") {
    display = "(empty)";
  } else {
    display = String(field.value);
  }
  return <p className="rounded border border-neutral-800/60 bg-neutral-950/40 px-3 py-2 text-sm text-neutral-400">{display}</p>;
}

function renderInput(field: SettingsField, draft: unknown, onChange: (value: unknown) => void, secretsAvailable: boolean) {
  if (!field.editable) {
    return <ReadOnlyValue field={field} />;
  }
  if (field.type === "stringList") {
    return <StringListField value={Array.isArray(draft) ? (draft as string[]) : []} onChange={onChange} />;
  }
  if (field.secret) {
    return (
      <SecretField
        hasValue={!!field.hasValue}
        value={draft as string}
        onChange={onChange}
        disabled={!secretsAvailable}
        generatable={field.generatable}
      />
    );
  }
  if (field.key === "smartSearch.model") {
    // Keyed by the saved value: a save remounts it, so the custom input
    // closes when the stored model is a curated one.
    return <SmartSearchModelField key={String(field.value ?? "")} value={draft as string} onChange={onChange} />;
  }
  if (field.key === "llm.model") {
    return <LlmModelField key={String(field.value ?? "")} value={draft as string} onChange={onChange} />;
  }
  const options = SELECT_OPTIONS[field.key];
  if (options) {
    return <SelectField value={draft as string} options={options} onChange={onChange} />;
  }
  switch (field.type) {
    case "bool":
      return <ToggleField checked={draft as boolean} onChange={onChange} />;
    case "int":
      return <NumberField value={draft as number} onChange={onChange} />;
    default:
      return <TextField value={draft as string} onChange={onChange} />;
  }
}

// SaveCallbacks reports one field's save/revert outcome back to the
// editor that started it, so each field shows its own "Saved" or error.
interface SaveCallbacks {
  onSuccess: () => void;
  onError: (message: string) => void;
}

type SaveStatus = { kind: "saved" | "reverted" } | { kind: "error"; message: string } | null;

// SaveStatusText is a field's inline save feedback: "Saved" until the
// field is edited again, or the server's error for that field.
function SaveStatusText({ status }: { status: SaveStatus }) {
  if (!status) return null;
  if (status.kind === "error") {
    return (
      <p role="alert" className="mt-1 text-xs text-red-400">
        {status.message}
      </p>
    );
  }
  return (
    <p role="status" className="mt-1 text-xs text-emerald-400">
      {status.kind === "saved" ? "Saved" : "Reverted to config"}
    </p>
  );
}

function SettingsFieldEditor({
  field,
  saving,
  secretsAvailable,
  onSave,
  onRevert,
}: {
  field: SettingsField;
  saving: boolean;
  secretsAvailable: boolean;
  onSave: (key: string, value: unknown, cb: SaveCallbacks) => void;
  onRevert: (key: string, cb: SaveCallbacks) => void;
}) {
  const { register } = useContext(DirtyFormContext);
  const { markDirty, markClean } = register(field.key);
  // An editor that unmounts (the Map settings move raw fields between the
  // inline and Advanced slots) loses its draft, so it must not stay dirty.
  // register() returns fresh closures every render, so keep the latest in a
  // ref and clean up on unmount only, not on every re-render.
  const markCleanRef = useRef(markClean);
  useEffect(() => {
    markCleanRef.current = markClean;
  });
  useEffect(() => () => markCleanRef.current(), []);
  const isNamingTemplate = field.editable && field.key === "ingest.namingTemplate";
  const baseline = field.secret ? "" : field.value;
  const [prevBaseline, setPrevBaseline] = useState(baseline);
  const [prevSource, setPrevSource] = useState(field.source);
  const [draft, setDraft] = useState<unknown>(baseline);
  const [dirty, setDirty] = useState(false);
  const [status, setStatus] = useState<SaveStatus>(null);

  if (baseline !== prevBaseline || (isNamingTemplate && field.source !== prevSource)) {
    setPrevBaseline(baseline);
    setPrevSource(field.source);
    if (!dirty || draft === baseline) {
      setDraft(baseline);
      setDirty(false);
    }
  }

  const handleChange = (value: unknown) => {
    setDraft(value);
    const changed = !isNamingTemplate || value !== baseline;
    setDirty(changed);
    setStatus(null);
    if (changed) markDirty();
    else markClean();
  };

  const secretEmpty = field.secret && draft === "";
  const secretBlocked = field.secret && !secretsAvailable;
  const numberInvalid = field.type === "int" && typeof draft === "number" && Number.isNaN(draft);
  // A custom model name the server's validator rejects would only bounce
  // off it with a 400; the field shows why instead.
  const modelInvalid =
    field.key === "smartSearch.model" && typeof draft === "string" && smartSearchModelError(draft) !== null;
  const template = isNamingTemplate ? String(draft ?? "") : "";
  const debouncedTemplate = useDebouncedValue(template);
  const preview = useQuery({
    queryKey: ["settings", "namingTemplatePreview", isNamingTemplate ? debouncedTemplate : null],
    queryFn: ({ signal }) => api.previewNamingTemplate(debouncedTemplate, signal),
    enabled: isNamingTemplate,
    placeholderData: keepPreviousData,
    retry: false,
  });
  const previewCurrent = template === debouncedTemplate && !preview.isPlaceholderData;
  const templateValid = previewCurrent && preview.isSuccess && preview.data.errors.length === 0;
  const canSave = field.editable && dirty && !secretEmpty && !secretBlocked && !numberInvalid && !modelInvalid
    && (!isNamingTemplate || templateValid);

  return (
    <FieldRow
      fieldKey={field.key}
      label={field.label}
      doc={field.doc}
      source={field.source}
      pendingRestart={field.pendingRestart}
      readOnlyReason={field.readOnlyReason}
      // renderInput gives a non-editable field a ReadOnlyValue <p>, not a
      // control, so its row must not render a <label htmlFor>.
      hasControl={field.editable && !isNamingTemplate}
    >
      <div className={isNamingTemplate ? "space-y-3" : "flex items-start gap-2"}>
        <div className="flex-1">
          {isNamingTemplate ? (
            <NamingTemplateBuilder
              value={template}
              onChange={handleChange}
              preview={preview.data}
              checking={!previewCurrent || preview.isPending}
              failed={previewCurrent && preview.isError}
              retry={() => void preview.refetch()}
            />
          ) : renderInput(field, draft, handleChange, secretsAvailable)}
        </div>
        <div className="flex shrink-0 gap-1">
          {(canSave || isNamingTemplate) && (
            <button
              type="button"
              onClick={() => {
                const submitted = draft;
                setDirty(false);
                markClean();
                if (field.secret) setDraft("");
                setStatus(null);
                onSave(field.key, submitted, {
                  onSuccess: () => setStatus({ kind: "saved" }),
                  onError: (message) => {
                    setDirty(true);
                    markDirty();
                    if (field.secret) setDraft(submitted);
                    setStatus({ kind: "error", message });
                  },
                });
              }}
              disabled={saving || !canSave}
              className={`${ACTION_BUTTON_SIZE_CLASS} border-transparent bg-indigo-600 font-medium text-white hover:bg-indigo-500 disabled:opacity-50`}
            >
              Save
            </button>
          )}
          {field.source === "override" && field.editable && (
            <button
              type="button"
              onClick={() => {
                setDirty(false);
                markClean();
                setStatus(null);
                onRevert(field.key, {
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
      <SaveStatusText status={status} />
    </FieldRow>
  );
}

function PathRewritesEditor({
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

function CameraClockOffsetsEditor({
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

interface CameraTimezoneDraft {
  camera: string;
  timezone: string;
}

function CameraTimezonesEditor({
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

function CaptureTimezoneBackfillCard() {
  const run = useMutation({ mutationFn: () => api.runCaptureTimezoneBackfill() });
  return (
    <div className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Capture-time zone backfill</h3>
      <p className="mb-3 text-xs text-neutral-500">
        Re-read every capture time that carries no zone in the zone it was taken in: the asset&apos;s own GPS position
        first, then its camera&apos;s time zone, then the zone of geotagged files shot around the same time, then the default time zone. Runs in the background and is listed under
        Ingest Jobs; running it again changes nothing that is already right.
      </p>
      <button
        type="button"
        onClick={() => run.mutate()}
        disabled={run.isPending}
        className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
      >
        {run.isPending ? "Starting backfill…" : "Run capture-time backfill"}
      </button>
      <div aria-live="polite" aria-atomic="true" className="text-sm text-neutral-300">
        {run.data && (
          <p className="mt-3">
            Started job #{run.data.jobId}.{" "}
            <Link to="/jobs" className="text-indigo-400 hover:text-indigo-300">
              Open Ingest Jobs
            </Link>
          </p>
        )}
      </div>
      {run.isError && <p role="alert" className="mt-3 text-sm text-red-400">{run.error.message}</p>}
    </div>
  );
}

function ThumbnailRetryCard() {
  const retry = useMutation({ mutationFn: () => api.retryFailedThumbnails() });
  const requeued = retry.data?.requeued;

  return (
    <div className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Thumbnail recovery</h3>
      <p className="mb-3 text-xs text-neutral-500">
        Queue failed and unsupported thumbnails for another generation attempt.
      </p>
      <button
        type="button"
        onClick={() => retry.mutate()}
        disabled={retry.isPending}
        className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
      >
        {retry.isPending ? "Queueing thumbnails…" : "Retry failed thumbnails"}
      </button>
      <div aria-live="polite" aria-atomic="true" className="text-sm text-neutral-300">
        {requeued !== undefined && (
          <p className="mt-3">
            {requeued === 0
              ? "No thumbnails eligible for retry."
              : `Queued ${requeued} ${requeued === 1 ? "thumbnail" : "thumbnails"} for retry.`}
          </p>
        )}
      </div>
      {retry.isError && <p role="alert" className="mt-3 text-sm text-red-400">{retry.error.message}</p>}
    </div>
  );
}

export default function SettingsPage() {
  const { data: config, isLoading: configLoading } = useConfig();
  const { data: settings, isLoading: settingsLoading, error: settingsError } = useSettings();
  const putSettings = usePutSettings();
  const { dirtyCount, register } = useDirtyFormProvider();
  const blocker = useDirtyGuard(dirtyCount);
  const dirtyContextValue = useMemo(() => ({ dirtyCount, register }), [dirtyCount, register]);
  // __BRANCHDAM_BUILD__ is inlined by Vite's `define` at build time
  // (see vite.config.ts) and typed via vite-env.d.ts. Always present
  // at runtime in the SPA; the empty-string fallback covers vitest's
  // default env, where Vite's define doesn't substitute the global.
  const clientBuildId: string =
    typeof __BRANCHDAM_BUILD__ === "string" ? __BRANCHDAM_BUILD__ : "";

  // resolveBuildId() appends `-dirty` whenever the working tree has
  // any uncommitted change, and Vite applies `define` in dev as well
  // as build -- so under `make dev-web` / `make dev-all` the client
  // value carries `-dirty` even on a perfectly healthy setup, while
  // the server's BUILD_ID only gets `-dirty` after a real `npm run
  // build`. Strip the suffix before comparing so the mismatch hint
  // doesn't fire on a dirty dev tree.
  const normalizeBuildId = (id: string): string => id.replace(/-dirty$/, "");

  const pathRewritesField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "pathRewrites");
  }, [settings]);

  const cameraClockOffsetsField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "cameraClockOffsets");
  }, [settings]);

  const cameraNamesField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "cameraNames");
  }, [settings]);

  const cameraTimezonesField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "cameraTimezones");
  }, [settings]);

  const grouped = useMemo(() => {
    if (!settings) return [] as Array<[string, SettingsField[]]>;
    const byGroup = new Map<string, SettingsField[]>();
    for (const f of settings.fields) {
      if (f.key === "pathRewrites") continue; // Rendered in dedicated PathRewritesEditor
      if (f.key === "cameraClockOffsets") continue; // Rendered in dedicated CameraClockOffsetsEditor
      if (f.key === "cameraTimezones") continue; // Rendered in dedicated CameraTimezonesEditor
      if (f.key === "cameraNames") continue; // Rendered in dedicated CameraNamesSettings
      const list = byGroup.get(f.group) ?? [];
      list.push(f);
      byGroup.set(f.group, list);
    }
    return Array.from(byGroup.entries());
  }, [settings]);

  // Each field reports its own outcome inline (SaveCallbacks); there is
  // no page-level error banner to scroll back up to.
  const handleSave = (key: string, value: unknown, cb: SaveCallbacks) => {
    putSettings.mutate(
      { set: { [key]: value } },
      {
        onSuccess: () => cb.onSuccess(),
        onError: (err: unknown) => cb.onError((err as { message?: string }).message || `Failed to save ${key}`),
      }
    );
  };

  const handleRevert = (key: string, cb: SaveCallbacks) => {
    putSettings.mutate(
      { unset: [key] },
      {
        onSuccess: () => cb.onSuccess(),
        onError: (err: unknown) => cb.onError((err as { message?: string }).message || `Failed to revert ${key}`),
      }
    );
  };

  // Group the grouped fields by category for rendering.
  const categoryGroups = useMemo(() => {
    const byCategory = new Map<string, Array<[string, SettingsField[]]>>();
    for (const cat of CATEGORIES) {
      byCategory.set(cat.id, []);
    }
    for (const [group, fields] of grouped) {
      if (!GROUP_TO_CATEGORY[group]) {
        console.warn(`[SettingsPage] Unrecognized settings group "${group}", defaulting to "server" category`);
      }
      const catId = GROUP_TO_CATEGORY[group] || "server";
      const targetCatId = byCategory.has(catId) ? catId : "server";
      byCategory.get(targetCatId)!.push([group, fields]);
    }
    return byCategory;
  }, [grouped]);

  return (
    <DirtyFormContext.Provider value={dirtyContextValue}>
    <div className="p-6">
      <h1 className="mb-6 text-xl font-semibold text-neutral-100">System Settings</h1>
      <AssistantTagRevert />

      {settings && (settings.pendingRestart?.length ?? 0) > 0 && (
        <div className="mb-6 rounded-lg border border-amber-800/60 bg-amber-950/30 p-4 text-sm text-amber-300">
          <span className="font-semibold">Restart required</span> to apply: {settings.pendingRestart.join(", ")}
        </div>
      )}

      {settings && !settings.secretsAvailable && (
        <div className="mb-6 rounded-lg border border-red-800/60 bg-red-950/30 p-4 text-sm text-red-300">
          Secret storage is unavailable (<span className="font-mono">BRANCHDAM_SECRET_KEY</span> is not set) -- secret
          fields cannot be changed until it is configured.
        </div>
      )}

      <SettingsLayout categories={CATEGORIES}>
        {/* Server & Storage */}
        <section id="server" data-settings-section="server" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Server & Storage</h2>
          <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
            <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Server Info</h3>
            <p className="text-sm text-neutral-200">
              Version: <span className="font-mono text-emerald-400">{configLoading ? "Loading…" : config?.version || "unknown"}</span>
            </p>
            <p className="text-sm text-neutral-200">
              UI build:{" "}
              <span
                className="font-mono text-emerald-400"
                data-testid="spa-build-id"
                title="Inlined into this SPA bundle at build time; if it does not match the UI build reported by the server, you are looking at a stale browser cache or an old embedded SPA."
              >
                {clientBuildId || "unknown"}
              </span>
              {config &&
                config.spaBuildId &&
                normalizeBuildId(config.spaBuildId) !== normalizeBuildId(clientBuildId) && (
                  <span
                    className="ml-3 text-amber-400"
                    data-testid="spa-build-mismatch"
                    title="The running binary's embedded SPA is older than the SPA this browser is currently executing. Pull a new image / re-run `make build-embed` and hard-refresh."
                  >
                    (server embeds {config.spaBuildId})
                  </span>
                )}
            </p>
          </div>
          {categoryGroups.get("server")?.map(([group, fields]) => (
            <div key={group} className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
              <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{group}</h3>
              <div>
                {fields.map((f) => (
                  <SettingsFieldEditor
                    key={f.key}
                    field={f}
                    saving={putSettings.isPending}
                    secretsAvailable={settings?.secretsAvailable ?? true}
                    onSave={handleSave}
                    onRevert={handleRevert}
                  />
                ))}
              </div>
            </div>
          ))}
        </section>

        {/* Workers & Indexing */}
        <section id="workers" data-settings-section="workers" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Workers & Indexing</h2>
          {categoryGroups.get("workers")?.map(([group, fields]) => (
            <div key={group} className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
              <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{group}</h3>
              <div>
                {fields.map((f) => (
                  <SettingsFieldEditor
                    key={f.key}
                    field={f}
                    saving={putSettings.isPending}
                    secretsAvailable={settings?.secretsAvailable ?? true}
                    onSave={handleSave}
                    onRevert={handleRevert}
                  />
                ))}
              </div>
              {group === "Thumbnails" && (
                <>
                  <ThumbnailStatusCard />
                  <ThumbnailLutsCard />
                </>
              )}
            </div>
          ))}
          <CameraClockOffsetsEditor
            field={cameraClockOffsetsField}
            saving={putSettings.isPending}
            loading={settingsLoading}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
            onRevert={handleRevert}
          />
          <CameraNamesSettings
            field={cameraNamesField}
            saving={putSettings.isPending}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
          />
          <CameraTimezonesEditor
            field={cameraTimezonesField}
            saving={putSettings.isPending}
            loading={settingsLoading}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
            onRevert={handleRevert}
          />
          <CaptureTimezoneBackfillCard />
        </section>

        {/* Integrations */}
        <section id="integrations" data-settings-section="integrations" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Integrations</h2>
          <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
            <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Companion Pairing</h3>
            <p className="mb-3 text-sm text-neutral-200">
              Manage paired mobile devices (Android, iOS), rotate keys, and revoke lost devices.
            </p>
            <Link
              to="/companion"
              className="inline-block rounded bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
            >
              Open Companion Pairing
            </Link>
          </div>
          {categoryGroups.get("integrations")?.map(([group, fields]) => (
            <Fragment key={group}>
            <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
              <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{group}</h3>
              <div>
                {fields.map((f) => (
                  <SettingsFieldEditor
                    key={f.key}
                    field={f}
                    saving={putSettings.isPending}
                    secretsAvailable={settings?.secretsAvailable ?? true}
                    onSave={handleSave}
                    onRevert={handleRevert}
                  />
                ))}
              </div>
            </div>
            {group === "Faces" && <FaceStatusCard />}
            {group === "Smart search" && <SmartSearchStatusCard />}
            {group === "Transcription" && <TranscribeStatusCard />}
            {group === "LLM" && <LLMStatusCard />}
            {group === "OCR" && <OcrStatusCard />}
            </Fragment>
          ))}
          <PathRewritesEditor
            field={pathRewritesField}
            saving={putSettings.isPending}
            loading={settingsLoading}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
            onRevert={handleRevert}
          />
        </section>

        {/* Security & Access */}
        <section id="security" data-settings-section="security" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Security & Access</h2>
          {categoryGroups.get("security")?.map(([group, fields]) => (
            <div key={group} className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
              <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{group}</h3>
              <div>
                {fields.map((f) => (
                  <SettingsFieldEditor
                    key={f.key}
                    field={f}
                    saving={putSettings.isPending}
                    secretsAvailable={settings?.secretsAvailable ?? true}
                    onSave={handleSave}
                    onRevert={handleRevert}
                  />
                ))}
              </div>
            </div>
          ))}
        </section>

        {/* Places */}
        <section id="places" data-settings-section="places" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Places</h2>
          <PlacesSettings />
        </section>

        {/* Tag rules */}
        <section id="tag-rules" data-settings-section="tag-rules" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Tag rules</h2>
          <TagRulesSettings />
        </section>

        {/* Maintenance */}
        <section id="maintenance" data-settings-section="maintenance" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Maintenance</h2>
          {categoryGroups.get("maintenance")?.map(([group, fields]) => (
            <div key={group} className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
              <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{group}</h3>
              <div>
                {fields.map((f) => (
                  <SettingsFieldEditor
                    key={f.key}
                    field={f}
                    saving={putSettings.isPending}
                    secretsAvailable={settings?.secretsAvailable ?? true}
                    onSave={handleSave}
                    onRevert={handleRevert}
                  />
                ))}
              </div>
            </div>
          ))}
          <RepathCard />
          <UploadRefileCard />
          <ThumbnailRetryCard />
          <RestartServerCard />
        </section>

        {/* Appearance */}
        <section id="appearance" data-settings-section="appearance" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Appearance</h2>
          <AppearanceSettings />
          {categoryGroups.get("appearance")?.map(([group, fields]) => (
            <div key={group} className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mt-4">
              <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{group}</h3>
              {group === "Map" && settings ? (
                <MapSettings
                  fields={fields}
                  saving={putSettings.isPending}
                  onSave={(set, cb) =>
                    putSettings.mutate(
                      { set },
                      {
                        onSuccess: () => cb.onSuccess(),
                        onError: (err: unknown) =>
                          cb.onError((err as { message?: string }).message || "Failed to save map settings"),
                      }
                    )
                  }
                  renderField={(f) => (
                    <SettingsFieldEditor
                      key={f.key}
                      field={f}
                      saving={putSettings.isPending}
                      secretsAvailable={settings?.secretsAvailable ?? true}
                      onSave={handleSave}
                      onRevert={handleRevert}
                    />
                  )}
                />
              ) : (
                <div>
                  {fields.map((f) => (
                    <SettingsFieldEditor
                      key={f.key}
                      field={f}
                      saving={putSettings.isPending}
                      secretsAvailable={settings?.secretsAvailable ?? true}
                      onSave={handleSave}
                      onRevert={handleRevert}
                    />
                  ))}
                </div>
              )}
            </div>
          ))}
        </section>

        {/* Loading / error states */}
        {settingsLoading && (
          <p className="text-sm text-neutral-400">Loading settings…</p>
        )}
        {settingsError && (
          <p className="text-sm text-red-400">
            {settingsError instanceof ApiError && settingsError.status === 403
              ? "Admin access is required to view settings."
              : "Failed to load settings."}
          </p>
        )}
      </SettingsLayout>
    </div>
    {blocker.state === "blocked" && (
      <Dialog
        title="Unsaved Changes"
        onClose={() => blocker.reset()}
        overlayClassName="z-50 bg-black/60"
        panelClassName="w-full max-w-sm rounded-lg border border-neutral-800 bg-neutral-900 p-6 shadow-xl"
        titleClassName="text-lg font-semibold text-neutral-100 mb-2"
      >
        <p className="text-sm text-neutral-400 mb-4">
          You have unsaved settings changes. Leave without saving?
        </p>
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={() => blocker.reset()}
            className="rounded bg-neutral-800 px-4 py-2 text-sm text-neutral-300 hover:bg-neutral-700"
          >
            Stay
          </button>
          <button
            type="button"
            onClick={() => blocker.proceed()}
            className="rounded bg-red-700 px-4 py-2 text-sm text-white hover:bg-red-600"
          >
            Leave
          </button>
        </div>
      </Dialog>
    )}
    </DirtyFormContext.Provider>
  );
}
