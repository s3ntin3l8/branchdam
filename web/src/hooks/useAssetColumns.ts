// Which optional asset list columns this browser shows. Like the theme, a
// per-browser preference in localStorage rather than a server setting.
import { useEffect, useState } from "react";
import { ASSET_COLUMNS } from "../lib/assetColumns";

export const ASSET_COLUMNS_STORAGE_KEY = "branchdam.assetColumns";

// The hidden ids are stored next to the visible ones so that a column added
// in a later version, which is in neither list, gets its default.
interface StoredColumns {
  visible: string[];
  hidden: string[];
}

function isStoredColumns(value: unknown): value is StoredColumns {
  if (typeof value !== "object" || value === null) return false;
  const { visible, hidden } = value as Partial<StoredColumns>;
  return Array.isArray(visible) && Array.isArray(hidden);
}

function readStored(): StoredColumns | null {
  try {
    const raw = localStorage.getItem(ASSET_COLUMNS_STORAGE_KEY);
    if (raw === null) return null;
    const parsed: unknown = JSON.parse(raw);
    return isStoredColumns(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

function writeStored(value: StoredColumns | null): void {
  try {
    if (value === null) localStorage.removeItem(ASSET_COLUMNS_STORAGE_KEY);
    else localStorage.setItem(ASSET_COLUMNS_STORAGE_KEY, JSON.stringify(value));
  } catch {
    /* storage unavailable (private mode, quota) -- changes are session-only */
  }
}

function visibleIds(stored: StoredColumns | null): Set<string> {
  return new Set(
    ASSET_COLUMNS.filter((c) => {
      if (stored?.visible.includes(c.id)) return true;
      if (stored?.hidden.includes(c.id)) return false;
      return c.defaultVisible;
    }).map((c) => c.id),
  );
}

export function useAssetColumns() {
  const [stored, setStored] = useState(readStored);
  const visible = visibleIds(stored);
  // Another tab's write fires `storage` here, as for the theme (useTheme).
  useEffect(() => {
    const handler = (event: StorageEvent) => {
      if (event.key !== ASSET_COLUMNS_STORAGE_KEY) return;
      setStored(readStored());
    };
    window.addEventListener("storage", handler);
    return () => window.removeEventListener("storage", handler);
  }, []);
  const save = (next: StoredColumns | null) => {
    writeStored(next);
    setStored(next);
  };
  const setColumnVisible = (id: string, show: boolean) => {
    const shown = (columnId: string) => (columnId === id ? show : visible.has(columnId));
    const ids = ASSET_COLUMNS.map((c) => c.id);
    save({ visible: ids.filter(shown), hidden: ids.filter((columnId) => !shown(columnId)) });
  };
  return { visible, setColumnVisible, reset: () => save(null) };
}
