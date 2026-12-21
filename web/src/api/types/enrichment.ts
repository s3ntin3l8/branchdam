// One time-coded piece of an asset's spoken-word transcript
// (GET /api/v1/assets/{id}/transcript, docs/transcription.md).
export interface TranscriptSegment {
  startMs: number;
  endMs: number;
  text: string;
  // Only with ?words=true, and only when the transcript has word timestamps
  // (transcribe.wordTimestamps). The web UI does not use them yet.
  words?: TranscriptWord[];
}

// One spoken word with its own time span, in milliseconds from the start.
export interface TranscriptWord {
  startMs: number;
  endMs: number;
  word: string;
}

// A list result matched through its spoken words (q=): the earliest
// matching segment's offset and text.
export interface TranscriptMatch {
  startMs: number;
  text: string;
}

// GET /api/v1/assets/{id}/transcript. sourceNodeId names the proxy master
// or audio companion supplying the text.
export interface AssetTranscript {
  nodeId: number;
  sourceNodeId?: number;
  language?: string;
  model: string;
  state: "DONE" | "FAILED" | "SKIPPED";
  error?: string;
  segments: TranscriptSegment[];
  // The generated summary of the current transcript (docs/llm.md); absent
  // when there is none.
  summary?: TranscriptSummary;
}

// A chapter of a generated summary; startMs is a segment start.
export interface TranscriptChapter {
  startMs: number;
  title: string;
}

// An LLM summary of a transcript, attributed to its model and time.
export interface TranscriptSummary {
  text: string;
  chapters: TranscriptChapter[];
  model: string;
  createdAt: string;
}

// One recognised on-screen line at a moment in the asset
// (GET /api/v1/assets/{id}/ocr, docs/ocr.md). frameMs is 0 for a still.
export interface OcrLine {
  frameMs: number;
  text: string;
  confidence: number;
}

// A list result matched through its on-screen text (q=): the earliest
// matching line's frame offset and text.
export interface OcrMatch {
  frameMs: number;
  text: string;
}

// A list result filtered by person: the span and best frame, in
// milliseconds, of that person's visible appearance.
export interface PersonMatch {
  firstMs: number;
  lastMs: number;
  bestFrameMs: number;
  frames: number;
  // Sampled times (ms, ascending) the person was found, and the spacing
  // between sampled frames in the clip. Samples: a gap is unseen, not absent.
  // Absent when the clip has no frame rows yet. Not shown in the UI.
  seenMs?: number[];
  sampleStepMs?: number;
}

// GET /api/v1/assets/{id}/ocr. A proxy returns its master's lines and
// names it in sourceNodeId.
export interface AssetOcr {
  nodeId: number;
  sourceNodeId?: number;
  state: "DONE" | "FAILED" | "SKIPPED";
  error?: string;
  lines: OcrLine[];
}

// GET /api/v1/assets/{id}/enrichment: what each background enrichment did
// for one asset. disabled = the worker is off; notApplicable = outside the
// worker's candidate rules; pending = applicable and enabled, no result yet.
export type EnrichmentState = "done" | "failed" | "skipped" | "pending" | "notApplicable" | "disabled";

export interface EnrichmentEntry {
  state: EnrichmentState;
  // The stored failure or skip reason, or why the state is what it is; may be empty.
  reason: string;
  // Unix seconds; only on done and failed.
  updatedAt?: number;
}

export interface AssetEnrichment {
  nodeId: number;
  faces: EnrichmentEntry;
  smartSearch: EnrichmentEntry;
  transcript: EnrichmentEntry;
  ocr: EnrichmentEntry;
  summary: EnrichmentEntry;
}
