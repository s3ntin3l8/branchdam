import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { Collection } from "../api/types";
import { createAssetListRefresh, ASSET_DETAIL_QUERY_KEYS, CAMERAS_QUERY_KEY, FACE_QUERY_KEYS, LLM_MODELS_QUERY_KEY, TAG_RULE_QUERY_KEYS } from "./queries";

const EVENTS_URL = "/api/v1/events";

// EventSource.readyState value for a stream the browser has given up on.
// Spelled out rather than read off the EventSource global so a test fake
// without the static constants still exercises the same branch.
const READY_STATE_CLOSED = 2;

// Reconnect backoff once the browser has given up on the stream: 1s, 2s,
// 4s, ... capped at 30s, reset to 1s by the next successful open.
const SSE_RECONNECT_BASE_MS = 1_000;
export const SSE_RECONNECT_MAX_MS = 30_000;

// Nudges are coalesced: a refresh fires once SSE_DEBOUNCE_MS pass without
// one, or SSE_DEBOUNCE_MAX_WAIT_MS after the first nudge of a burst,
// whichever comes first.
export const SSE_DEBOUNCE_MS = 200;
export const SSE_DEBOUNCE_MAX_WAIT_MS = 1_000;

export function sseReconnectDelay(attempt: number): number {
  return Math.min(SSE_RECONNECT_BASE_MS * 2 ** attempt, SSE_RECONNECT_MAX_MS);
}

/**
 * Subscribes to the SSE progress stream (GET /api/v1/events) and
 * invalidates the queries a scan affects on every nudge. Deliberately does
 * NOT parse the event's data payload -- the backend hub's design is "a
 * nudge means something changed, go re-fetch" (see internal/sse's package
 * doc), not "here is the new state." Re-fetching through TanStack Query
 * also gets retry/dedup/caching for free instead of hand-rolling it here.
 *
 * Every query key that shows server-changed data belongs in the list below.
 * Keys match by array prefix, so ["companion-pairings"] does not cover
 * ["companion-pairing", id].
 *
 * Nudges are debounced by SSE_DEBOUNCE_MS with a maximum wait of
 * SSE_DEBOUNCE_MAX_WAIT_MS, so a steady stream of broadcasts (a busy scan)
 * cannot postpone the refresh indefinitely.
 *
 * `enabled` is the caller's "this session is signed in" verdict. No stream
 * is opened while it is false: the server answers an unauthenticated
 * /api/v1/events with 403, which puts the EventSource into CLOSED. When it
 * flips to true (an in-SPA login, an MFA challenge answered) a fresh stream
 * opens immediately rather than waiting for a hard reload.
 *
 * The browser's EventSource only retries on its own after a dropped
 * connection (readyState CONNECTING). A non-200 answer -- 403 after a lost
 * session, 429/503 from the server's per-account and global stream limiters
 * -- leaves it CLOSED for good, so this hook recreates it with capped
 * exponential backoff (sseReconnectDelay) and asks /api/v1/me to re-check
 * the session, which lets Layout send a signed-out user to /login.
 */
export function useEventStream({ enabled }: { enabled: boolean }): { disconnected: boolean } {
  const queryClient = useQueryClient();
  const [disconnected, setDisconnected] = useState(false);

  useEffect(() => {
    if (!enabled) return;

    let source: EventSource | null = null;
    let debounceTimer: ReturnType<typeof setTimeout> | null = null;
    // Armed by the first nudge of a burst and not reset by later ones.
    let maxWaitTimer: ReturnType<typeof setTimeout> | null = null;
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
    let attempt = 0;
    const refreshAssetLists = createAssetListRefresh(queryClient);

    const onOpen = () => {
      attempt = 0;
      setDisconnected(false);
    };

    const clearRefreshTimers = () => {
      if (debounceTimer) {
        clearTimeout(debounceTimer);
        debounceTimer = null;
      }
      if (maxWaitTimer) {
        clearTimeout(maxWaitTimer);
        maxWaitTimer = null;
      }
    };

    const refresh = () => {
      clearRefreshTimers();
      void queryClient.invalidateQueries({ queryKey: ["progress"] });
      void queryClient.invalidateQueries({ queryKey: ["publish-status"] });
      void queryClient.invalidateQueries({ queryKey: ["publish-preview-assets"] });
      void queryClient.invalidateQueries({ queryKey: ["inbox"] });
      void queryClient.invalidateQueries({ queryKey: ["retire"] });
      refreshAssetLists();
      void queryClient.invalidateQueries({ queryKey: ["asset-metadata"] });
      void queryClient.invalidateQueries({ queryKey: ["audit-queue"] });
      // The ingest jobs page (#52) and storage-health page (#51) were both
      // added after this hook and never wired in -- they previously only
      // updated on their own poll interval (15s / 10s respectively, in
      // hooks/queries/storage.ts and hooks/queries/processing.ts) instead
      // of reacting to a nudge like everything
      // else here.
      void queryClient.invalidateQueries({ queryKey: ["jobs"] });
      void queryClient.invalidateQueries({ queryKey: ["uploads"] });
      void queryClient.invalidateQueries({ queryKey: ["imports"] });
      void queryClient.invalidateQueries({ queryKey: ["storage-health"] });
      // The nav badge (unlinked-count) and the asset list's filter facets
      // are derived from the same rows a scan/agent ingest changes; they
      // were never refreshed here and stayed stale until a full reload.
      void queryClient.invalidateQueries({ queryKey: ["unlinked-count"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-facets"] });
      // Tags also change without a user action here: file keywords on a
      // scan commit and lineage copies on the server's coalesced refresh.
      void queryClient.invalidateQueries({ queryKey: ["tags"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-track"] });
      // A settings write from a second browser session broadcasts the same
      // coarse nudge as a scan progress tick (the hub has no per-topic
      // channel) -- this session's SettingsPage, if mounted, must still
      // pick up the change within the nudge's latency rather than waiting
      // out its own staleTime.
      void queryClient.invalidateQueries({ queryKey: ["settings"] });
      // A background scan or graph-resolver pass changing a node's
      // graph_status -- not a manual confirm/reject/create action -- must
      // still refresh a mounted AssetDetailPage (its detail query, lineage,
      // and graph) within the query's staleTime, matching what queries.ts's
      // invalidateEdgeReviewQueries already does for the mutation path. See
      // ASSET_DETAIL_QUERY_KEYS's doc comment for why "asset" is a separate
      // namespace from "assets" above.
      for (const key of ASSET_DETAIL_QUERY_KEYS) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
      // The same coarse nudge also covers admin actions taken in another
      // session (audit-log rows, pairing changes, user edits) and the
      // Immich sync worker's per-asset status, which the pages above
      // otherwise only saw on their own staleTime or poll interval.
      void queryClient.invalidateQueries({ queryKey: ["audit-entries"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairings"] });
      void queryClient.invalidateQueries({ queryKey: ["users"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-sync-status"] });
      void queryClient.invalidateQueries({ queryKey: ["locations"] });
      void queryClient.invalidateQueries({ queryKey: ["location-points"] });
      void queryClient.invalidateQueries({ queryKey: ["people"] });
      void queryClient.invalidateQueries({ queryKey: ["immich-people-status"] });
      void queryClient.invalidateQueries({ queryKey: ["places"] });
      void queryClient.invalidateQueries({ queryKey: ["config"] });
      // A backend pass that proposes new locations for GPS-less footage
      // (or resolves one of them) changes the audit queue's "Locations"
      // tab, which is otherwise only refreshed by its own mutations.
      void queryClient.invalidateQueries({ queryKey: ["location-suggestions"] });
      // The face worker (and a face write in another session) changes the
      // people page, a person's faces, the Faces review tab, an asset's
      // face strip and the Settings status card.
      for (const key of FACE_QUERY_KEYS) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
      // A tag rule write in another session, or the smart-search sweep
      // it starts, changes the rule list and each rule's match count.
      for (const key of TAG_RULE_QUERY_KEYS) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
      // Re-probes, search index updates and clock offsets can change these totals.
      const saved = queryClient.getQueryData<{ collections: Collection[] }>(["collections"]);
      for (const { id, query } of saved?.collections ?? []) {
        if (query.hasMetadataConflicts || query.editedNotExported || query.final || query.editOutdated || query.pick || query.smart || query.q || query.capturedFrom || query.capturedTo || query.addedFrom || query.addedTo) {
          void queryClient.invalidateQueries({ queryKey: ["collection-count", id] });
        }
      }
      void queryClient.invalidateQueries({ queryKey: ["collections"] });
      void queryClient.invalidateQueries({ queryKey: ["saved-filters"] });
      // Smart search status (Settings card, the asset list's search mode):
      // a settings write or an index change elsewhere.
      void queryClient.invalidateQueries({ queryKey: ["smart-search-status"] });
      void queryClient.invalidateQueries({ queryKey: ["transcribe-status"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-transcript"] });
      void queryClient.invalidateQueries({ queryKey: ["llm-status"] });
      void queryClient.invalidateQueries({ queryKey: LLM_MODELS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ["ocr-status"] });
      void queryClient.invalidateQueries({ queryKey: ["thumbnail-status"] });
      void queryClient.invalidateQueries({ queryKey: ["processing-hash-status"] });
      // A token created or revoked from another session or through the API.
      void queryClient.invalidateQueries({ queryKey: ["pats"] });
      void queryClient.invalidateQueries({ queryKey: ["asset-ocr"] });
      // The Processing page. The asset page's block is in
      // ASSET_DETAIL_QUERY_KEYS above.
      void queryClient.invalidateQueries({ queryKey: ["processing-failures"] });
      void queryClient.invalidateQueries({ queryKey: ["repath-status"] });
      // The pairing Details dialog: a handshake or a rotated key adopted
      // by the device changes the key status and audit trail.
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing"] });
      void queryClient.invalidateQueries({ queryKey: ["companion-pairing-audit"] });
      // A scan can find a new camera or change a location's state.
      void queryClient.invalidateQueries({ queryKey: CAMERAS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ["storage-locations"] });
    };

    const onProgress = () => {
      setDisconnected(false);
      if (debounceTimer) {
        clearTimeout(debounceTimer);
      }
      debounceTimer = setTimeout(refresh, SSE_DEBOUNCE_MS);
      maxWaitTimer ??= setTimeout(refresh, SSE_DEBOUNCE_MAX_WAIT_MS);
    };

    const detach = (es: EventSource) => {
      es.removeEventListener("open", onOpen);
      es.removeEventListener("error", onError);
      es.removeEventListener("progress", onProgress);
      es.close();
    };

    function onError() {
      setDisconnected(true);
      if (!source || source.readyState !== READY_STATE_CLOSED || reconnectTimer) {
        // CONNECTING: the browser is already retrying a dropped connection.
        return;
      }
      detach(source);
      source = null;
      // A CLOSED stream is the only signal this hook gets of a 403 (session
      // lost). Re-checking /me lets Layout redirect a signed-out user; for a
      // 429/503 it is a cheap no-op.
      void queryClient.invalidateQueries({ queryKey: ["me"] });
      reconnectTimer = setTimeout(connect, sseReconnectDelay(attempt));
      attempt += 1;
    }

    function connect() {
      reconnectTimer = null;
      const es = new EventSource(EVENTS_URL);
      source = es;
      es.addEventListener("open", onOpen);
      es.addEventListener("error", onError);
      es.addEventListener("progress", onProgress);
    }

    connect();

    return () => {
      clearRefreshTimers();
      if (reconnectTimer) {
        clearTimeout(reconnectTimer);
      }
      if (source) {
        detach(source);
      }
      setDisconnected(false);
    };
  }, [enabled, queryClient]);

  // A stream that isn't supposed to be open isn't "reconnecting".
  return { disconnected: enabled && disconnected };
}
