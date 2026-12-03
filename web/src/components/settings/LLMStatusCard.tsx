import { useLLMStatus, useTestLLMConnection } from "../../hooks/queries";

// Status of the opt-in server-side LLM (docs/llm.md): which data leaves the
// server and to which host, a warning for an endpoint off the private
// network, Test connection and the summary progress.
export default function LLMStatusCard() {
  const { data: status, isLoading, isError } = useLLMStatus({ refetchInterval: 5_000 });
  const test = useTestLLMConnection();

  const endpoint = !status?.configured
    ? "Not configured (no endpoint URL or model)"
    : !status.enabled
      ? "Not checked (LLM is off)"
      : status.reachable
        ? "Reachable"
        : "Unreachable";
  const endpointClass = status?.enabled && status.configured && status.reachable ? "text-emerald-300" : "text-amber-300";

  return (
    <section
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
      aria-labelledby="llm-status-heading"
    >
      <h3 id="llm-status-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        LLM status
      </h3>
      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading…</p>
      ) : isError || !status ? (
        <p role="alert" className="text-sm text-red-400">
          Could not load the LLM status.
        </p>
      ) : (
        <>
          {status.host && !status.privateEndpoint && (
            <p role="alert" className="mb-3 rounded border border-amber-800/60 bg-amber-950/30 p-2 text-sm text-amber-300">
              <span className="font-mono">{status.host}</span> is not on a private network: transcripts sent to it leave
              your network and may be kept by that provider.
            </p>
          )}
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
            <dt className="text-neutral-400">Enabled</dt>
            <dd className="text-neutral-200">
              {status.enabled ? "Yes" : "No"} · Summaries {status.summariesEnabled ? "on" : "off"}
            </dd>
            <dt className="text-neutral-400">Sent to</dt>
            <dd className="font-mono text-neutral-200 [overflow-wrap:anywhere]">{status.host || "—"}</dd>
            <dt className="text-neutral-400">Endpoint</dt>
            <dd className={endpointClass}>{endpoint}</dd>
            <dt className="text-neutral-400">Model</dt>
            <dd className="text-neutral-200 [overflow-wrap:anywhere]">{status.model || "—"}</dd>
            <dt className="text-neutral-400">Data sent</dt>
            <dd className="text-neutral-200">Transcript text with segment times, and the file name</dd>
            <dt className="text-neutral-400">Never sent</dt>
            <dd className="text-neutral-200">
              File paths, file bytes, face or CLIP vectors, person names, credentials, user accounts
            </dd>
            <dt className="text-neutral-400">Progress</dt>
            <dd className="text-neutral-200">
              {status.summarized} summarized · {status.backlog} to do · {status.failed} failed
            </dd>
          </dl>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => test.mutate()}
              disabled={test.isPending || !status.enabled}
              className="rounded border border-neutral-700 px-2 py-1 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
            >
              {test.isPending ? "Testing…" : "Test connection"}
            </button>
            {!status.enabled && <span className="text-xs text-neutral-400">Enable the LLM to test the connection.</span>}
            {test.data?.ok && (
              <span role="status" className="text-sm text-emerald-300">
                Connection OK
              </span>
            )}
            {test.data && !test.data.ok && (
              <span role="alert" className="text-sm text-red-400 [overflow-wrap:anywhere]">
                Connection failed: {test.data.error}
              </span>
            )}
            {test.isError && (
              <span role="alert" className="text-sm text-red-400">
                Connection test failed.
              </span>
            )}
          </div>
        </>
      )}
    </section>
  );
}
