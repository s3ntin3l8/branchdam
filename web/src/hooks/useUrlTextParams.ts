import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router";

// useUrlTextParams keeps typed inputs in the URL. The inputs show a draft that
// is written to the URL (replacing the history entry, and dropping ?page= if the
// trimmed text changed) once
// typing has paused for delayMs; queries should read `values`, the URL's copy.
// The draft updates in the same render as the keystroke, which the URL does not.
// A URL change from elsewhere (Back, a nav link) replaces the draft.
// `keys` must be a stable (module-level) array.
export function useUrlTextParams<K extends string>(keys: readonly K[], delayMs: number) {
  const [searchParams, setSearchParams] = useSearchParams();
  const values = Object.fromEntries(keys.map((k) => [k, searchParams.get(k) ?? ""])) as Record<K, string>;
  const urlKey = JSON.stringify(keys.map((k) => values[k]));

  const [draft, setDraft] = useState(values);
  const [syncedKey, setSyncedKey] = useState(urlKey);
  // What this hook last wrote and has not seen arrive yet. The draft may
  // already be ahead of it, so its arrival must not overwrite the draft.
  const [pendingKey, setPendingKey] = useState<string | null>(null);
  // Set by clearDraft: the caller is dropping the params, so until the URL
  // catches up the emptied draft must not be written over the old one.
  const [cleared, setCleared] = useState(false);
  if (urlKey !== syncedKey) {
    setSyncedKey(urlKey);
    setCleared(false);
    setPendingKey(null);
    if (urlKey !== pendingKey) setDraft(values);
  }

  const draftKey = JSON.stringify(keys.map((k) => draft[k]));
  useEffect(() => {
    if (cleared || draftKey === urlKey) return;
    const next = JSON.parse(draftKey) as string[];
    const timer = setTimeout(() => {
      setPendingKey(draftKey);
      setSearchParams(
        (prev) => {
          const p = new URLSearchParams(prev);
          // Surrounding spaces don't change the query, so they keep the page.
          if (keys.some((k, i) => (p.get(k) ?? "").trim() !== next[i].trim())) p.delete("page");
          keys.forEach((k, i) => {
            if (next[i]) p.set(k, next[i]);
            else p.delete(k);
          });
          return p;
        },
        { replace: true },
      );
    }, delayMs);
    return () => clearTimeout(timer);
    // setSearchParams changes with the URL, which restarts the timer: its
    // updater sees the params of the render it came from, not the latest.
  }, [cleared, draftKey, urlKey, keys, delayMs, setSearchParams]);

  const setText = useCallback((key: K, value: string) => {
    setCleared(false);
    setDraft((prev) => ({ ...prev, [key]: value }));
  }, []);

  // clearDraft empties the inputs without writing; the caller drops the params.
  const clearDraft = useCallback(() => {
    setDraft(Object.fromEntries(keys.map((k) => [k, ""])) as Record<K, string>);
    setPendingKey(null);
    setCleared(true);
  }, [keys]);

  return { draft, values, setText, clearDraft };
}
