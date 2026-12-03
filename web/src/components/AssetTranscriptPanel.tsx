import { useState } from "react";
import { useAssetTranscript, useTranscribeStatus } from "../hooks/queries";
import { formatMediaTime } from "../lib/videoMetadata";
import TranscriptSummaryBlock from "./TranscriptSummaryBlock";

interface AssetTranscriptPanelProps {
  assetId: number;
  onSeek?: (startMs: number) => void;
}

export default function AssetTranscriptPanel({ assetId, onSeek }: AssetTranscriptPanelProps) {
  const [filter, setFilter] = useState("");
  const { data: status } = useTranscribeStatus();
  const { data: transcript, isError } = useAssetTranscript(assetId, status?.enabled === true);
  if (!status?.enabled || (!transcript && !isError)) return null;

  const search = filter.trim().toLowerCase();
  const segments = transcript?.segments ?? [];
  const visible = search ? segments.filter(({ text }) => text.toLowerCase().includes(search)) : segments;

  return (
    <section aria-labelledby="asset-transcript-heading" className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 id="asset-transcript-heading" className="text-sm font-semibold text-neutral-200">Transcript</h3>
          {transcript && (
            <p className="mt-1 break-words text-xs text-neutral-400">
              Language: {transcript.language || "Unknown"} · Model: {transcript.model}
            </p>
          )}
        </div>
        {segments.length > 0 && (
          <input
            type="search"
            aria-label="Search transcript"
            placeholder="Search transcript"
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
            className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-sm text-neutral-200 placeholder:text-neutral-400 sm:w-56"
          />
        )}
      </div>
      {isError && <p className="mt-3 text-sm text-red-400" role="alert">Could not load the transcript.</p>}
      {transcript && <TranscriptSummaryBlock assetId={assetId} transcript={transcript} onSeek={onSeek} />}
      {transcript && transcript.state !== "DONE" && (
        <p className="mt-3 text-sm text-neutral-400">
          {transcript.state === "FAILED" ? "Transcription failed." : "Transcription skipped."}
          {transcript.error && ` ${transcript.error}`}
        </p>
      )}
      {visible.length > 0 ? (
        <ol className="mt-3 max-h-80 divide-y divide-neutral-800 overflow-y-auto rounded border border-neutral-800">
          {visible.map(({ startMs, endMs, text }, index) => {
            const time = formatMediaTime(startMs);
            const rowClass = "grid w-full grid-cols-[auto_1fr] items-baseline gap-3 px-3 py-2 text-left text-sm";
            const content = (
              <>
                <span className={`tabular-nums ${onSeek ? "text-sky-400" : "text-neutral-400"}`}>{time}{" "}</span>
                <span className="text-neutral-200 [overflow-wrap:anywhere]">{text}</span>
              </>
            );
            return (
              <li key={`${startMs}-${endMs}-${index}`}>
                {onSeek ? (
                  <button
                    type="button"
                    aria-label={`Seek to ${time} ${text}`}
                    onClick={() => onSeek(startMs)}
                    className={`${rowClass} hover:bg-neutral-800 focus-visible:outline focus-visible:-outline-offset-2 focus-visible:outline-sky-400`}
                  >
                    {content}
                  </button>
                ) : <div className={rowClass}>{content}</div>}
              </li>
            );
          })}
        </ol>
      ) : search ? (
        <p role="status" className="mt-3 text-sm text-neutral-400">No matching segments.</p>
      ) : transcript?.state === "DONE" ? (
        <p className="mt-3 text-sm text-neutral-400">No speech detected.</p>
      ) : null}
    </section>
  );
}
