import { useCallback, useState, type FormEvent } from "react";
import { Link } from "react-router";
import ConfirmDialog from "../ConfirmDialog";
import Thumbnail from "../Thumbnail";
import { useDebouncedValue } from "../../hooks/useDebouncedValue";
import {
  useAcceptTagRuleSuggestion,
  useCreateTagRule,
  useDeleteTagRule,
  useTagRuleCount,
  useTagRulePreview,
  useMe,
  useRunTagRuleSuggestions,
  useTagRuleSuggestions,
  useTagRules,
  useUpdateTagRule,
} from "../../hooks/queries";
import type { ScanJob, TagRule, TagRuleInput, TagRuleSuggestion } from "../../api/types";
import { thumbnailVersion } from "../../lib/thumbnailVersion";

// Tag rules (docs/smart-search.md "Tag rules"): a CLIP text prompt that tags
// every asset whose best frame scores at or above a threshold. The editor
// scores its unsaved values live (POST /api/v1/tag-rules/preview, writes
// nothing) so the threshold can be tuned before the rule is saved.

const PROMPT_MAX_CHARS = 256;
const DEFAULT_THRESHOLD = 0.24;
// How long the prompt and threshold must hold still before the preview
// re-scores them: one request per pause, not one per keystroke or slider step.
const PREVIEW_DEBOUNCE_MS = 400;

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

// Several rules may share a tag (docs/smart-search.md), so a row's control
// names carry the threshold too, keeping "Edit rule beach" unambiguous.
function ruleLabel(rule: TagRule): string {
  return `${rule.tag} (threshold ${rule.threshold.toFixed(2)})`;
}

function validateTagRuleInput(
  tagRaw: string,
  promptRaw: string,
  threshold: number,
  enabled: boolean,
): { value: TagRuleInput } | { error: string } {
  const tag = tagRaw.trim();
  if (!tag) return { error: "Tag is required." };
  const prompt = promptRaw.trim();
  if (!prompt) return { error: "Prompt is required." };
  if ([...prompt].length > PROMPT_MAX_CHARS) {
    return { error: `Prompt must be at most ${PROMPT_MAX_CHARS} characters.` };
  }
  if (!Number.isFinite(threshold) || threshold < 0 || threshold > 1) {
    return { error: "Threshold must be between 0 and 1." };
  }
  return { value: { tag, prompt, threshold, enabled } };
}

function TagRulePreviewGrid({ prompt, threshold }: { prompt: string; threshold: number }) {
  const debouncedPrompt = useDebouncedValue(prompt.trim(), PREVIEW_DEBOUNCE_MS);
  const debouncedThreshold = useDebouncedValue(threshold, PREVIEW_DEBOUNCE_MS);
  const preview = useTagRulePreview(debouncedPrompt, debouncedThreshold);
  const settling = debouncedPrompt !== prompt.trim() || debouncedThreshold !== threshold || preview.isFetching;

  let body;
  if (debouncedPrompt === "") {
    body = <p className="text-xs text-neutral-400">Type a prompt to preview which assets it would tag.</p>;
  } else if (preview.isError) {
    body = (
      <p role="alert" className="text-xs text-red-400">
        Preview failed: {errorText(preview.error)}
      </p>
    );
  } else if (!preview.data) {
    body = <p className="text-xs text-neutral-400">Scoring…</p>;
  } else if (preview.data.matches.length === 0) {
    body = <p className="text-xs text-neutral-400">No asset scores at or above this threshold.</p>;
  } else {
    body = (
      <ul aria-label="Preview matches" className="grid grid-cols-3 gap-2 sm:grid-cols-4 lg:grid-cols-5">
        {preview.data.matches.map((m) => (
          <li key={m.nodeUuid}>
            {/* A new tab, so following a match keeps the unsaved prompt and threshold being tuned. */}
            <Link
              to={`/assets/${m.assetId}`}
              target="_blank"
              rel="noreferrer"
              className="block rounded border border-neutral-800 bg-neutral-900 p-1 hover:border-neutral-600"
            >
              <Thumbnail
                assetId={m.assetId}
                thumbState="READY"
                version={thumbnailVersion(m)}
                alt={m.fileName}
                className="aspect-square w-full rounded object-cover"
              />
              <span className="mt-1 block truncate text-xs text-neutral-300" title={m.fileName}>
                {m.fileName}
              </span>
              <span className="flex items-center justify-between gap-1">
                <span className="font-mono text-xs text-neutral-400">{m.score.toFixed(3)}</span>
                {/* The index keeps archived and trashed footage, so the preview counts it too; say which. */}
                {m.lifecycleState !== "ACTIVE" && (
                  <span className="rounded border border-amber-800 px-1 text-[10px] uppercase text-amber-400">
                    {m.lifecycleState.toLowerCase()}
                  </span>
                )}
              </span>
            </Link>
          </li>
        ))}
      </ul>
    );
  }

  return (
    <section aria-label="Live preview" className="space-y-2" aria-busy={settling}>
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="text-xs font-semibold uppercase tracking-wider text-neutral-400">Live preview</h3>
        {debouncedPrompt !== "" && preview.data && !preview.isError && (
          <p className="text-xs text-neutral-400" aria-live="polite">
            {preview.data.count} asset{preview.data.count === 1 ? "" : "s"} would be tagged
            {preview.data.count > preview.data.matches.length && ` (best ${preview.data.matches.length} shown)`}
            {preview.data.model && <span className="text-neutral-400"> · {preview.data.model}</span>}
          </p>
        )}
      </div>
      {body}
    </section>
  );
}

interface TagRuleFormProps {
  idPrefix: string;
  initial?: TagRule;
  submitLabel: string;
  pendingLabel: string;
  isPending: boolean;
  serverError: unknown;
  onSubmit: (input: TagRuleInput) => void;
  onCancel: () => void;
}

function TagRuleForm({
  idPrefix,
  initial,
  submitLabel,
  pendingLabel,
  isPending,
  serverError,
  onSubmit,
  onCancel,
}: TagRuleFormProps) {
  const [tag, setTag] = useState(initial?.tag ?? "");
  const [prompt, setPrompt] = useState(initial?.prompt ?? "");
  const [threshold, setThreshold] = useState(initial?.threshold ?? DEFAULT_THRESHOLD);
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const [validationError, setValidationError] = useState<string | null>(null);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setValidationError(null);
    const result = validateTagRuleInput(tag, prompt, threshold, enabled);
    if ("error" in result) {
      setValidationError(result.error);
      return;
    }
    onSubmit(result.value);
  };

  const errorMessage = validationError ?? (serverError ? errorText(serverError) : null);
  const inputClass = "w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-sm text-neutral-200";

  return (
    <form onSubmit={handleSubmit} noValidate className="space-y-4">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <div>
          <label htmlFor={`${idPrefix}-tag`} className="mb-1 block text-xs text-neutral-400">
            Tag
          </label>
          <input
            id={`${idPrefix}-tag`}
            type="text"
            value={tag}
            onChange={(e) => setTag(e.target.value)}
            placeholder="e.g. beach"
            className={inputClass}
          />
        </div>
        <div className="sm:col-span-2">
          <label htmlFor={`${idPrefix}-prompt`} className="mb-1 block text-xs text-neutral-400">
            Prompt
          </label>
          <input
            id={`${idPrefix}-prompt`}
            type="text"
            value={prompt}
            maxLength={PROMPT_MAX_CHARS}
            onChange={(e) => setPrompt(e.target.value)}
            placeholder="e.g. a photo of a beach"
            className={inputClass}
          />
        </div>
      </div>

      <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-3">
        <div className="sm:col-span-2">
          <label htmlFor={`${idPrefix}-threshold`} className="mb-1 flex justify-between text-xs text-neutral-400">
            <span>Threshold</span>
            <span className="font-mono text-neutral-300">{threshold.toFixed(2)}</span>
          </label>
          <input
            id={`${idPrefix}-threshold`}
            type="range"
            min={0}
            max={1}
            step={0.01}
            value={threshold}
            onChange={(e) => setThreshold(Number(e.target.value))}
            className="w-full accent-neutral-400"
          />
          <p className="mt-1 text-xs text-neutral-400">
            The best-frame CLIP score an asset needs to get the tag. Lower tags more.
          </p>
        </div>
        <label className="flex items-center gap-2 pb-5 text-sm text-neutral-300">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          Enabled
        </label>
      </div>

      <TagRulePreviewGrid prompt={prompt} threshold={threshold} />

      {errorMessage && (
        <p role="alert" className="text-xs text-red-400">
          {errorMessage}
        </p>
      )}

      <div className="flex items-center gap-2">
        <button
          type="submit"
          disabled={isPending}
          className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          {isPending ? pendingLabel : submitLabel}
        </button>
        <button
          type="button"
          onClick={onCancel}
          className="rounded border border-neutral-800 px-3 py-1.5 text-xs text-neutral-400 hover:text-neutral-200"
        >
          Cancel
        </button>
      </div>
    </form>
  );
}

function TagRuleMatchCount({ rule }: { rule: TagRule }) {
  const { data, isError, error, isLoading } = useTagRuleCount(rule.id, rule.updatedAt);
  if (isLoading) return <span className="text-xs text-neutral-400">…</span>;
  if (isError) {
    return (
      <span className="text-xs text-neutral-400" title={errorText(error)}>
        — matches
      </span>
    );
  }
  const n = data?.count ?? 0;
  return (
    <span className="text-xs text-neutral-400">
      {n} match{n === 1 ? "" : "es"}
    </span>
  );
}

// Dismissed suggestions are a per-browser preference: the server keeps the
// job's proposals, this list hides the ones an admin waved away.
export const DISMISSED_SUGGESTIONS_STORAGE_KEY = "branchdam.tagRuleSuggestions.dismissed";

function readDismissed(): string[] {
  try {
    const raw = localStorage.getItem(DISMISSED_SUGGESTIONS_STORAGE_KEY);
    if (raw === null) return [];
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter((p): p is string => typeof p === "string") : [];
  } catch {
    return [];
  }
}

function writeDismissed(prompts: string[]): void {
  try {
    localStorage.setItem(DISMISSED_SUGGESTIONS_STORAGE_KEY, JSON.stringify(prompts));
  } catch {
    /* storage unavailable (private mode, quota) -- dismissals are session-only */
  }
}

function suggestionJobStatus(job: ScanJob | undefined): string {
  if (!job) return "Score a built-in vocabulary of photo and video concepts against your library to find rules worth adding.";
  switch (job.state) {
    case "RUNNING":
      return "Scoring the vocabulary against your library…";
    case "FAILED":
      return `The last run failed${job.lastError ? `: ${job.lastError}` : "."}`;
    case "CANCELLED":
      return "The last run was cancelled.";
    default:
      return `Last run scored ${job.filesSeen} prompt${job.filesSeen === 1 ? "" : "s"}.${job.lastError ? ` ${job.lastError}` : ""}`;
  }
}

function SuggestionRow({
  suggestion,
  pending,
  onAccept,
  onDismiss,
}: {
  suggestion: TagRuleSuggestion;
  pending: boolean;
  onAccept: () => void;
  onDismiss: () => void;
}) {
  return (
    <li className="space-y-2 py-3 first:pt-0 last:pb-0">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-sm font-medium text-neutral-200">{suggestion.tagName}</span>
            <span className="text-xs text-neutral-400">
              {suggestion.matchCount} match{suggestion.matchCount === 1 ? "" : "es"}
            </span>
          </div>
          <p className="break-words text-xs text-neutral-400">“{suggestion.prompt}”</p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            aria-label={`Accept suggestion ${suggestion.tagName} (${suggestion.prompt})`}
            disabled={pending}
            onClick={onAccept}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
          >
            Accept
          </button>
          <button
            type="button"
            aria-label={`Dismiss suggestion ${suggestion.tagName} (${suggestion.prompt})`}
            onClick={onDismiss}
            className="rounded border border-neutral-800 px-2.5 py-1 text-xs text-neutral-400 hover:text-neutral-200"
          >
            Dismiss
          </button>
        </div>
      </div>
      {suggestion.sampleNodeIds.length > 0 && (
        <ul aria-label={`Samples for ${suggestion.tagName}`} className="grid grid-cols-5 gap-2 sm:max-w-md">
          {suggestion.sampleNodeIds.map((id) => (
            <li key={id}>
              <Link
                to={`/assets/${id}`}
                target="_blank"
                rel="noreferrer"
                className="block rounded border border-neutral-800 bg-neutral-900 p-0.5 hover:border-neutral-600"
              >
                <Thumbnail
                  assetId={id}
                  thumbState="READY"
                  alt={`Sample ${id} for ${suggestion.tagName}`}
                  className="aspect-square w-full rounded object-cover"
                />
              </Link>
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

// TagRuleSuggestionsPanel lists the suggestion job's proposals (admin only).
// Accept creates a disabled rule to preview and enable in the editor above;
// Dismiss hides a proposal in this browser.
export function TagRuleSuggestionsPanel() {
  const { data, isLoading, isError, error } = useTagRuleSuggestions(true);
  const run = useRunTagRuleSuggestions();
  const accept = useAcceptTagRuleSuggestion();
  const [dismissed, setDismissed] = useState<string[]>(readDismissed);
  const [accepted, setAccepted] = useState<string | null>(null);

  const updateDismissed = useCallback((next: string[]) => {
    setDismissed(next);
    writeDismissed(next);
  }, []);

  const job = data?.job;
  const running = job?.state === "RUNNING";
  const dismissedSet = new Set(dismissed);
  const all = data?.suggestions ?? [];
  const visible = all.filter((s) => !dismissedSet.has(s.prompt));
  const hiddenCount = all.length - visible.length;

  return (
    <section aria-labelledby="tag-rule-suggestions-title" className="space-y-3 border-t border-neutral-800 pt-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <h3 id="tag-rule-suggestions-title" className="text-xs font-semibold uppercase tracking-wider text-neutral-400">
            Suggestions
          </h3>
          <p className="text-xs text-neutral-400" aria-live="polite">
            {suggestionJobStatus(job)}
          </p>
        </div>
        <button
          type="button"
          disabled={running || run.isPending}
          onClick={() => run.mutate()}
          className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          {running || run.isPending ? "Finding suggestions…" : "Find suggestions"}
        </button>
      </div>

      {run.isError && (
        <p role="alert" className="text-xs text-red-400">
          Could not start: {errorText(run.error)}
        </p>
      )}
      {accept.isError && (
        <p role="alert" className="text-xs text-red-400">
          Accept failed: {errorText(accept.error)}
        </p>
      )}
      {accepted && !accept.isError && (
        <p role="status" className="text-xs text-emerald-400">
          Added a disabled rule for “{accepted}”: preview and enable it above.
        </p>
      )}

      {isLoading ? (
        <p className="text-xs text-neutral-400">Loading suggestions…</p>
      ) : isError ? (
        <p className="text-xs text-red-400">Failed to load suggestions: {errorText(error)}</p>
      ) : visible.length === 0 ? (
        job && job.state === "COMPLETED" && <p className="text-xs text-neutral-400">No suggestions to review.</p>
      ) : (
        <ul aria-label="Tag rule suggestions" className="divide-y divide-neutral-800">
          {visible.map((s) => (
            <SuggestionRow
              key={s.prompt}
              suggestion={s}
              pending={accept.isPending}
              onAccept={() => {
                setAccepted(null);
                accept.mutate(s.prompt, { onSuccess: (rule) => setAccepted(rule.tag) });
              }}
              onDismiss={() => updateDismissed([...dismissed, s.prompt])}
            />
          ))}
        </ul>
      )}

      {hiddenCount > 0 && (
        <button
          type="button"
          onClick={() => updateDismissed(dismissed.filter((p) => !all.some((s) => s.prompt === p)))}
          className="text-xs text-neutral-400 underline hover:text-neutral-200"
        >
          Show {hiddenCount} dismissed suggestion{hiddenCount === 1 ? "" : "s"}
        </button>
      )}
    </section>
  );
}

export function TagRulesSettings() {
  const { data, isLoading, isError } = useTagRules();
  // Anyone signed in may list rules; writing and scoring them (the match
  // count is a preview) is an admin's. A non-admin gets the list only, so
  // the page makes no request the server would refuse with a 403.
  const { data: me } = useMe();
  const canEdit = me?.isAdmin === true;
  const createRule = useCreateTagRule();
  const updateRule = useUpdateTagRule();
  const deleteRule = useDeleteTagRule();

  const [createOpen, setCreateOpen] = useState(false);
  const [editingId, setEditingId] = useState<number | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<TagRule | null>(null);

  const rules = data?.rules ?? [];

  return (
    <div className="space-y-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <div className="flex items-center justify-between gap-2">
        <p className="text-sm text-neutral-400">
          Text prompts that tag matching footage automatically, scored by smart search.
          {me && !canEdit && " Only admins can edit rules and see their match counts."}
        </p>
        {canEdit && !createOpen && (
          <button
            type="button"
            onClick={() => {
              createRule.reset();
              setEditingId(null);
              setCreateOpen(true);
            }}
            className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700"
          >
            Add rule
          </button>
        )}
      </div>

      {createOpen && (
        <div className="rounded border border-neutral-800 bg-neutral-950/40 p-3">
          <TagRuleForm
            idPrefix="create-tag-rule"
            submitLabel="Create rule"
            pendingLabel="Creating…"
            isPending={createRule.isPending}
            serverError={createRule.isError ? createRule.error : null}
            onSubmit={(body) => createRule.mutate(body, { onSuccess: () => setCreateOpen(false) })}
            onCancel={() => {
              createRule.reset();
              setCreateOpen(false);
            }}
          />
        </div>
      )}

      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading tag rules…</p>
      ) : isError ? (
        <p className="text-sm text-red-400">Failed to load tag rules.</p>
      ) : rules.length === 0 ? (
        <p className="text-sm text-neutral-400">No tag rules yet.</p>
      ) : (
        <ul className="divide-y divide-neutral-800" aria-label="Tag rules">
          {rules.map((rule) => (
            <li key={rule.id} className="py-3 first:pt-0 last:pb-0">
              {editingId === rule.id ? (
                <TagRuleForm
                  idPrefix={`edit-tag-rule-${rule.id}`}
                  initial={rule}
                  submitLabel="Save rule"
                  pendingLabel="Saving…"
                  isPending={updateRule.isPending}
                  serverError={updateRule.isError ? updateRule.error : null}
                  onSubmit={(body) => updateRule.mutate({ id: rule.id, body }, { onSuccess: () => setEditingId(null) })}
                  onCancel={() => {
                    updateRule.reset();
                    setEditingId(null);
                  }}
                />
              ) : (
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-medium text-neutral-200">{rule.tag}</span>
                      <span className="font-mono text-xs text-neutral-400">≥ {rule.threshold.toFixed(2)}</span>
                      <span
                        className={`rounded border px-1.5 py-0.5 text-xs ${
                          rule.enabled ? "border-emerald-800 text-emerald-400" : "border-neutral-700 text-neutral-400"
                        }`}
                      >
                        {rule.enabled ? "Enabled" : "Disabled"}
                      </span>
                      {canEdit && <TagRuleMatchCount rule={rule} />}
                    </div>
                    <p className="break-words text-xs text-neutral-400">“{rule.prompt}”</p>
                  </div>
                  {canEdit && (
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        aria-label={`Edit rule ${ruleLabel(rule)}`}
                        onClick={() => {
                          updateRule.reset();
                          setCreateOpen(false);
                          setEditingId(rule.id);
                        }}
                        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-200 hover:bg-neutral-700"
                      >
                        Edit
                      </button>
                      <button
                        type="button"
                        aria-label={`Delete rule ${ruleLabel(rule)}`}
                        onClick={() => {
                          deleteRule.reset();
                          setDeleteTarget(rule);
                        }}
                        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-red-400 hover:bg-neutral-700"
                      >
                        Delete
                      </button>
                    </div>
                  )}
                </div>
              )}
            </li>
          ))}
        </ul>
      )}

      {canEdit && <TagRuleSuggestionsPanel />}

      {deleteTarget && (
        <ConfirmDialog
          titleId="delete-tag-rule-title"
          title="Delete Tag Rule"
          body={
            <p>
              Delete the rule for <strong className="text-neutral-200">{deleteTarget.tag}</strong>? Assets it tagged
              lose the tag unless another enabled rule for it still matches.
            </p>
          }
          confirmLabel="Delete"
          pendingLabel="Deleting…"
          isPending={deleteRule.isPending}
          error={deleteRule.isError ? deleteRule.error : undefined}
          errorLabel="Delete failed"
          onConfirm={() => deleteRule.mutate(deleteTarget.id, { onSuccess: () => setDeleteTarget(null) })}
          onCancel={() => {
            deleteRule.reset();
            setDeleteTarget(null);
          }}
        />
      )}
    </div>
  );
}
