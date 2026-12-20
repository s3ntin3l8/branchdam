import type { ReactNode } from "react";
import type { SettingsField } from "../../api/types";
import { SettingsFieldEditor } from "./SettingsFieldEditor";
import type { SaveCallbacks } from "./SettingsFieldEditor";

// SettingsGroupCard is the rounded card every settings group renders: an
// uppercase h3 with the group name over a list of SettingsFieldEditors.
// `children` render after the list inside the card; `body` replaces the
// list (the Map group supplies its own layout).
export function SettingsGroupCard({
  title,
  fields,
  saving,
  secretsAvailable,
  onSave,
  onRevert,
  className = "mb-4",
  body,
  children,
}: {
  title: string;
  fields: SettingsField[];
  saving: boolean;
  secretsAvailable: boolean;
  onSave: (key: string, value: unknown, cb: SaveCallbacks) => void;
  onRevert: (key: string, cb: SaveCallbacks) => void;
  // Spacing utility for the card; the Appearance section stacks it under
  // another card, so it uses "mt-4" instead of the default "mb-4".
  className?: string;
  body?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <div className={`rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 ${className}`}>
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">{title}</h3>
      {body ?? (
        <div>
          {fields.map((f) => (
            <SettingsFieldEditor
              key={f.key}
              field={f}
              saving={saving}
              secretsAvailable={secretsAvailable}
              onSave={onSave}
              onRevert={onRevert}
            />
          ))}
        </div>
      )}
      {children}
    </div>
  );
}
