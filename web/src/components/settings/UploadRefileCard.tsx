import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { api } from "../../api/client";
import type { UploadRefileResponse } from "../../api/types";
import ConfirmDialog from "../ConfirmDialog";

function formatUtc(unix?: number): string {
  if (unix === undefined) return "none";
  return `${new Date(unix * 1000).toISOString().slice(0, 16).replace("T", " ")} UTC`;
}

function ResultSummary({ result }: { result: UploadRefileResponse }) {
  if (result.applied) {
    return (
      <p className="text-xs text-neutral-300" data-testid="upload-refile-summary">
        Re-dated {result.redated} {result.redated === 1 ? "upload" : "uploads"}, moved {result.moved}{" "}
        {result.moved === 1 ? "file" : "files"}
        {result.failed.length > 0 ? `, ${result.failed.length} failed` : ""}.
        {result.more ? " More remain: run it again." : ""}
      </p>
    );
  }
  return (
    <p className="text-xs text-neutral-300" data-testid="upload-refile-summary">
      Dry run: {result.items.length} {result.items.length === 1 ? "upload" : "uploads"} to change
      {result.skippedTotal > 0 ? `, ${result.skippedTotal} left alone` : ""}.
      {result.more ? " More remain after this batch." : ""}
    </p>
  );
}

export default function UploadRefileCard() {
  const [result, setResult] = useState<UploadRefileResponse | null>(null);
  const [confirmOpen, setConfirmOpen] = useState(false);

  const run = useMutation({
    mutationFn: (apply: boolean) => api.uploadRefile({ apply }),
    onSuccess: (data) => {
      setResult(data);
      setConfirmOpen(false);
    },
    onError: () => setConfirmOpen(false),
  });

  const canApply = result !== null && !result.applied && result.items.length > 0 && !run.isPending;

  return (
    <div
      id="upload-refile-card"
      data-testid="upload-refile-card"
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
    >
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Fix dates and folders of uploads
      </h3>
      <p className="mb-3 text-xs text-neutral-500">
        Dates uploads that were dated at their upload time from the date in their file name, and moves uploads
        whose folder no longer matches their capture date. Files found by a scan in your own folders are never
        moved. Companion files move with their asset.
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          onClick={() => run.mutate(false)}
          disabled={run.isPending}
          className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
        >
          {run.isPending && !confirmOpen ? "Checking…" : "Dry run"}
        </button>
        <button
          type="button"
          onClick={() => setConfirmOpen(true)}
          disabled={!canApply}
          className="rounded border border-red-800/70 bg-red-950/40 px-3 py-1.5 text-xs font-medium text-red-400 hover:bg-red-950/70 disabled:opacity-50"
        >
          Apply
        </button>
      </div>

      {run.isError && (
        <p role="alert" className="mt-3 text-sm text-red-400">
          {run.error instanceof Error ? run.error.message : "Request failed"}
        </p>
      )}

      {result && (
        <div className="mt-4 space-y-3 border-t border-neutral-800 pt-3" aria-live="polite">
          <ResultSummary result={result} />

          {result.items.length > 0 && (
            <div className="overflow-x-auto rounded border border-neutral-800">
              <table className="w-full border-collapse text-left text-xs">
                <thead className="bg-neutral-950/60 text-neutral-400">
                  <tr>
                    <th className="px-2.5 py-1.5 font-medium">File</th>
                    <th className="px-2.5 py-1.5 font-medium">Date</th>
                    <th className="px-2.5 py-1.5 font-medium">Move</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-neutral-800/70">
                  {result.items.map((item) => (
                    <tr key={item.nodeId} className="align-top text-neutral-300">
                      <td className="break-all px-2.5 py-1.5">{item.fileName}</td>
                      <td className="whitespace-nowrap px-2.5 py-1.5 text-neutral-400">
                        {item.redated
                          ? `${formatUtc(item.oldCapturedAtUnix)} → ${formatUtc(item.newCapturedAtUnix)}`
                          : "unchanged"}
                      </td>
                      <td className="min-w-[14rem] break-all px-2.5 py-1.5 font-mono text-[11px] text-neutral-400">
                        {item.moves.length === 0
                          ? "stays"
                          : item.moves.map((m) => (
                              <div key={`${m.nodeId}-${m.from}`}>
                                {m.from} → {m.to}
                              </div>
                            ))}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {result.skipped.length > 0 && (
            <div>
              <p className="mb-1 text-xs font-medium text-neutral-400">Left alone</p>
              <ul className="max-h-40 space-y-1 overflow-y-auto text-[11px] text-neutral-400">
                {result.skipped.map((s) => (
                  <li key={s.nodeId}>
                    <span className="text-neutral-300">{s.fileName}</span>
                    <span className="text-amber-400"> ({s.reason})</span>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {result.failed.length > 0 && (
            <ul role="alert" className="space-y-1 text-[11px] text-red-400">
              {result.failed.map((f) => (
                <li key={f.nodeId}>
                  {f.fileName}: {f.reason}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {confirmOpen && (
        <ConfirmDialog
          title="Fix dates and folders of uploads?"
          body={
            <p>
              This sets the capture date of {result?.items.filter((i) => i.redated).length ?? 0} uploads from their file
              names and moves their files and companion files on disk. Nothing is overwritten. It works in batches;
              run it again if more remain.
            </p>
          }
          confirmLabel="Apply"
          pendingLabel="Applying…"
          isPending={run.isPending}
          error={run.error}
          errorLabel="Failed"
          onConfirm={() => run.mutate(true)}
          onCancel={() => setConfirmOpen(false)}
        />
      )}
    </div>
  );
}
