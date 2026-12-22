// View settings stay with the user's session rather than a saved filter.
export const VIEW_SETTING_KEYS = ["sort", "sections", "view", "rowHeight", "stack"] as const;

const NON_FILTER_KEYS = new Set<string>([...VIEW_SETTING_KEYS, "page", "offset", "limit", "collection", "edit"]);

export const SAVED_FILTER_QUERY_MAX_BYTES = 2048;

export function extractFilterQueryString(searchParams: URLSearchParams): string {
  const next = new URLSearchParams();
  for (const [key, value] of searchParams.entries()) {
    if (!NON_FILTER_KEYS.has(key)) {
      next.append(key, value);
    }
  }
  return next.toString();
}

export function applySavedFilterQuery(current: URLSearchParams, savedQuery: string): URLSearchParams {
  const next = new URLSearchParams();
  const parsed = new URLSearchParams(savedQuery.startsWith("?") ? savedQuery.slice(1) : savedQuery);
  for (const [key, value] of parsed.entries()) {
    if (!NON_FILTER_KEYS.has(key)) {
      next.append(key, value);
    }
  }
  for (const key of VIEW_SETTING_KEYS) {
    const kept = current.get(key);
    if (kept !== null && kept !== "") {
      next.set(key, kept);
    }
  }
  return next;
}
