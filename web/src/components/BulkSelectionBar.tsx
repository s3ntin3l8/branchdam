import { useEffect, useRef, useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "../api/client";
import {
  ASSET_PICK_VALUES,
  type AssetPickValue,
  type BulkAssetError,
  type BulkAssetFilter,
  type BulkAssetsRequest,
  type BulkAssetsResponse,
  type BulkOperations,
} from "../api/types";
import { ASSET_DETAIL_QUERY_KEYS, useMe, useUpdateCollectionItems } from "../hooks/queries";
import { MAX_COLLECTION_ITEM_IDS } from "../hooks/queries/collections";
import AddToCollectionButton from "./AddToCollectionButton";
import BulkPublishActions from "./BulkPublishActions";
import Dialog from "./Dialog";
import PublishConfirmDialog from "./PublishConfirmDialog";
import { errorMessage } from "../lib/errorMessage";
import { publishingLimitText } from "../lib/publishText";

export type BulkActionKind = "tag" | "rating" | "pick" | "label" | "location" | "text" | "inherit";

// The most nodeIds one bulk request takes (internal/httpapi maxBulkNodeIDs).
const MAX_BULK_IDS = 5000;

const LABEL_OPTIONS = ["Red", "Yellow", "Green", "Blue", "Purple"] as const;
const METADATA_ACTIONS = {
  tag: "Tag",
  rating: "Rating",
  pick: "Pick / reject",
  label: "Label",
  location: "Location",
  text: "Edit text fields",
  inherit: "Inherit metadata",
};

const PICK_OPTIONS = [...ASSET_PICK_VALUES, { value: "", label: "Clear user choice" }] as const;

const TEXT_FIELDS = [
  { key: "title", label: "Title", multiline: false },
  { key: "caption", label: "Caption", multiline: true },
  { key: "creator", label: "Creator", multiline: false },
  { key: "copyright", label: "Copyright", multiline: false },
] as const;
type TextFieldKey = (typeof TEXT_FIELDS)[number]["key"];
type TextDraft = Record<TextFieldKey, { value: string; clear: boolean }>;
const emptyTextDraft = (): TextDraft => ({
  title: { value: "", clear: false },
  caption: { value: "", clear: false },
  creator: { value: "", clear: false },
  copyright: { value: "", clear: false },
});

// Fields the user touched: typed something or ticked Clear (sent as "").
interface TouchedTextField {
  key: TextFieldKey;
  label: string;
  value: string;
  clear: boolean;
}
function touchedTextFields(draft: TextDraft): TouchedTextField[] {
  return TEXT_FIELDS.flatMap((f): TouchedTextField[] => {
    const d = draft[f.key];
    if (d.clear) return [{ key: f.key, label: f.label, value: "", clear: true }];
    if (d.value !== "") return [{ key: f.key, label: f.label, value: d.value, clear: false }];
    return [];
  });
}

export interface SelectionSummaryProps {
  selectedCount: number;
  totalMatching: number | undefined;
  selectAllMatching: boolean;
  canSelectAllMatching: boolean;
  note?: string;
  onSelectAllMatching: () => void;
  countClassName?: string;
}

export function SelectionSummary({
  selectedCount,
  totalMatching,
  selectAllMatching,
  canSelectAllMatching,
  note,
  onSelectAllMatching,
  countClassName = "font-medium text-neutral-200",
}: SelectionSummaryProps) {
  return (
    <div className="flex flex-wrap items-center gap-3">
      <span className={countClassName}>
        {selectAllMatching ? `All ${totalMatching === undefined ? "" : `${totalMatching} `}matching selected` : `${selectedCount} selected`}
      </span>
      {note && (
        <span role="status" className="text-neutral-300">
          {note}
        </span>
      )}
      {selectAllMatching && <span className="text-neutral-400">(use Clear to change selection)</span>}
      {canSelectAllMatching && (
        <button
          type="button"
          onClick={onSelectAllMatching}
          className="rounded border border-indigo-700/80 bg-indigo-900/50 px-2.5 py-1 font-medium text-neutral-200 hover:bg-indigo-800/60"
        >
          Select all {totalMatching} matching
        </button>
      )}
    </div>
  );
}

export interface BulkSelectionBarProps {
  selectedCount: number;
  totalMatching: number | undefined;
  selectAllMatching: boolean;
  selectedIds: number[];
  currentFilter: BulkAssetFilter;
  // The open collection has not loaded yet: the filter may still change.
  collectionLoading: boolean;
  resolveMatchingIds: () => Promise<number[]>;
  writableCollection?: { id: number; name: string; publishEnabled: boolean };
  onRemoveFromCollection: () => void;
  batchError: { count: number; message: string } | null;
  // A short remark about the selection.
  note?: string;
  onSelectAllMatching: () => void;
  onClearSelection: () => void;
  onTrashSelected: () => void;
}

function parseTagList(raw: string): string[] {
  return raw
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

export default function BulkSelectionBar({
  selectedCount,
  totalMatching,
  selectAllMatching,
  selectedIds,
  currentFilter,
  collectionLoading,
  resolveMatchingIds,
  writableCollection,
  onRemoveFromCollection,
  batchError,
  note,
  onSelectAllMatching,
  onClearSelection,
  onTrashSelected,
}: BulkSelectionBarProps) {
  const queryClient = useQueryClient();
  const [activeAction, setActiveAction] = useState<BulkActionKind | null>(null);
  const [addTagsInput, setAddTagsInput] = useState("");
  const [removeTagsInput, setRemoveTagsInput] = useState("");
  const [ratingValue, setRatingValue] = useState("5");
  const [pickValue, setPickValue] = useState<AssetPickValue | "">("pick");
  const [labelValue, setLabelValue] = useState("Green");
  const [latInput, setLatInput] = useState("");
  const [lonInput, setLonInput] = useState("");
  const [textDraft, setTextDraft] = useState<TextDraft>(emptyTextDraft);
  const [validationError, setValidationError] = useState<string | null>(null);
  const [phase, setPhase] = useState<"confirm" | "running" | "results">("confirm");
  const [result, setResult] = useState<BulkAssetsResponse | null>(null);
  const [requestError, setRequestError] = useState<string | null>(null);
  const [progressDone, setProgressDone] = useState(0);
  const abortControllerRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      abortControllerRef.current?.abort();
    };
  }, []);
  const removeItems = useUpdateCollectionItems();
  const [resolvingRemoval, setResolvingRemoval] = useState(false);
  const [removeError, setRemoveError] = useState("");
  // A publishing collection's removal waits for its preview's confirmation.
  // It has its own mutation, so that its errors stay in the dialog.
  const confirmedRemove = useUpdateCollectionItems();
  const [confirming, setConfirming] = useState<{ id: number; name: string; nodeIds: number[] }>();
  const isAdmin = useMe().data?.isAdmin === true;
  // Only an admin may change a publishing collection.
  const removableCollection = writableCollection && (!writableCollection.publishEnabled || isAdmin) ? writableCollection : undefined;

  const effectiveCount = selectAllMatching ? totalMatching : selectedCount;
  const canSelectAllMatching = !selectAllMatching && totalMatching !== undefined && totalMatching > selectedCount;
  const matchingUnavailable = selectAllMatching && totalMatching === 0;
  const matchingUnavailableReason = matchingUnavailable ? "The matching selection cannot be resolved to asset IDs." : undefined;
  const metadataDisabledReason = matchingUnavailableReason ??
    (selectAllMatching && collectionLoading ? "The collection is still loading." : undefined);
  const removing = resolvingRemoval || removeItems.isPending;
  // A partial removal changes the very list a matching selection came from.
  // Retry with the original ids so the remaining batches still get applied.
  const retryRemovalIds = selectAllMatching && removeItems.isError ? removeItems.variables?.nodeIds : undefined;
  const removeUnavailable = matchingUnavailable && !retryRemovalIds;

  const resolveIds = async () => {
    if (matchingUnavailable) throw new Error(matchingUnavailableReason);
    return selectAllMatching ? resolveMatchingIds() : selectedIds;
  };

  const removeFromCollection = async () => {
    if (!removableCollection) return;
    setRemoveError("");
    removeItems.reset();
    setResolvingRemoval(true);
    try {
      const nodeIds = retryRemovalIds ?? await resolveIds();
      if (nodeIds.length === 0) throw new Error("No matching asset IDs were found.");
      if (removableCollection.publishEnabled) {
        if (nodeIds.length > MAX_COLLECTION_ITEM_IDS) throw new Error(publishingLimitText(MAX_COLLECTION_ITEM_IDS));
        setConfirming({ id: removableCollection.id, name: removableCollection.name, nodeIds });
        return;
      }
      removeItems.mutate(
        { id: removableCollection.id, action: "remove", nodeIds },
        { onSuccess: onRemoveFromCollection },
      );
    } catch (error) {
      setRemoveError(errorMessage(error));
    } finally {
      setResolvingRemoval(false);
    }
  };

  const openAction = (kind: BulkActionKind) => {
    setActiveAction(kind);
    setPhase("confirm");
    setResult(null);
    setRequestError(null);
    setValidationError(null);
    if (kind === "tag") {
      setAddTagsInput("");
      setRemoveTagsInput("");
    } else if (kind === "rating") {
      setRatingValue("5");
    } else if (kind === "pick") {
      setPickValue("pick");
    } else if (kind === "label") {
      setLabelValue("Green");
    } else if (kind === "location") {
      setLatInput("");
      setLonInput("");
    } else if (kind === "text") {
      setTextDraft(emptyTextDraft());
    }
  };

  const closeDialog = () => {
    if (phase === "running") return;
    setActiveAction(null);
    setPhase("confirm");
    setResult(null);
    setRequestError(null);
    setValidationError(null);
  };

  const buildOperations = (): BulkOperations | null => {
    if (!activeAction) return null;
    switch (activeAction) {
      case "tag": {
        const addTags = parseTagList(addTagsInput);
        const removeTags = parseTagList(removeTagsInput);
        if (addTags.length === 0 && removeTags.length === 0) {
          setValidationError("Enter at least one tag to add or remove.");
          return null;
        }
        return {
          ...(addTags.length > 0 ? { addTags } : {}),
          ...(removeTags.length > 0 ? { removeTags } : {}),
        };
      }
      case "rating":
        return { rating: ratingValue };
      case "pick":
        return { pick: pickValue };
      case "label":
        return { label: labelValue };
      case "location": {
        const lat = latInput.trim() === "" ? NaN : Number(latInput);
        const lon = lonInput.trim() === "" ? NaN : Number(lonInput);
        if (!Number.isFinite(lat) || !Number.isFinite(lon)) {
          setValidationError("Enter valid numeric coordinates.");
          return null;
        }
        if (lat < -90 || lat > 90) {
          setValidationError("Latitude must be between -90 and 90.");
          return null;
        }
        if (lon < -180 || lon > 180) {
          setValidationError("Longitude must be between -180 and 180.");
          return null;
        }
        if (lat === 0 && lon === 0) {
          setValidationError("Coordinates cannot both be 0.");
          return null;
        }
        return { location: { lat, lon } };
      }
      case "text": {
        const touched = touchedTextFields(textDraft);
        if (touched.length === 0) {
          setValidationError("Type a value or tick Clear for at least one field.");
          return null;
        }
        return Object.fromEntries(touched.map((f) => [f.key, f.value])) as BulkOperations;
      }
      case "inherit":
        return { inheritMetadata: true };
    }
  };

  const invalidateCaches = () => {
    void queryClient.invalidateQueries({ queryKey: ["assets"] });
    void queryClient.invalidateQueries({ queryKey: ["tags"] });
    void queryClient.invalidateQueries({ queryKey: ["locations"] });
    if (selectAllMatching) {
      for (const key of ASSET_DETAIL_QUERY_KEYS) {
        void queryClient.invalidateQueries({ queryKey: [key] });
      }
    } else {
      for (const id of selectedIds) {
        for (const key of ASSET_DETAIL_QUERY_KEYS) {
          void queryClient.invalidateQueries({ queryKey: [key, id] });
        }
      }
    }
  };

  const handleConfirm = async (e: FormEvent) => {
    e.preventDefault();
    setValidationError(null);
    if (metadataDisabledReason) {
      setValidationError(metadataDisabledReason);
      return;
    }
    const operations = buildOperations();
    if (!operations) return;

    const controller = new AbortController();
    abortControllerRef.current = controller;
    setPhase("running");
    setRequestError(null);
    setProgressDone(0);

    let accTotal = 0;
    let accSucceeded = 0;
    let accFailed = 0;
    const accErrors: BulkAssetError[] = [];
    // Selecting whole sections can pass the request limit.
    const batches: number[][] = [];
    for (let i = 0; !selectAllMatching && i < selectedIds.length; i += MAX_BULK_IDS) {
      batches.push(selectedIds.slice(i, i + MAX_BULK_IDS));
    }
    if (selectAllMatching) batches.push([]);

    try {
      for (const nodeIds of batches) {
        let afterId: number | undefined;
        while (true) {
          if (controller.signal.aborted) {
            throw new DOMException("Bulk edit aborted", "AbortError");
          }
          const payload: BulkAssetsRequest = selectAllMatching
            ? { filter: currentFilter, ...(afterId !== undefined ? { afterId } : {}), operations }
            : { nodeIds, ...(afterId !== undefined ? { afterId } : {}), operations };

          const res = await api.bulkAssets(payload, controller.signal);
          accTotal += res.total;
          accSucceeded += res.succeeded;
          accFailed += res.failed;
          accErrors.push(...res.errors);
          if (mountedRef.current) setProgressDone(accTotal);

          if (controller.signal.aborted) {
            throw new DOMException("Bulk edit aborted", "AbortError");
          }
          if (!res.hasMore) {
            break;
          }
          if (!res.nextAfterId || (afterId !== undefined && res.nextAfterId <= afterId)) {
            throw new Error("Bulk edit pagination made no progress.");
          }
          afterId = res.nextAfterId;
        }
      }

      if (mountedRef.current) {
        setResult({
          total: accTotal,
          succeeded: accSucceeded,
          failed: accFailed,
          errors: accErrors,
          hasMore: false,
        });
        setPhase("results");
      }
      invalidateCaches();
    } catch (err) {
      if (accTotal > 0) {
        if (mountedRef.current) {
          setResult({
            total: accTotal,
            succeeded: accSucceeded,
            failed: accFailed,
            errors: accErrors,
            hasMore: false,
          });
        }
        invalidateCaches();
      }
      const aborted = controller.signal.aborted || (err instanceof DOMException && err.name === "AbortError");
      if (mountedRef.current) {
        if (aborted) {
          setRequestError(
            accTotal > 0
              ? `Cancelled after updating ${accSucceeded} of ${accTotal} processed asset(s).`
              : "Bulk edit cancelled."
          );
        } else {
          setRequestError(errorMessage(err));
        }
        setPhase("results");
      }
    } finally {
      abortControllerRef.current = null;
    }
  };

  const actionTitle: Record<BulkActionKind, string> = {
    tag: "Bulk Edit Tags",
    rating: "Bulk Set Rating",
    pick: "Bulk Pick / Reject",
    label: "Bulk Set Label",
    location: "Bulk Set Location",
    text: "Edit text fields",
    inherit: "Bulk Inherit Metadata",
  };

  return (
    <>
      <div
        role="region"
        aria-label="Bulk selection actions"
        className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-indigo-800/60 bg-indigo-950/60 px-4 py-2 text-xs"
      >
        <SelectionSummary
          selectedCount={selectedCount}
          totalMatching={totalMatching}
          selectAllMatching={selectAllMatching}
          canSelectAllMatching={canSelectAllMatching}
          note={note}
          onSelectAllMatching={onSelectAllMatching}
        />

        <div className="flex flex-wrap items-center gap-2">
          {batchError && (
            <span className="text-red-400">
              {batchError.count} failed to trash: {batchError.message}
            </span>
          )}
          {(removeError || removeItems.isError) && (
            <span role="alert" className="text-red-400">
              Could not remove assets: {removeError || removeItems.error?.message}
            </span>
          )}
          {(Object.keys(METADATA_ACTIONS) as BulkActionKind[]).map((kind) => (
            <span key={kind} title={metadataDisabledReason}>
              <button
                type="button"
                onClick={() => openAction(kind)}
                disabled={Boolean(metadataDisabledReason)}
                className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700 disabled:opacity-40"
              >
                {METADATA_ACTIONS[kind]}
              </button>
            </span>
          ))}
          <BulkPublishActions
            selectAllMatching={selectAllMatching}
            selectedIds={selectedIds}
            currentFilter={currentFilter}
            count={effectiveCount}
            disabledReason={metadataDisabledReason}
          />
          <AddToCollectionButton
            resolveIds={resolveIds}
            disabledReason={removing ? "A collection removal is in progress." : matchingUnavailableReason}
          />
          {removableCollection && (
            <span title={removeUnavailable ? matchingUnavailableReason : undefined}>
              <button
                type="button"
                onClick={() => void removeFromCollection()}
                disabled={removeUnavailable || removing}
                className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700 disabled:opacity-40"
              >
                {removing ? "Removing…" : `Remove from ${removableCollection.name}`}
              </button>
            </span>
          )}
          <button
            type="button"
            onClick={onClearSelection}
            disabled={removing}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-300 hover:bg-neutral-700"
          >
            Clear
          </button>
          <button
            type="button"
            onClick={onTrashSelected}
            disabled={matchingUnavailable || removing}
            title={matchingUnavailableReason}
            className="rounded border border-red-800/80 bg-red-950/60 px-2.5 py-1 font-medium text-red-300 hover:bg-red-900/60 disabled:opacity-40"
          >
            Trash selected
          </button>
        </div>
      </div>

      {confirming && (
        <PublishConfirmDialog
          title={`Remove from “${confirming.name}”?`}
          change={{ collectionId: confirming.id, remove: confirming.nodeIds }}
          confirmLabel="Remove"
          onApply={async (token) => {
            await confirmedRemove.mutateAsync({ id: confirming.id, action: "remove", nodeIds: confirming.nodeIds, token });
            onRemoveFromCollection();
          }}
          onClose={() => setConfirming(undefined)}
        />
      )}

      {activeAction && (
        <Dialog
          title={actionTitle[activeAction]}
          titleId="bulk-edit-dialog-title"
          onClose={closeDialog}
          dismissible={phase !== "running"}
        >
          {phase === "confirm" && (
            <form onSubmit={handleConfirm} className="space-y-4 text-xs">
              <p className="text-neutral-300">
                Apply this change to{" "}
                {effectiveCount === undefined ? "all matching assets" : (
                  <><strong>{effectiveCount}</strong> {selectAllMatching ? "matching " : ""}asset{effectiveCount === 1 ? "" : "s"}</>
                )}.
              </p>

              {activeAction === "tag" && (
                <div className="space-y-3">
                  <div>
                    <label htmlFor="bulk-add-tags" className="block text-neutral-400 mb-1">
                      Add tags (comma-separated)
                    </label>
                    <input
                      id="bulk-add-tags"
                      type="text"
                      value={addTagsInput}
                      onChange={(e) => setAddTagsInput(e.target.value)}
                      placeholder="e.g. harbour, sunset"
                      className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-neutral-200"
                    />
                  </div>
                  <div>
                    <label htmlFor="bulk-remove-tags" className="block text-neutral-400 mb-1">
                      Remove tags (comma-separated)
                    </label>
                    <input
                      id="bulk-remove-tags"
                      type="text"
                      value={removeTagsInput}
                      onChange={(e) => setRemoveTagsInput(e.target.value)}
                      placeholder="e.g. draft"
                      className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-neutral-200"
                    />
                  </div>
                </div>
              )}

              {activeAction === "rating" && (
                <div>
                  <label htmlFor="bulk-rating" className="block text-neutral-400 mb-1">
                    Rating
                  </label>
                  <select
                    id="bulk-rating"
                    value={ratingValue}
                    onChange={(e) => setRatingValue(e.target.value)}
                    className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-neutral-200"
                  >
                    <option value="5">5 stars</option>
                    <option value="4">4 stars</option>
                    <option value="3">3 stars</option>
                    <option value="2">2 stars</option>
                    <option value="1">1 star</option>
                    <option value="">Clear user rating</option>
                  </select>
                </div>
              )}

              {activeAction === "pick" && (
                <fieldset>
                  <legend className="mb-1 text-neutral-400">Pick / reject</legend>
                  <div className="flex flex-wrap gap-4">
                    {PICK_OPTIONS.map((option) => (
                      <label key={option.value} className="flex items-center gap-1.5 text-neutral-200">
                        <input
                          type="radio"
                          name="bulk-pick"
                          value={option.value}
                          checked={pickValue === option.value}
                          onChange={() => setPickValue(option.value)}
                        />
                        {option.label}
                      </label>
                    ))}
                  </div>
                </fieldset>
              )}

              {activeAction === "label" && (
                <div>
                  <label htmlFor="bulk-label" className="block text-neutral-400 mb-1">
                    Label
                  </label>
                  <select
                    id="bulk-label"
                    value={labelValue}
                    onChange={(e) => setLabelValue(e.target.value)}
                    className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-neutral-200"
                  >
                    {LABEL_OPTIONS.map((l) => (
                      <option key={l} value={l}>
                        {l}
                      </option>
                    ))}
                    <option value="">Clear user label</option>
                  </select>
                </div>
              )}

              {activeAction === "location" && (
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label htmlFor="bulk-lat" className="block text-neutral-400 mb-1">
                      Latitude
                    </label>
                    <input
                      id="bulk-lat"
                      type="text"
                      inputMode="decimal"
                      value={latInput}
                      onChange={(e) => setLatInput(e.target.value)}
                      placeholder="e.g. 54.3233"
                      className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-neutral-200"
                    />
                  </div>
                  <div>
                    <label htmlFor="bulk-lon" className="block text-neutral-400 mb-1">
                      Longitude
                    </label>
                    <input
                      id="bulk-lon"
                      type="text"
                      inputMode="decimal"
                      value={lonInput}
                      onChange={(e) => setLonInput(e.target.value)}
                      placeholder="e.g. 10.1228"
                      className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-neutral-200"
                    />
                  </div>
                </div>
              )}

              {activeAction === "text" && (
                <div className="space-y-3">
                  {TEXT_FIELDS.map((f) => {
                    const d = textDraft[f.key];
                    const setDraft = (patch: Partial<TextDraft[TextFieldKey]>) =>
                      setTextDraft((prev) => ({ ...prev, [f.key]: { ...prev[f.key], ...patch } }));
                    const inputClass =
                      "w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-neutral-200 disabled:opacity-40";
                    return (
                      <div key={f.key}>
                        <div className="mb-1 flex items-center justify-between gap-2">
                          <label htmlFor={`bulk-text-${f.key}`} className="text-neutral-400">
                            {f.label}
                          </label>
                          <label className="flex items-center gap-1.5 text-neutral-400">
                            <input
                              type="checkbox"
                              aria-label={`Clear ${f.label}`}
                              checked={d.clear}
                              onChange={(e) => setDraft({ clear: e.target.checked })}
                            />
                            Clear
                          </label>
                        </div>
                        {f.multiline ? (
                          <textarea
                            id={`bulk-text-${f.key}`}
                            rows={3}
                            maxLength={2000}
                            value={d.value}
                            disabled={d.clear}
                            onChange={(e) => setDraft({ value: e.target.value })}
                            placeholder="Leave unchanged"
                            className={inputClass}
                          />
                        ) : (
                          <input
                            id={`bulk-text-${f.key}`}
                            type="text"
                            maxLength={2000}
                            value={d.value}
                            disabled={d.clear}
                            onChange={(e) => setDraft({ value: e.target.value })}
                            placeholder="Leave unchanged"
                            className={inputClass}
                          />
                        )}
                      </div>
                    );
                  })}
                  {(() => {
                    const touched = touchedTextFields(textDraft);
                    if (touched.length === 0) return null;
                    return (
                      <p role="status" className="text-neutral-300">
                        Will {touched.every((f) => f.clear) ? "clear" : "change"}:{" "}
                        {touched.map((f) => (f.clear ? `${f.label} (clear)` : f.label)).join(", ")} on{" "}
                        {effectiveCount === undefined ? "all matching assets" : (
                          <strong>{effectiveCount} asset{effectiveCount === 1 ? "" : "s"}</strong>
                        )}
                        .
                      </p>
                    );
                  })()}
                </div>
              )}

              {activeAction === "inherit" && (
                <p className="text-neutral-400">
                  Copy identity metadata (camera serial, lens model, capture time) from each asset&apos;s resolved parent into its file on disk.
                </p>
              )}

              {validationError && <p role="alert" className="text-red-400">{validationError}</p>}

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={closeDialog}
                  className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-300 hover:bg-neutral-700"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500"
                >
                  Confirm{effectiveCount !== undefined && ` (${effectiveCount})`}
                </button>
              </div>
            </form>
          )}

          {phase === "running" && (
            <div className="space-y-3 text-xs text-neutral-300" role="status" aria-live="polite">
              <p>
                {progressDone > 0 ? (
                  <>
                    Processed <strong>{progressDone}</strong>
                    {effectiveCount !== undefined && <> of <strong>{effectiveCount}</strong></>}{" "}
                    asset{(effectiveCount ?? progressDone) === 1 ? "" : "s"}…
                  </>
                ) : (
                  <>
                    Applying changes to{" "}
                    {effectiveCount === undefined ? "matching assets" : (
                      <><strong>{effectiveCount}</strong> asset{effectiveCount === 1 ? "" : "s"}</>
                    )}…
                  </>
                )}
              </p>
              <div className="h-1.5 w-full overflow-hidden rounded bg-neutral-800">
                <div className="h-full w-1/2 animate-pulse rounded bg-indigo-500" />
              </div>
              <div className="flex justify-end pt-1">
                <button
                  type="button"
                  onClick={() => abortControllerRef.current?.abort()}
                  className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-300 hover:bg-neutral-700"
                >
                  Cancel
                </button>
              </div>
            </div>
          )}

          {phase === "results" && (
            <div className="space-y-4 text-xs">
              {requestError && (
                <p className="text-red-400">Bulk edit failed: {requestError}</p>
              )}
              {result && (
                <div className="space-y-2">
                  <p className="text-neutral-200">
                    Updated <strong>{result.succeeded}</strong> of <strong>{result.total}</strong> asset{result.total === 1 ? "" : "s"}.
                    {result.failed > 0 && (
                      <span className="ml-1 text-amber-400">({result.failed} failed)</span>
                    )}
                  </p>
                  {result.errors.length > 0 && (
                    <ul className="max-h-40 space-y-1 overflow-y-auto rounded border border-neutral-800 bg-neutral-900 p-2 text-neutral-300">
                      {result.errors.slice(0, 50).map((err) => (
                        <li key={err.nodeId}>
                          Asset #{err.nodeId}: {err.error}
                        </li>
                      ))}
                      {result.errors.length > 50 && (
                        <li className="text-neutral-500">…and {result.errors.length - 50} more</li>
                      )}
                    </ul>
                  )}
                </div>
              )}
              <div className="flex justify-end pt-2">
                <button
                  type="button"
                  onClick={() => {
                    closeDialog();
                    if (!requestError) {
                      onClearSelection();
                    }
                  }}
                  className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500"
                >
                  Done
                </button>
              </div>
            </div>
          )}
        </Dialog>
      )}
    </>
  );
}
