import { createContext, useCallback, useContext } from "react";
import { encodeListContext, LIST_CONTEXT_PARAM, type ListContext } from "../lib/listContext";

// What the asset list knows about the assets it shows, for their links.
export interface ListedAssets {
  search: string;
  params: ListContext["params"];
  positions: ReadonlyMap<number, number>;
}

export const ListedAssetsContext = createContext<ListedAssets | null>(null);

// useAssetLink returns the Link props (or navigate arguments) for an asset.
// Under the asset list they carry the list context, in router state and in
// ?ctx= so a reload or a new tab keeps it. Anywhere else they are a plain
// asset path.
export function useAssetLink() {
  const listed = useContext(ListedAssetsContext);
  return useCallback(
    (id: number, query?: Record<string, string>) => {
      const search = new URLSearchParams(query);
      const pos = listed?.positions.get(id);
      let state: { listContext: string } | undefined;
      if (listed && pos !== undefined) {
        const encoded = encodeListContext({ search: listed.search, params: listed.params, pos });
        search.set(LIST_CONTEXT_PARAM, encoded);
        state = { listContext: encoded };
      }
      const qs = search.toString();
      return { to: { pathname: `/assets/${id}`, search: qs ? `?${qs}` : "" }, state };
    },
    [listed],
  );
}
