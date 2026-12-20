import { useMemo } from "react";
import type { SettingsField } from "../../api/types";
import { usePutSettings, useSettings } from "../../hooks/queries";
import { FALLBACK_PAGE_ID, GROUP_TO_CATEGORY } from "./settingsPages";
import type { SaveCallbacks } from "./SettingsFieldEditor";

// Registry keys with a dedicated editor; they never render as a plain field
// row in their group card.
const DEDICATED_KEYS = new Set(["pathRewrites", "cameraClockOffsets", "cameraTimezones", "cameraNames"]);

type GroupEntry = [group: string, fields: SettingsField[]];

// useSettingsEditor is what a Settings page that edits registry fields calls:
// the settings response, the save/revert handlers (each field reports its own
// outcome inline through SaveCallbacks) and the fields grouped per page.
export function useSettingsEditor() {
  const { data: settings, isLoading, error } = useSettings();
  const put = usePutSettings();

  const handleSave = (key: string, value: unknown, cb: SaveCallbacks) => {
    put.mutate(
      { set: { [key]: value } },
      {
        onSuccess: () => cb.onSuccess(),
        onError: (err: unknown) => cb.onError((err as { message?: string }).message || `Failed to save ${key}`),
      },
    );
  };

  const handleRevert = (key: string, cb: SaveCallbacks) => {
    put.mutate(
      { unset: [key] },
      {
        onSuccess: () => cb.onSuccess(),
        onError: (err: unknown) => cb.onError((err as { message?: string }).message || `Failed to revert ${key}`),
      },
    );
  };

  const byPage = useMemo(() => {
    const pages = new Map<string, Map<string, SettingsField[]>>();
    if (!settings) return pages;
    for (const f of settings.fields) {
      if (DEDICATED_KEYS.has(f.key)) continue;
      if (!GROUP_TO_CATEGORY[f.group]) {
        console.warn(`[Settings] Unrecognized settings group "${f.group}", defaulting to the "${FALLBACK_PAGE_ID}" page`);
      }
      const pageId = GROUP_TO_CATEGORY[f.group] || FALLBACK_PAGE_ID;
      const groups = pages.get(pageId) ?? new Map<string, SettingsField[]>();
      const list = groups.get(f.group) ?? [];
      list.push(f);
      groups.set(f.group, list);
      pages.set(pageId, groups);
    }
    return pages;
  }, [settings]);

  const groupsFor = (pageId: string): GroupEntry[] => Array.from(byPage.get(pageId)?.entries() ?? []);
  const fieldFor = (key: string) => settings?.fields.find((f) => f.key === key);

  return {
    settings,
    isLoading,
    error,
    saving: put.isPending,
    secretsAvailable: settings?.secretsAvailable ?? true,
    put,
    handleSave,
    handleRevert,
    groupsFor,
    fieldFor,
  };
}

export type SettingsEditor = ReturnType<typeof useSettingsEditor>;
