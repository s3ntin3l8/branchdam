import type { ReactNode } from "react";
import { ApiError } from "../../api/client";
import type { SettingsField } from "../../api/types";
import { SettingsGroupCard } from "./SettingsGroupCard";
import type { SettingsEditor } from "./useSettingsEditor";

// SettingsLoadState is the "Loading settings…" / error line every settings
// page shows under its cards while the registry is loading or failed.
export function SettingsLoadState({ editor }: { editor: SettingsEditor }) {
  const { isLoading, error } = editor;
  return (
    <>
      {isLoading && <p className="text-sm text-neutral-400">Loading settings…</p>}
      {error && (
        <p className="text-sm text-red-400">
          {error instanceof ApiError && error.status === 403
            ? "Admin access is required to view settings."
            : "Failed to load settings."}
        </p>
      )}
    </>
  );
}

// SettingsGroups renders one SettingsGroupCard per registry group the page
// owns (GROUP_TO_CATEGORY), in registry order. `inside` adds cards into a
// group's card, `after` adds siblings after it, `body` replaces its field list.
export function SettingsGroups({
  editor,
  page,
  inside,
  after,
  body,
}: {
  editor: SettingsEditor;
  page: string;
  inside?: Record<string, ReactNode>;
  after?: Record<string, ReactNode>;
  body?: Record<string, (fields: SettingsField[]) => ReactNode>;
}) {
  return (
    <>
      {editor.groupsFor(page).map(([group, fields]) => (
        <div key={group}>
          <SettingsGroupCard
            title={group}
            fields={fields}
            saving={editor.saving}
            secretsAvailable={editor.secretsAvailable}
            onSave={editor.handleSave}
            onRevert={editor.handleRevert}
            body={body?.[group]?.(fields)}
          >
            {inside?.[group]}
          </SettingsGroupCard>
          {after?.[group]}
        </div>
      ))}
    </>
  );
}
