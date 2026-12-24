import { useCallback } from "react";
import { useSearchParams } from "react-router";

// usePageParam keeps a 1-based page number in the URL (?page=), so a reload
// or a shared link keeps it. A missing or malformed value is page 1; page 1
// is stored as no param at all. Other params are left alone.
export const MAX_PAGE = 10_000;

export function usePageParam(): [number, (page: number, opts?: { replace?: boolean }) => void] {
  const [searchParams, setSearchParams] = useSearchParams();
  const raw = Number(searchParams.get("page"));
  // Bounded so a junk link cannot push offset past what the API accepts.
  const page = Number.isSafeInteger(raw) && raw >= 1 && raw <= MAX_PAGE ? raw : 1;
  const setPage = useCallback(
    (next: number, opts?: { replace?: boolean }) => {
      setSearchParams(
        (prev) => {
          const p = new URLSearchParams(prev);
          if (next <= 1) p.delete("page");
          else p.set("page", String(next));
          return p;
        },
        { replace: opts?.replace },
      );
    },
    [setSearchParams],
  );
  return [page, setPage];
}
