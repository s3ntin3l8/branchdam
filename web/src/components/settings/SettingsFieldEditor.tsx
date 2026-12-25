import { useContext, useEffect, useRef, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { SettingsField } from "../../api/types";
import { DirtyFormContext } from "../../hooks/useDirtyFormGuard";
import { useDebouncedValue } from "../../hooks/useDebouncedValue";
import { FieldRow } from "../form/FieldRow";
import { NumberField } from "../form/NumberField";
import { StringListField } from "../form/StringListField";
import { SecretField } from "../form/SecretField";
import { SelectField } from "../form/SelectField";
import { TextField } from "../form/TextField";
import { ToggleField } from "../form/ToggleField";
import { ACTION_BUTTON_SIZE_CLASS } from "../form/inputStyles";
import { NamingTemplateBuilder } from "./NamingTemplateBuilder";
import { LlmModelField } from "./LlmModelField";
import { SmartSearchModelField, smartSearchModelError } from "./SmartSearchModelField";

// The registry's Field.Validate enum choices (internal/settings/registry_*.go)
// aren't part of the wire DTO -- there's no generated client here (see
// AGENTS.md), so this mirrors the server's oneOf(...) validators by
// hand, same as api/types.ts itself. If a validator's allowed values ever
// change, this map needs updating alongside it; a mismatch only means a
// stale dropdown, since the server is still the one that enforces the rule.
const SELECT_OPTIONS: Record<string, string[]> = {
  logLevel: ["debug", "info", "warn", "error"],
  "workers.fullHashPolicy": ["always", "tier3_and_collision", "never"],
  "retire.onReject": ["ignore", "review", "trash"],
  "retire.onUsedInFinal": ["ignore", "review", "hide_and_review"],
  "assetList.defaultView": ["table", "grid"],
  "assetList.defaultSections": ["day", "month", "year", "place", "camera", "none"],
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
export interface SaveCallbacks {
  onSuccess: () => void;
  onError: (message: string) => void;
}

export type SaveStatus = { kind: "saved" | "reverted" } | { kind: "error"; message: string } | null;

// SaveStatusText is a field's inline save feedback: "Saved" until the
// field is edited again, or the server's error for that field.
export function SaveStatusText({ status }: { status: SaveStatus }) {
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

export function SettingsFieldEditor({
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
