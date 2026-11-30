// Helpers for the file's own embedded metadata (XMP/IPTC rows from
// node_metadata) and the asset list's capture-date filter.

// localDayStart turns a picked yyyy-mm-dd day (plus addDays) into the
// instant that day starts in the browser's time zone, as RFC 3339. The
// server never guesses a time zone, so ?capturedFrom=2025-06-01 in the URL
// stays a readable day and is converted only here. Returns undefined for
// a malformed value instead of sending it.
export function localDayStart(day: string, addDays = 0): string | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day);
  if (!m) return undefined;
  const [y, mo, day0] = [Number(m[1]), Number(m[2]) - 1, Number(m[3])];
  // Date rolls an out-of-range day over ("2025-13-01" is next January), so
  // the day must round-trip before addDays is applied.
  const check = new Date(y, mo, day0);
  if (check.getFullYear() !== y || check.getMonth() !== mo || check.getDate() !== day0) return undefined;
  return new Date(y, mo, day0 + addDays).toISOString();
}

// The keyword tags, in display order. Mirrors probe.KeywordKeys.
export const KEYWORD_KEYS = ["XMP:Subject", "IPTC:Keywords", "XMP:HierarchicalSubject"];

// parseKeywords mirrors probe.ParseKeywords: a JSON array splits exactly,
// any other value is one keyword, and the legacy "[a b c]" form (whose
// boundaries are lost) yields nothing until a full scan rewrites it.
export function parseKeywords(value: string): string[] {
  const v = value.trim();
  if (!v) return [];
  if (v.startsWith("[")) {
    try {
      const parsed: unknown = JSON.parse(v);
      if (Array.isArray(parsed)) return parsed.filter((x): x is string => typeof x === "string");
    } catch {
      // fall through
    }
    if (v.endsWith("]")) return [];
  }
  return [v];
}

export interface FileMetadataSummary {
  rating: number | null; // -1 (rejected) to 5
  label: string;
  keywords: string[];
}

// summarizeFileMetadata picks the rating, label and de-duplicated keywords
// out of an asset's metadata rows.
export function summarizeFileMetadata(rows: { key: string; value: string }[]): FileMetadataSummary {
  let rating: number | null = null;
  let label = "";
  const keywords: string[] = [];
  const seen = new Set<string>();
  for (const key of KEYWORD_KEYS) {
    for (const row of rows) {
      if (row.key !== key) continue;
      for (const kw of parseKeywords(row.value)) {
        // Hierarchical keywords ("Places|Portugal|Lisbon") show their leaf.
        const leaf = key === "XMP:HierarchicalSubject" ? kw.split("|").pop()!.trim() : kw.trim();
        if (leaf && !seen.has(leaf.toLowerCase())) {
          seen.add(leaf.toLowerCase());
          keywords.push(leaf);
        }
      }
    }
  }
  for (const row of rows) {
    if (row.key === "XMP:Rating") {
      const n = Number(row.value);
      if (Number.isInteger(n) && n >= -1 && n <= 5) rating = n;
    } else if (row.key === "XMP:Label") {
      label = row.value.trim();
    }
  }
  return { rating, label, keywords };
}
