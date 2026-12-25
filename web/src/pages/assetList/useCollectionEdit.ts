import { useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import type { Collection, CollectionInput, CollectionQuery } from "../../api/types";
import { collectionHref, collectionQueryFromParams, keepStoredValues } from "../../lib/collectionParams";
import { useCollections, useMe, useUpdateCollection } from "../../hooks/queries";

type SetSearchParams = ReturnType<typeof useSearchParams>[1];

export function useCollectionEdit({
  searchParams,
  setSearchParams,
  myUserID,
  mePending,
  searchInput,
  setSearchInput,
  searchKey,
  searchTimerRef,
  commitSearch,
}: {
  searchParams: URLSearchParams;
  setSearchParams: SetSearchParams;
  myUserID: number;
  mePending: boolean;
  searchInput: string;
  setSearchInput: (value: string) => void;
  searchKey: string;
  searchTimerRef: { current: ReturnType<typeof setTimeout> | null };
  commitSearch: (value: string, key?: "q" | "smart") => void;
}) {
  const myUploads = searchParams.get("myUploads") === "true";
  const rawCollectionId = Number(searchParams.get("collection"));
  const collectionId = Number.isInteger(rawCollectionId) && rawCollectionId > 0 ? rawCollectionId : undefined;
  const q = searchParams.get("q") || "";
  const smart = searchParams.get("smart") || "";
  // The open smart collection (?collection=<id>), named in a chip. The
  // filters themselves are ordinary URL params; removing the chip keeps
  // them and drops the collection's hand-picked lists. The collections
  // list names the chip and says whether there are any such lists.
  const {
    data: collectionsData,
    isPending: collectionsPending,
    isFetching: collectionsFetching,
  } = useCollections({ enabled: collectionId !== undefined });
  const openCollection = collectionId ? collectionsData?.collections.find((c) => c.id === collectionId) : undefined;
  // ?edit=1 (the Collections tab's "Edit filters") keeps the collection
  // while its filters change, so they can be saved back to it. Anyone can
  // type the URL, so it is ignored once the collection turns out not to be
  // one the caller may change: their own, or, for a publishing collection,
  // any one if they are an admin (checkCollectionWriter).
  const isAdmin = useMe().data?.isAdmin === true;
  const mayWrite = openCollection?.publishEnabled ? isAdmin : myUserID > 0 && openCollection?.ownerUserId === myUserID;
  const writableCollection = mayWrite ? openCollection : undefined;
  const canSaveTo = writableCollection?.queryValid === true;
  const editing =
    collectionId !== undefined &&
    searchParams.get("edit") === "1" &&
    (canSaveTo || collectionsPending || mePending);
  // A changed filter means the list no longer is the open collection's
  // saved search, unless it is being edited.
  // Read through a ref: the search box's debounce calls this after the
  // render that scheduled it, when edit mode may since have turned out not
  // to apply.
  const editingRef = useRef(editing);
  useEffect(() => {
    editingRef.current = editing;
  }, [editing]);
  const forgetCollection = (params: URLSearchParams) => {
    if (editingRef.current) return;
    params.delete("collection");
    params.delete("edit");
  };

  const [saving, setSaving] = useState(false);
  // "My uploads" is saved as the caller's literal user id; until /me has
  // resolved it the saved query would be narrower than the list shown.
  const myUploadsPending = myUploads && myUserID <= 0;
  const removeCollectionChip = () => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.delete("collection");
    nextParams.delete("edit");
    setSearchParams(nextParams);
  };
  const updateCollection = useUpdateCollection();
  // The URL as of now, for the save's response handler.
  const latestParams = useRef(searchParams);
  useEffect(() => {
    latestParams.current = searchParams;
  }, [searchParams]);
  // Leaving edit mode shows the collection as it is saved: unsaved filter
  // changes are dropped.
  const leaveEditMode = (id: number, query: CollectionQuery) => {
    if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
    searchTimerRef.current = null;
    updateCollection.reset();
    setSearchInput(query.smart || query.q || "");
    const href = collectionHref(id, query);
    const nextParams = new URLSearchParams(href.slice(href.indexOf("?")));
    for (const key of ["sort", "view", "sections", "stack"]) {
      const kept = latestParams.current.get(key);
      if (kept) nextParams.set(key, kept);
    }
    setSearchParams(nextParams);
  };
  // Saving filters that are all cleared stores {}: the collection then holds
  // only its hand-picked assets.
  // Search text still waiting for its debounce is saved too.
  const pendingSearch = searchInput.trim() !== (smart || q).trim();
  const savesNoFilters =
    editing &&
    writableCollection !== undefined &&
    !pendingSearch &&
    Object.keys(keepStoredValues(collectionQueryFromParams(searchParams, myUserID), writableCollection.query)).length === 0;
  // Saving filters on a publishing collection goes through the dry run first.
  const [pendingPublish, setPendingPublish] = useState<{ id: number; body: CollectionInput; listed: CollectionQuery }>();
  // Stay put if filters changed or the user went elsewhere while the save was
  // in flight: leaving would throw that input away.
  const afterSave = (saved: Collection, listed: CollectionQuery) => {
    const now = latestParams.current;
    const unchanged =
      searchTimerRef.current === null &&
      now.get("collection") === String(saved.id) &&
      now.get("edit") === "1" &&
      JSON.stringify(collectionQueryFromParams(now, myUserID)) === JSON.stringify(listed);
    if (unchanged) leaveEditMode(saved.id, saved.query);
  };
  const saveToCollection = () => {
    if (!openCollection) return;
    const params = new URLSearchParams(searchParams);
    // Include search text still waiting for its debounce.
    if (searchTimerRef.current) {
      const text = searchInput.trim();
      if (text) params.set(searchKey, text);
      else params.delete(searchKey);
      commitSearch(searchInput);
    }
    const listed = collectionQueryFromParams(params, myUserID);
    const id = openCollection.id;
    const body = {
      name: openCollection.name,
      query: keepStoredValues(listed, openCollection.query),
      shared: openCollection.shared,
    };
    if (openCollection.publishEnabled) {
      updateCollection.reset();
      setPendingPublish({ id, body, listed });
      return;
    }
    updateCollection.mutate({ id, body }, { onSuccess: (saved) => afterSave(saved, listed) });
  };
  const publishConfirm = pendingPublish && {
    change: { collectionId: pendingPublish.id, query: pendingPublish.body.query },
    apply: async (token: string) => {
      const { id, body, listed } = pendingPublish;
      afterSave(await updateCollection.mutateAsync({ id, body: { ...body, token } }), listed);
    },
    close: () => {
      updateCollection.reset();
      setPendingPublish(undefined);
    },
  };

  return {
    collectionId,
    collectionsData,
    collectionsPending,
    collectionsFetching,
    openCollection,
    writableCollection,
    canSaveTo,
    editing,
    forgetCollection,
    saving,
    setSaving,
    myUploadsPending,
    removeCollectionChip,
    updateCollection,
    leaveEditMode,
    savesNoFilters,
    saveToCollection,
    publishConfirm,
  };
}
