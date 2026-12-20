import type { SettingsField } from "../../api/types";
import {
  FALLBACK_PAGE_ID,
  GROUP_TO_CATEGORY,
  hasFieldRow,
  type SettingsCategory,
} from "./settingsPages";

// One filter hit: a whole page (matched by its title) or a registry field on a
// page. `fieldKey` is the `field-row-<key>` the page renders, when it is a field.
export interface SettingsSearchResult {
  id: string;
  page: SettingsCategory;
  fieldKey?: string;
  fieldLabel?: string;
}

const MAPBOX_HIDDEN_KEYS = new Set(["map.styleUrl", "map.terrainUrl"]);

// searchSettings matches `query` (case-insensitive) against page titles and,
// for each registry field on a page in `categories`, its label, key and doc.
// Only pages in `categories` are searched, so a non-admin never gets a hit on
// a page they cannot open. Pages come first, in sidebar order, then fields.
export function searchSettings(
  query: string,
  categories: SettingsCategory[],
  fields: SettingsField[],
): SettingsSearchResult[] {
  const q = query.trim().toLowerCase();
  if (!q) return [];
  const byId = new Map(categories.map((c) => [c.id, c]));
  const results: SettingsSearchResult[] = [];
  // MapSettings renders no style/terrain URL row under the mapbox provider.
  const mapbox = fields.find((f) => f.key === "map.renderer")?.value === "mapbox";
  for (const page of categories) {
    if (page.label.toLowerCase().includes(q))
      results.push({ id: `page:${page.id}`, page });
  }
  for (const f of fields) {
    const page = byId.get(GROUP_TO_CATEGORY[f.group] || FALLBACK_PAGE_ID);
    if (!page) continue;
    const hay = [f.label, f.key, f.doc ?? ""].some((s) =>
      s.toLowerCase().includes(q),
    );
    if (hay) {
      // A field without a focusable row still lists, but only navigates to its page.
      results.push({
        id: `field:${f.key}`,
        page,
        fieldKey:
          hasFieldRow(f.key) && !(mapbox && MAPBOX_HIDDEN_KEYS.has(f.key))
            ? f.key
            : undefined,
        fieldLabel: f.label,
      });
    }
  }
  return results;
}

// focusSettingsField scrolls the `field-row-<key>` row inside `root` into view
// and focuses its first control. Returns false while the row is not rendered.
export function focusSettingsField(root: ParentNode, key: string): boolean {
  const row = Array.from(
    root.querySelectorAll<HTMLElement>("[data-testid^='field-row-']"),
  ).find((el) => el.getAttribute("data-testid") === `field-row-${key}`);
  if (!row) return false;
  // Open any enclosing disclosure (e.g. Map's Advanced fold) so the row has a
  // layout box to scroll to and focus.
  for (
    let d = row.closest("details");
    d;
    d = d.parentElement?.closest("details") ?? null
  )
    d.open = true;
  row.scrollIntoView?.({ block: "center" });
  row
    .querySelector<HTMLElement>(
      "input:not([disabled]), select:not([disabled]), textarea:not([disabled]), button:not([disabled])",
    )
    ?.focus();
  return true;
}
