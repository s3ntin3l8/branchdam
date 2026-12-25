import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { useStorageLocations, useUploadFile } from "../hooks/queries";
import type { StorageLocation, UploadProgressEvent, WebUploadResponse } from "../api/types";
import DedupNotice from "./DedupNotice";
import ConfirmDialog from "./ConfirmDialog";
import { useDirtyGuard } from "../hooks/useDirtyFormGuard";
import { formatBytes } from "../lib/formatBytes";

export interface QueueItem {
  id: string;
  file: File;
  relativePath: string;
  status: "queued" | "uploading" | "complete" | "error" | "cancelled";
  progress: number;
  error?: string;
  response?: WebUploadResponse;
  abortController?: AbortController;
}

export interface DedupNoticeItem {
  id: string;
  fileName: string;
  assetId?: number;
  nodeUuid?: string;
}

// Mirrors internal/mediatype.IsHousekeepingFile: camera preview/index files and
// OS folder metadata that the server also rejects on upload.
const HOUSEKEEPING_EXTENSIONS = new Set(["thm", "scr"]);
const CAMERA_DB_PATTERN = /^[a-z]{2,4}-?\d{2,4}\.db$/i;

function isHousekeepingFile(name: string): boolean {
  const base = name.split(/[/\\]/).pop() ?? "";
  if (base === "" || base === ".") return false;
  const lower = base.toLowerCase();
  const dot = lower.lastIndexOf(".");
  if (dot >= 0 && HOUSEKEEPING_EXTENSIONS.has(lower.slice(dot + 1))) {
    return true;
  }
  if (lower === "thumbs.db" || lower === "desktop.ini") {
    return true;
  }
  return CAMERA_DB_PATTERN.test(base);
}

export default function ManualUploadZone() {
  const { data: locationsData, isLoading: loadingLocations } = useStorageLocations();
  const uploadFile = useUploadFile();

  // Memoised on the query data: a fresh array every render would re-fire
  // the default-location effect below on every render.
  const archiveLocations = useMemo(
    () => (locationsData?.locations ?? []).filter((l) => !l.readOnly && l.tier === "TIER3_MASTER_ARCHIVE"),
    [locationsData]
  );

  const [selectedLocationId, setSelectedLocationId] = useState<number | "">("");
  const [applyNamingTemplate, setApplyNamingTemplate] = useState<boolean>(true);
  const [customSubdir, setCustomSubdir] = useState<string>("");
  const [queue, setQueue] = useState<QueueItem[]>([]);
  const [dedupNotices, setDedupNotices] = useState<DedupNoticeItem[]>([]);
  const [skippedCount, setSkippedCount] = useState<number>(0);
  const [isDragging, setIsDragging] = useState<boolean>(false);
  const [isProcessingQueue, setIsProcessingQueue] = useState<boolean>(false);

  const fileInputRef = useRef<HTMLInputElement>(null);
  const folderInputRef = useRef<HTMLInputElement>(null);

  // startUploads is a long-running loop; it must see the queue as it is NOW
  // (items removed or added mid-run), not the snapshot from the click.
  const queueRef = useRef<QueueItem[]>([]);
  queueRef.current = queue;
  // Ids the current run has already started, so it tries each file once.
  const attemptedRef = useRef(new Set<string>());

  // What leaving now would cancel: the in-flight upload plus everything the
  // run has yet to try (queued, or failed/cancelled awaiting a retry).
  const pendingCount = isProcessingQueue
    ? queue.filter(
        (i) => i.status === "uploading" || (i.status !== "complete" && !attemptedRef.current.has(i.id))
      ).length
    : 0;
  const blocker = useDirtyGuard(pendingCount);

  // If the run ends while the dialog is open there is nothing left to lose,
  // so carry on to where the user was going.
  useEffect(() => {
    if (blocker.state === "blocked" && pendingCount === 0) blocker.proceed();
  }, [blocker, pendingCount]);

  // Set on unmount: stops the loop and aborts the in-flight XHR so leaving
  // the page doesn't keep uploading the rest of the queue in the background.
  // While a run is active useDirtyGuard above asks first, on in-app
  // navigation (Stay / Leave) and on tab close or reload. Switching Ingest
  // tabs does not unmount this component (IngestPage only hides its panel),
  // so the run carries on.
  const cancelledRef = useRef(false);
  // Set by "Cancel All": stops the current run after aborting the in-flight
  // upload. Unlike cancelledRef it is reset at the start of every run.
  const stopRequestedRef = useRef(false);
  useEffect(() => {
    cancelledRef.current = false;
    return () => {
      cancelledRef.current = true;
      for (const item of queueRef.current) {
        item.abortController?.abort();
      }
    };
  }, []);

  // Set default writable archive location once loaded
  React.useEffect(() => {
    if (selectedLocationId === "" && archiveLocations.length > 0) {
      setSelectedLocationId(archiveLocations[0].id);
    }
  }, [archiveLocations, selectedLocationId]);

  const addFilesToQueue = useCallback((files: { file: File; relativePath?: string }[]) => {
    const kept: { file: File; relativePath?: string }[] = [];
    let skipped = 0;
    for (const entry of files) {
      if (isHousekeepingFile(entry.file.name)) {
        skipped += 1;
      } else {
        kept.push(entry);
      }
    }
    if (skipped > 0) {
      setSkippedCount((prev) => prev + skipped);
    }
    if (kept.length === 0) return;
    const newItems: QueueItem[] = kept.map(({ file, relativePath }) => ({
      id: `${file.name}-${file.size}-${file.lastModified}-${crypto.randomUUID()}`,
      file,
      relativePath: relativePath || file.name,
      status: "queued",
      progress: 0,
    }));
    setQueue((prev) => [...prev, ...newItems]);
  }, []);

  const handleFileSelect = (e: React.ChangeEvent<HTMLInputElement>) => {
    if (!e.target.files) return;
    const fileList = Array.from(e.target.files);
    addFilesToQueue(fileList.map((file) => ({ file })));
    e.target.value = "";
  };

  const handleFolderSelect = (e: React.ChangeEvent<HTMLInputElement>) => {
    if (!e.target.files) return;
    const fileList = Array.from(e.target.files);
    addFilesToQueue(
      fileList.map((file) => ({
        file,
        relativePath: (file as unknown as { webkitRelativePath?: string }).webkitRelativePath || file.name,
      }))
    );
    e.target.value = "";
  };

  const readAllEntries = async (dirReader: FileSystemDirectoryEntry["createReader"] extends () => infer R ? R : never): Promise<FileSystemEntry[]> => {
    const entries: FileSystemEntry[] = [];
    while (true) {
      const batch = await new Promise<FileSystemEntry[]>((resolve, reject) => {
        dirReader.readEntries(resolve, reject);
      });
      if (!batch || batch.length === 0) {
        break;
      }
      entries.push(...batch);
    }
    return entries;
  };

  const traverseFileTree = async (item: FileSystemEntry, path = ""): Promise<{ file: File; relativePath: string }[]> => {
    if (item.isFile) {
      return new Promise((resolve) => {
        (item as FileSystemFileEntry).file(
          (file) => {
            resolve([{ file, relativePath: path ? `${path}/${file.name}` : file.name }]);
          },
          // An unreadable file must not leave this promise pending: that
          // would hang Promise.all in handleDrop and queue nothing at all.
          () => resolve([])
        );
      });
    } else if (item.isDirectory) {
      const dirReader = (item as FileSystemDirectoryEntry).createReader();
      try {
        const entries = await readAllEntries(dirReader);
        const results: { file: File; relativePath: string }[] = [];
        for (const entry of entries) {
          const nested = await traverseFileTree(entry, path ? `${path}/${item.name}` : item.name);
          results.push(...nested);
        }
        return results;
      } catch {
        return [];
      }
    }
    return [];
  };

  const handleDrop = async (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setIsDragging(false);

    const items = e.dataTransfer.items;
    if (items && items.length > 0) {
      const filePromises: Promise<{ file: File; relativePath: string }[]>[] = [];
      for (let i = 0; i < items.length; i++) {
        const entry = items[i].webkitGetAsEntry?.();
        if (entry) {
          filePromises.push(traverseFileTree(entry));
        } else {
          const file = items[i].getAsFile();
          if (file) filePromises.push(Promise.resolve([{ file, relativePath: file.name }]));
        }
      }
      const fileArrays = await Promise.all(filePromises);
      addFilesToQueue(fileArrays.flat());
    } else if (e.dataTransfer.files) {
      addFilesToQueue(Array.from(e.dataTransfer.files).map((file) => ({ file })));
    }
  };

  const dismissDedupNotice = useCallback((id: string) => {
    setDedupNotices((prev) => prev.filter((n) => n.id !== id));
  }, []);

  const removeItem = (id: string) => {
    dismissDedupNotice(id);
    setQueue((prev) => {
      const item = prev.find((i) => i.id === id);
      if (item?.status === "uploading" && item.abortController) {
        item.abortController.abort();
      }
      return prev.filter((i) => i.id !== id);
    });
  };

  // cancelUpload aborts one in-flight upload. The run's catch marks the
  // item "cancelled" and moves on to the next file; the cancelled file is
  // left in the queue (not removed) so it can be retried with Start Upload.
  const cancelUpload = (id: string) => {
    queueRef.current.find((i) => i.id === id)?.abortController?.abort();
  };

  // cancelAll stops the whole run: the in-flight upload is aborted and the
  // remaining queued files are left queued for a later Start Upload.
  const cancelAll = () => {
    stopRequestedRef.current = true;
    for (const item of queueRef.current) {
      item.abortController?.abort();
    }
  };

  const clearCompleted = () => {
    setDedupNotices([]);
    setQueue((prev) => prev.filter((i) => i.status !== "complete"));
  };

  const startUploads = async () => {
    if (selectedLocationId === "" || isProcessingQueue) return;
    stopRequestedRef.current = false;
    setIsProcessingQueue(true);

    // Each item is attempted at most once per run, so a failing file isn't
    // retried in a tight loop; the next pick always reads the live queue.
    const attempted = new Set<string>();
    attemptedRef.current = attempted;
    const nextItem = () =>
      queueRef.current.find(
        (i) =>
          (i.status === "queued" || i.status === "error" || i.status === "cancelled") && !attempted.has(i.id)
      );

    for (
      let item = nextItem();
      item && !cancelledRef.current && !stopRequestedRef.current;
      item = nextItem()
    ) {
      attempted.add(item.id);
      const abortController = new AbortController();

      setQueue((prev) =>
        prev.map((i) =>
          i.id === item.id ? { ...i, status: "uploading", progress: 0, error: undefined, abortController } : i
        )
      );

      try {
        let finalRelativePath = item.relativePath;
        if (!applyNamingTemplate && customSubdir.trim() !== "") {
          finalRelativePath = `${customSubdir.trim()}/${item.relativePath}`;
        }

        const res = await uploadFile.mutateAsync({
          file: item.file,
          options: {
            storageLocationId: Number(selectedLocationId),
            applyNamingTemplate,
            relativePath: !applyNamingTemplate ? finalRelativePath : undefined,
          },
          onProgress: (p: UploadProgressEvent) => {
            setQueue((prev) =>
              prev.map((i) => (i.id === item.id ? { ...i, progress: p.percent } : i))
            );
          },
          signal: abortController.signal,
        });

        if (res.isDedup) {
          setDedupNotices((prev) => [
            ...prev.filter((n) => n.id !== item.id),
            {
              id: item.id,
              fileName: item.file.name,
              assetId: res.asset?.id,
              nodeUuid: res.nodeUuid,
            },
          ]);
        }

        setQueue((prev) =>
          prev.map((i) =>
            i.id === item.id
              ? {
                  ...i,
                  status: "complete",
                  progress: 100,
                  response: res,
                  abortController: undefined,
                }
              : i
          )
        );
      } catch (err: unknown) {
        if ((err as Error)?.name === "AbortError") {
          setQueue((prev) =>
            prev.map((i) =>
              i.id === item.id ? { ...i, status: "cancelled", progress: 0, abortController: undefined } : i
            )
          );
        } else {
          setQueue((prev) =>
            prev.map((i) =>
              i.id === item.id
                ? {
                    ...i,
                    status: "error",
                    error: (err as Error)?.message || "Upload failed",
                    abortController: undefined,
                  }
                : i
            )
          );
        }
      }
    }

    if (!cancelledRef.current) setIsProcessingQueue(false);
  };

  const totalBytes = queue.reduce((sum, item) => sum + item.file.size, 0);
  const completedItems = queue.filter((i) => i.status === "complete");
  const completedBytes = queue.reduce(
    (sum, item) => sum + (item.status === "complete" ? item.file.size : (item.file.size * item.progress) / 100),
    0
  );
  const overallProgress = totalBytes > 0 ? Math.round((completedBytes / totalBytes) * 100) : 0;

  return (
    <div className="space-y-6">
      {/* Upload Configuration Bar */}
      <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 space-y-4">
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          <div>
            <label htmlFor="upload-target-location" className="mb-1 block text-xs font-medium text-neutral-300">
              Target Storage Location
            </label>
            <select
              id="upload-target-location"
              value={selectedLocationId}
              disabled={loadingLocations || isProcessingQueue}
              onChange={(e) => setSelectedLocationId(e.target.value ? Number(e.target.value) : "")}
              className="w-full rounded bg-neutral-900 border border-neutral-700 px-3 py-2 text-sm text-neutral-200 focus:border-brand focus:outline-none"
            >
              {loadingLocations ? (
                <option value="">Loading storage locations…</option>
              ) : archiveLocations.length === 0 ? (
                <option value="">No writable Master Archive locations found</option>
              ) : (
                archiveLocations.map((loc: StorageLocation) => (
                  <option key={loc.id} value={loc.id}>
                    {loc.name} ({loc.tier})
                  </option>
                ))
              )}
            </select>
            <p className="mt-1 text-xs text-neutral-500">
              Uploads land in Master Archive (TIER3_MASTER_ARCHIVE) storage locations.
            </p>
          </div>

          <fieldset>
            <legend className="mb-1 block text-xs font-medium text-neutral-300">Organization & Naming</legend>
            <div className="space-y-2">
              <label className="flex items-center gap-2 text-xs text-neutral-300">
                <input
                  type="radio"
                  name="organizationMode"
                  checked={applyNamingTemplate}
                  disabled={isProcessingQueue}
                  onChange={() => setApplyNamingTemplate(true)}
                  className="text-brand focus:ring-brand"
                />
                <span>Organize with Ingest Naming Template (from Settings)</span>
              </label>

              <label className="flex items-center gap-2 text-xs text-neutral-300">
                <input
                  type="radio"
                  name="organizationMode"
                  checked={!applyNamingTemplate}
                  disabled={isProcessingQueue}
                  onChange={() => setApplyNamingTemplate(false)}
                  className="text-brand focus:ring-brand"
                />
                <span>Preserve Folder Hierarchy / Custom Subfolder</span>
              </label>

              {!applyNamingTemplate && (
                <input
                  type="text"
                  aria-label="Subfolder"
                  placeholder="Optional subfolder (e.g. 2026/OldFootage)"
                  value={customSubdir}
                  disabled={isProcessingQueue}
                  onChange={(e) => setCustomSubdir(e.target.value)}
                  className="mt-1 w-full rounded bg-neutral-900 border border-neutral-700 px-3 py-1.5 text-xs text-neutral-200 placeholder:text-neutral-600 focus:border-brand focus:outline-none"
                />
              )}
            </div>
          </fieldset>
        </div>
      </div>

      {/* Skipped Housekeeping Files Notice */}
      {skippedCount > 0 && (
        <div
          role="status"
          aria-live="polite"
          className="flex items-center justify-between gap-3 rounded-lg border border-neutral-800 bg-neutral-900/60 px-4 py-2.5 text-xs text-neutral-300"
        >
          <span>Skipped {skippedCount} camera preview/index files (.THM, .SCR, .db)</span>
          <button
            type="button"
            onClick={() => setSkippedCount(0)}
            aria-label="Dismiss skipped files notice"
            className="rounded px-2 py-0.5 text-neutral-400 hover:bg-neutral-800 hover:text-neutral-200"
          >
            Dismiss
          </button>
        </div>
      )}

      {/* Dedup Notices */}
      {dedupNotices.length > 0 && (
        <div className="space-y-2">
          {dedupNotices.map((notice) => (
            <DedupNotice
              key={notice.id}
              fileName={notice.fileName}
              assetId={notice.assetId}
              nodeUuid={notice.nodeUuid}
              onDismiss={() => dismissDedupNotice(notice.id)}
            />
          ))}
        </div>
      )}

      {/* Drag and Drop Zone */}
      <div
        onDragOver={(e) => {
          e.preventDefault();
          setIsDragging(true);
        }}
        onDragLeave={() => setIsDragging(false)}
        onDrop={handleDrop}
        className={`flex flex-col items-center justify-center rounded-lg border-2 border-dashed p-8 text-center transition-colors ${
          isDragging ? "border-brand bg-brand/10 text-indigo-400" : "border-neutral-800 bg-neutral-900/30 text-neutral-400 hover:border-neutral-700"
        }`}
      >
        <svg
          className="mb-3 h-10 w-10 text-neutral-500"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
          xmlns="http://www.w3.org/2000/svg"
        >
          <path
            strokeLinecap="round"
            strokeLinejoin="round"
            strokeWidth={1.5}
            d="M7 16a4 4 0 01-.88-7.903A5 5 0 1115.9 6L16 6a5 5 0 011 9.9M15 13l-3-3m0 0l-3 3m3-3v12"
          />
        </svg>
        <p className="mb-1 text-sm font-medium text-neutral-200">
          Drag and drop media files or folders here
        </p>
        <p className="mb-4 text-xs text-neutral-500">
          Supports RAW camera photos, video clips, sidecar files (.xmp, .edl, .drp), and exports
        </p>

        <div className="flex flex-wrap gap-2">
          <button
            type="button"
            onClick={() => fileInputRef.current?.click()}
            disabled={isProcessingQueue || archiveLocations.length === 0}
            className="rounded bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
          >
            Choose Files
          </button>
          <button
            type="button"
            onClick={() => folderInputRef.current?.click()}
            disabled={isProcessingQueue || archiveLocations.length === 0}
            className="rounded bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
          >
            Choose Folder
          </button>
        </div>

        <input
          ref={fileInputRef}
          type="file"
          multiple
          onChange={handleFileSelect}
          className="hidden"
        />
        <input
          ref={folderInputRef}
          type="file"
          multiple
          webkitdirectory="true"
          onChange={handleFolderSelect}
          className="hidden"
        />
      </div>

      {/* Upload Queue Section */}
      {queue.length > 0 && (
        <div className="space-y-4 rounded-lg border border-neutral-800 bg-neutral-900/40 p-4">
          <div className="flex flex-wrap items-center justify-between gap-4">
            <div>
              <h3 className="text-sm font-medium text-neutral-200">Upload Queue ({queue.length} files)</h3>
              <p className="text-xs text-neutral-400">
                {completedItems.length} of {queue.length} completed ({formatBytes(completedBytes)} of {formatBytes(totalBytes)})
              </p>
            </div>
            <div className="flex items-center gap-2">
              {completedItems.length > 0 && (
                <button
                  type="button"
                  onClick={clearCompleted}
                  disabled={isProcessingQueue}
                  className="rounded bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
                >
                  Clear Completed
                </button>
              )}
              {isProcessingQueue && (
                <button
                  type="button"
                  onClick={cancelAll}
                  className="rounded border border-red-800/80 bg-red-950/60 px-3 py-1.5 text-xs font-medium text-red-300 hover:bg-red-900/60"
                >
                  Cancel All
                </button>
              )}
              <button
                type="button"
                onClick={startUploads}
                disabled={isProcessingQueue || selectedLocationId === "" || queue.every((i) => i.status === "complete")}
                className="rounded bg-sky-700 px-4 py-1.5 text-xs font-medium text-white hover:bg-sky-600 disabled:opacity-50"
              >
                {isProcessingQueue ? "Uploading…" : "Start Upload"}
              </button>
            </div>
          </div>

          {/* Overall Progress Bar */}
          {queue.length > 0 && (
            <div className="h-2 w-full overflow-hidden rounded-full bg-neutral-800">
              <div
                className="h-full bg-sky-600 transition-all duration-300"
                style={{ width: `${overallProgress}%` }}
              />
            </div>
          )}

          {/* Queue Items List */}
          <div className="max-h-80 overflow-y-auto space-y-2 pr-1">
            {queue.map((item) => (
              <div
                key={item.id}
                className="flex items-center justify-between rounded border border-neutral-800/80 bg-neutral-900/80 p-2.5 text-xs text-neutral-300"
              >
                <div className="min-w-0 flex-1 pr-4">
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-neutral-200 truncate">{item.file.name}</span>
                    <span className="text-neutral-500">({formatBytes(item.file.size)})</span>
                  </div>
                  {item.relativePath !== item.file.name && (
                    <div className="text-[11px] text-neutral-500 truncate">{item.relativePath}</div>
                  )}
                  {item.status === "uploading" && (
                    <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-neutral-800">
                      <div
                        className="h-full bg-sky-500 transition-all duration-150"
                        style={{ width: `${item.progress}%` }}
                      />
                    </div>
                  )}
                  {item.error && <div className="mt-1 text-[11px] text-red-400">{item.error}</div>}
                </div>

                <div className="flex items-center gap-2 shrink-0">
                  {item.status === "queued" && (
                    <span className="rounded bg-neutral-800 px-2 py-0.5 text-[11px] text-neutral-400">Queued</span>
                  )}
                  {item.status === "uploading" && (
                    <span className="rounded bg-sky-950 px-2 py-0.5 text-[11px] text-sky-400 font-mono">
                      {item.progress}%
                    </span>
                  )}
                  {item.status === "complete" && (
                    <div className="flex items-center gap-2">
                      {item.response?.isDedup ? (
                        <>
                          <span className="rounded bg-amber-950 border border-amber-800/60 px-2 py-0.5 text-[11px] text-amber-300 font-medium">
                            Already in library
                          </span>
                          {item.response?.asset?.id ? (
                            <Link
                              to={`/assets/${item.response.asset.id}`}
                              className="text-sky-400 underline hover:text-sky-300"
                            >
                              View existing node →
                            </Link>
                          ) : null}
                        </>
                      ) : (
                        <>
                          <span className="rounded bg-emerald-950 px-2 py-0.5 text-[11px] text-emerald-400">Ready</span>
                          {item.response?.asset?.id && (
                            <Link
                              to={`/assets/${item.response.asset.id}`}
                              className="text-sky-400 underline hover:text-sky-300"
                            >
                              View Asset
                            </Link>
                          )}
                        </>
                      )}
                    </div>
                  )}
                  {item.status === "error" && (
                    <span className="rounded bg-red-950 px-2 py-0.5 text-[11px] text-red-400">Failed</span>
                  )}
                  {item.status === "cancelled" && (
                    <span className="rounded bg-neutral-800 px-2 py-0.5 text-[11px] text-neutral-400">Cancelled</span>
                  )}
                  {item.status === "uploading" ? (
                    <button
                      type="button"
                      onClick={() => cancelUpload(item.id)}
                      className="rounded border border-neutral-700 px-2 py-0.5 text-[11px] text-neutral-300 hover:border-red-800 hover:text-red-300"
                      aria-label={`Cancel upload of ${item.file.name}`}
                    >
                      Cancel
                    </button>
                  ) : (
                    <button
                      type="button"
                      onClick={() => removeItem(item.id)}
                      className="text-neutral-500 hover:text-red-400 p-1"
                      title="Remove from queue"
                      aria-label={`Remove ${item.file.name} from upload queue`}
                    >
                      ✕
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {blocker.state === "blocked" && pendingCount > 0 && (
        <ConfirmDialog
          title="Leave this page?"
          body={`${pendingCount} ${pendingCount === 1 ? "upload" : "uploads"} will be cancelled.`}
          cancelLabel="Stay"
          confirmLabel="Leave"
          pendingLabel="Leaving…"
          isPending={false}
          onConfirm={() => blocker.proceed()}
          onCancel={() => blocker.reset()}
        />
      )}
    </div>
  );
}
