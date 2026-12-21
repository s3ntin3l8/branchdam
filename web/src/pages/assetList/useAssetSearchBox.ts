import { useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { useSmartSearchStatus } from "../../hooks/queries";

type SetSearchParams = ReturnType<typeof useSearchParams>[1];
type SearchMode = "words" | "smart";

export function useAssetSearchBox({
  searchParams,
  setSearchParams,
  SEARCH_DEBOUNCE_MS,
  forgetCollection,
}: {
  searchParams: URLSearchParams;
  setSearchParams: SetSearchParams;
  SEARCH_DEBOUNCE_MS: number;
  forgetCollection: (params: URLSearchParams) => void;
}) {
  const q = searchParams.get("q") || "";
  const smart = searchParams.get("smart") || "";
  const { data: smartStatus } = useSmartSearchStatus();
  const smartAvailable = smartStatus?.enabled === true && smartStatus.configured;
  // The search box edits local state and commits to ?q= ("Words") or
  // ?smart= ("Describe it") after a short pause (or on Enter), so typing
  // doesn't refetch per keystroke. A ?q=/?smart= change from elsewhere
  // (Clear Filters, back/forward) resets the box and follows its mode.
  const [mode, setMode] = useState<SearchMode>(smart ? "smart" : "words");
  const [searchInput, setSearchInput] = useState(smart || q);
  const [prevSearch, setPrevSearch] = useState({ q, smart });
  if (q !== prevSearch.q || smart !== prevSearch.smart) {
    const nextMode: SearchMode = smart ? "smart" : q ? "words" : mode;
    setPrevSearch({ q, smart });
    setMode(nextMode);
    setSearchInput(nextMode === "smart" ? smart : q);
  }
  const searchKey = mode === "smart" ? "smart" : "q";
  // A ?smart= link keeps the mode toggle visible so it can switch to words
  // even when smart search is off or has no ML service URL.
  const showModeToggle = smartAvailable || Boolean(smart);
  const searchTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (searchTimer.current) clearTimeout(searchTimer.current);
    },
    []
  );
  const commitSearch = (value: string, key: "q" | "smart" = searchKey) => {
    if (searchTimer.current) clearTimeout(searchTimer.current);
    searchTimer.current = null;
    const next = value.trim();
    // Functional update: the debounce fires after the render that
    // scheduled it, so read the CURRENT params, not this closure's.
    setSearchParams((prev) => {
      if ((prev.get(key) || "") === next) return prev;
      const nextParams = new URLSearchParams(prev);
      nextParams.set("page", "1");
      forgetCollection(nextParams);
      if (next) nextParams.set(key, next);
      else nextParams.delete(key);
      return nextParams;
    });
  };
  const onSearchChange = (value: string) => {
    setSearchInput(value);
    if (searchTimer.current) clearTimeout(searchTimer.current);
    const key = searchKey;
    searchTimer.current = setTimeout(() => commitSearch(value, key), SEARCH_DEBOUNCE_MS);
  };
  // Switching the mode carries the box's text over to the other parameter.
  // With an empty box the mode is deliberately UI-only: only ?q=/?smart=
  // are URL state, so a reload of an empty "Describe it" box comes back
  // in "Words" (nothing was searched, so nothing is lost).
  const switchMode = (next: SearchMode) => {
    if (next === mode) return;
    if (searchTimer.current) clearTimeout(searchTimer.current);
    searchTimer.current = null;
    setMode(next);
    const text = searchInput.trim();
    setSearchParams((prev) => {
      const nextParams = new URLSearchParams(prev);
      nextParams.delete("q");
      nextParams.delete("smart");
      // Relevance only means something with smart; leaving it, fall back
      // to the default order rather than keep a no-op sort.
      if (next === "words" && nextParams.get("sort") === "relevance") nextParams.delete("sort");
      if (text) nextParams.set(next === "smart" ? "smart" : "q", text);
      nextParams.set("page", "1");
      return nextParams;
    });
  };

  return {
    mode,
    searchInput,
    setSearchInput,
    searchKey,
    showModeToggle,
    searchTimer,
    commitSearch,
    onSearchChange,
    switchMode,
  };
}
