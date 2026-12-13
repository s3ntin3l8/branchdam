import { useId } from "react";
import type { SettingsFieldSource } from "../../api/types";
import { FieldIdsContext } from "./fieldContext";

function ProvenanceChip({ source }: { source: SettingsFieldSource }) {
  if (source === "override") {
    return (
      <span className="rounded-full border border-indigo-700/60 bg-indigo-950/40 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-indigo-300">
        UI override
      </span>
    );
  }
  return (
    <span className="rounded-full border border-neutral-700 bg-neutral-900 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-neutral-400">
      from config.yaml / .env
    </span>
  );
}

interface FieldRowProps {
  // Present for a settings.Field-backed row (SettingsPage), whose registry
  // key is stable and unique; omitted for a StorageHealthPage row, which
  // has no such key and identifies itself by label alone. When present,
  // it becomes a `field-row-<fieldKey>` data-testid so tests can scope a
  // query to one row instead of relying on DOM-structure traversal (e.g.
  // `.closest("div")`) that breaks the moment this component's markup
  // shape changes.
  fieldKey?: string;
  label: string;
  doc?: string;
  source: SettingsFieldSource;
  pendingRestart?: boolean;
  readOnlyReason?: string;
  // false when the row holds no labelable control, only a display value
  // (SettingsPage's ReadOnlyValue for a non-editable field). The label is
  // then a plain element: a <label htmlFor> would point at an id nothing
  // carries. Default true.
  hasControl?: boolean;
  children: React.ReactNode;
}

export function FieldRow({
  fieldKey,
  label,
  doc,
  source,
  pendingRestart,
  readOnlyReason,
  hasControl = true,
  children,
}: FieldRowProps) {
  const baseId = useId();
  const controlId = `${baseId}-control`;
  const labelId = `${baseId}-label`;
  const docId = doc ? `${baseId}-doc` : undefined;
  const reasonId = readOnlyReason ? `${baseId}-reason` : undefined;
  // The control is described by both, so a disabled control also says why.
  const describedBy = [docId, reasonId].filter(Boolean).join(" ") || undefined;
  const labelClass = "text-sm font-medium text-neutral-200";
  return (
    <div
      data-testid={fieldKey ? `field-row-${fieldKey}` : undefined}
      className="border-b border-neutral-800/60 py-3 last:border-b-0"
    >
      <div className="mb-1 flex flex-wrap items-center gap-2">
        {hasControl ? (
          <label id={labelId} htmlFor={controlId} className={labelClass}>
            {label}
          </label>
        ) : (
          <span className={labelClass}>{label}</span>
        )}
        <ProvenanceChip source={source} />
        {pendingRestart && (
          <span className="rounded-full border border-amber-700/60 bg-amber-950/40 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-amber-400">
            Applies on restart
          </span>
        )}
      </div>
      {doc && (
        <p id={docId} className="mb-2 text-xs text-neutral-400">
          {doc}
        </p>
      )}
      <FieldIdsContext.Provider value={hasControl ? { controlId, describedBy, labelId } : null}>{children}</FieldIdsContext.Provider>
      {readOnlyReason && (
        <p id={reasonId} className="mt-1 text-xs text-neutral-400">
          {readOnlyReason}
        </p>
      )}
    </div>
  );
}
