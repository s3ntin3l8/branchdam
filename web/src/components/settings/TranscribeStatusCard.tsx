import { useTranscribeStatus } from "../../hooks/queries";

export default function TranscribeStatusCard() {
  const { data: status, isLoading, isError } = useTranscribeStatus({ refetchInterval: 5_000 });
  if (!isLoading && !isError && status?.enabled === false) return null;

  const engine = !status?.configured ? "Not configured (no engine URL)" : status.reachable ? "Reachable" : "Unreachable";
  const engineClass = status?.configured && status.reachable ? "text-emerald-300" : "text-amber-300";

  return (
    <section
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
      aria-labelledby="transcribe-status-heading"
    >
      <h3 id="transcribe-status-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Transcription status
      </h3>
      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading…</p>
      ) : isError || !status ? (
        <p role="alert" className="text-sm text-red-400">
          Could not load the transcription status.
        </p>
      ) : (
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
          <dt className="text-neutral-400">Enabled</dt>
          <dd className="text-neutral-200">Yes</dd>
          <dt className="text-neutral-400">Engine</dt>
          <dd className={engineClass}>{engine}</dd>
          <dt className="text-neutral-400">Model</dt>
          <dd className="text-neutral-200 [overflow-wrap:anywhere]">{status.model || "—"}</dd>
          <dt className="text-neutral-400">Progress</dt>
          <dd className="text-neutral-200">
            {status.transcribed} transcribed · {status.backlog} to do · {status.failed} failed · {status.skipped} skipped
          </dd>
        </dl>
      )}
    </section>
  );
}
