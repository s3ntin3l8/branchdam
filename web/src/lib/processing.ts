import type { ProcessingFailure, ProcessingWorker } from "../api/types";

// In the order the server pages failures (db.ProcessingWorkers).
export const PROCESSING_WORKERS: ProcessingWorker[] = [
  "transcription",
  "ocr",
  "smartSearch",
  "faces",
  "summaries",
  "thumbnails",
  "hashBackfill",
  "rehash",
];

export const PROCESSING_WORKER_LABELS: Record<ProcessingWorker, string> = {
  transcription: "Transcription",
  ocr: "OCR",
  smartSearch: "Smart search",
  faces: "Faces",
  summaries: "Summaries",
  thumbnails: "Thumbnails",
  hashBackfill: "Hash backfill",
  rehash: "Rehash",
};

// A retry of most workers resets the attempt count while the item stays
// listed until the worker reaches it. Hash backfill and rehash keep theirs.
export function processingAttemptsLabel(item: ProcessingFailure): string {
  return item.attempts === 0 ? "Queued" : String(item.attempts);
}
