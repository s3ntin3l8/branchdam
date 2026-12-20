import { Link } from "react-router";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import {
  useFaceStatus,
  useLLMStatus,
  useOcrStatus,
  useSmartSearchStatus,
  useTranscribeStatus,
} from "../../hooks/queries";

interface EngineState {
  enabled: boolean;
  configured: boolean;
  reachable: boolean;
}

interface Row {
  id: string;
  name: string;
  path: string;
  loading: boolean;
  // The shared status hooks report `enabled` from the same registry field the
  // feature's page edits (faces.enabled, smartSearch.enabled, ...).
  state?: EngineState;
  // The progress line shown when the feature is on, configured and reachable.
  progress?: string;
  warning?: string;
}

// One line: why a feature is not working, else how far it has got.
function summarize(row: Row): { text: string; tone: string } {
  if (row.loading) return { text: "Loading…", tone: "text-neutral-400" };
  const s = row.state;
  if (!s) return { text: "Could not load the status", tone: "text-red-300" };
  if (!s.enabled) return { text: "Not running", tone: "text-neutral-400" };
  if (!s.configured) return { text: "Not configured", tone: "text-amber-300" };
  if (!s.reachable) return { text: "Unreachable", tone: "text-red-300" };
  if (row.warning) return { text: row.warning, tone: "text-amber-300" };
  return { text: row.progress ?? "Reachable", tone: "text-neutral-200" };
}

// The Intelligence overview: one row per opt-in feature with its on/off state
// and a one-line health or progress summary, from the same query hooks the
// feature's own status card uses. Switching a feature on or off stays on its page.
export default function IntelligencePage() {
  // Poll like the feature status cards: the workers only nudge SSE when a scan ends DONE.
  const faces = useFaceStatus();
  const smart = useSmartSearchStatus({ refetchInterval: 5_000 });
  const transcribe = useTranscribeStatus({ refetchInterval: 5_000 });
  const ocr = useOcrStatus({ refetchInterval: 5_000 });
  const llm = useLLMStatus({ refetchInterval: 5_000 });

  const rows: Row[] = [
    {
      id: "faces",
      name: "Faces",
      path: "/settings/faces",
      loading: faces.isLoading,
      state: faces.data,
      progress: faces.data
        ? `${faces.data.scans?.DONE ?? 0} scanned · ${faces.data.backlog ?? 0} to do · ${faces.data.scans?.FAILED ?? 0} failed`
        : undefined,
      warning: faces.data?.modelMismatch
        ? "Face data from another model exists"
        : undefined,
    },
    {
      id: "smart-search",
      name: "Smart search",
      path: "/settings/smart-search",
      loading: smart.isLoading,
      state: smart.data,
      progress: smart.data
        ? `${smart.data.indexed} indexed · ${smart.data.backlog} to do · ${smart.data.failed} failed`
        : undefined,
      warning: smart.data?.reindexing
        ? "Re-indexing for the configured model"
        : undefined,
    },
    {
      id: "transcription",
      name: "Transcription",
      path: "/settings/transcription",
      loading: transcribe.isLoading,
      state: transcribe.data,
      progress: transcribe.data
        ? `${transcribe.data.transcribed} transcribed · ${transcribe.data.backlog} to do · ${transcribe.data.failed} failed`
        : undefined,
    },
    {
      id: "ocr",
      name: "On-screen text",
      path: "/settings/ocr",
      loading: ocr.isLoading,
      state: ocr.data,
      progress: ocr.data
        ? `${ocr.data.scanned} scanned · ${ocr.data.backlog} to do · ${ocr.data.failed} failed`
        : undefined,
    },
    {
      id: "llm",
      name: "LLM & summaries",
      path: "/settings/llm",
      loading: llm.isLoading,
      state: llm.data,
      progress: llm.data
        ? `${llm.data.summarized} summarized · ${llm.data.backlog} to do · ${llm.data.failed} failed`
        : undefined,
    },
  ];

  return (
    <>
      <SettingsPageTitle>Overview</SettingsPageTitle>
      <ul
        aria-label="Intelligence features"
        data-testid="intelligence-overview"
        className="divide-y divide-neutral-800 rounded-lg border border-neutral-800 bg-neutral-900/50"
      >
        {rows.map((row) => {
          const summary = summarize(row);
          return (
            <li
              key={row.id}
              data-testid={`intelligence-row-${row.id}`}
              className="flex flex-wrap items-center gap-x-4 gap-y-1 p-4 text-sm"
            >
              <span className="w-44 font-medium text-neutral-100">
                {row.name}
              </span>
              <span
                className={`w-10 text-xs font-semibold uppercase tracking-wider ${row.state?.enabled ? "text-emerald-300" : "text-neutral-500"}`}
              >
                {row.state ? (row.state.enabled ? "On" : "Off") : ""}
              </span>
              <span
                data-testid={
                  row.loading ? undefined : `intelligence-summary-${row.id}`
                }
                className={`min-w-0 flex-1 ${summary.tone}`}
              >
                {summary.text}
              </span>
              <Link
                to={row.path}
                aria-label={`Open ${row.name} settings`}
                className="text-indigo-400 hover:underline"
              >
                Open
              </Link>
            </li>
          );
        })}
      </ul>
    </>
  );
}
