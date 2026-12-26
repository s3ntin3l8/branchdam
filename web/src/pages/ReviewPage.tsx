import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import type { RetireAction, RetireActionsResponse, RetireCandidate, RetireTrigger } from "../api/types";
import ConfirmDialog from "../components/ConfirmDialog";
import PeekProvider from "../components/PeekProvider";
import ReviewGrid from "../components/ReviewGrid";
import {
  useMe,
  usePairings,
  usePublishStatus,
  useRetireActions,
  useRetireCandidates,
  useRetireTrashPreview,
} from "../hooks/queries";
import { errorMessage } from "../lib/errorMessage";
import { formatBytes } from "../lib/formatBytes";

// The server takes this many ids in one action.
const MAX_ACTION_IDS = 500;

const ACTION_LABELS: Record<RetireAction, string> = {
  keep: "Keep",
  unpublish: "Remove from Immich",
  trash: "Move to trash",
};

interface Tab {
  trigger: RetireTrigger;
  slug: string;
  label: string;
  actions: RetireAction[];
  intro: string;
  empty: string;
}

const TABS: Tab[] = [
  {
    trigger: "REJECTED",
    slug: "rejected",
    label: "Rejected",
    actions: ["keep", "trash"],
    intro: "Bad shots. They are hidden from Immich already.",
    empty: "No rejected file is waiting.",
  },
  {
    trigger: "USED_IN_FINAL",
    slug: "used",
    label: "Used in a film",
    actions: ["keep", "unpublish"],
    intro: "Footage a finished film uses. The archive keeps these clips; they can only be removed from Immich.",
    empty: "No used clip is waiting.",
  },
  {
    trigger: "DEVICE_DELETE",
    slug: "deleted",
    label: "Deleted on a device",
    actions: ["keep", "unpublish", "trash"],
    intro: "Files someone removed on a phone. They are hidden from Immich for now.",
    empty: "No device delete is waiting.",
  },
];

const BUTTON =
  "rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-300 hover:bg-neutral-700 disabled:opacity-50";

const plural = (n: number, one: string) => `${n.toLocaleString()} ${n === 1 ? one : `${one}s`}`;

interface Outcome {
  action: RetireAction;
  response: RetireActionsResponse;
  // Candidate id to file name, as the items leave the list.
  names: Map<number, string>;
}

function Results({ outcome }: { outcome: Outcome }) {
  const { action, response, names } = outcome;
  return (
    <section aria-label="Results" className="rounded-lg border border-neutral-800 bg-neutral-900 p-3">
      <p role="status" className="text-sm text-neutral-100">
        {ACTION_LABELS[action]}: {response.succeeded} done, {response.failed} failed
      </p>
      <ul className="mt-2 max-h-48 space-y-1 overflow-y-auto text-xs" tabIndex={0}>
        {response.results.map((r) => (
          <li key={r.id} className={r.ok ? "text-neutral-400" : "text-red-400"}>
            {names.get(r.id) ?? r.id}: {r.ok ? "done" : `failed: ${r.error}`}
            {r.note && ` (${r.note})`}
          </li>
        ))}
      </ul>
    </section>
  );
}

function TrashDialog({
  items,
  onCancel,
  onDone,
}: {
  items: RetireCandidate[];
  onCancel: () => void;
  onDone: (response: RetireActionsResponse, names: Map<number, string>) => void;
}) {
  // The ids are those previewed: a refresh behind the dialog changes nothing.
  const [{ ids, names }] = useState(() => ({
    ids: items.map((c) => c.id),
    names: new Map(items.map((c) => [c.id, c.fileName])),
  }));
  const preview = useRetireTrashPreview(ids);
  const run = useRetireActions();

  const data = preview.data;
  const trash = data?.trash;
  const readOnly = data?.results.filter((r) => r.ok && r.note?.includes("read-only")).length ?? 0;
  const held = data?.results.filter((r) => r.ok && r.note?.includes("only verified copy")).length ?? 0;
  const refused = data?.results.filter((r) => !r.ok) ?? [];

  return (
    <ConfirmDialog
      title="Move to trash?"
      confirmLabel="Move to trash"
      pendingLabel="Moving…"
      isPending={run.isPending}
      error={run.error ?? preview.error}
      confirmDisabled={!data || data.succeeded === 0}
      onCancel={onCancel}
      onConfirm={() => run.mutate({ ids, action: "trash" }, { onSuccess: (r) => onDone(r, names) })}
      body={
        !data ? (
          !preview.error && <p>Checking what would be moved…</p>
        ) : (
          <div className="space-y-2">
            <p>
              {plural(data.succeeded, "selected file")} can be moved to the trash.
              {trash &&
                ` ${plural(trash.files, "file")} (${formatBytes(trash.bytes)}), companions included, ${
                  trash.files === 1 ? "moves" : "move"
                } into the trash folder.`}
            </p>
            {trash && trash.files > 0 && (
              <p>
                {trash.deleteAfter
                  ? `They will be deleted on ${new Date(trash.deleteAfter * 1000).toLocaleDateString()}. Until then they can be restored from the trash.`
                  : "The automatic purge is off, so no deletion date is set."}
              </p>
            )}
            {readOnly > 0 && (
              <p className="text-amber-300">
                {plural(readOnly, "file")} on a read-only location: the bytes stay on disk and no space is freed.
              </p>
            )}
            {held > 0 && (
              <p className="text-amber-300">
                {plural(held, "file")} holding the only verified copy of a pruned file will not be deleted.
              </p>
            )}
            {refused.length > 0 && (
              <ul className="space-y-1 text-red-400">
                {refused.map((r) => (
                  <li key={r.id}>
                    {names.get(r.id) ?? r.id} will not be moved: {r.error}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )
      }
    />
  );
}

// What a tab holds. The page owns it, so switching tabs while an action runs loses nothing.
interface TabState {
  picked: Set<number>;
  outcome?: Outcome;
  error?: unknown;
}

const EMPTY: TabState = { picked: new Set() };

interface TabPanelProps {
  tab: Tab;
  items: RetireCandidate[];
  state: TabState;
  busy: boolean;
  onChange: (next: Partial<TabState>) => void;
  onRun: (action: RetireAction, ids: number[]) => void;
  onTrashed: (response: RetireActionsResponse, names: Map<number, string>) => void;
  deviceName: (id: string) => string;
}

function TabPanel({ tab, items, state, busy, onChange, onRun, onTrashed, deviceName }: TabPanelProps) {
  const [confirming, setConfirming] = useState<RetireCandidate[] | null>(null);
  const { outcome } = state;
  const setPicked = (picked: Set<number>) => onChange({ picked });

  // An item that left the list is no longer selected.
  const chosen = items.filter((c) => state.picked.has(c.id));
  const selected = new Set(chosen.map((c) => c.id));
  const trashable = chosen.filter((c) => !c.usedInFinal);
  const excluded = chosen.length - trashable.length;
  const tooMany = chosen.length > MAX_ACTION_IDS;
  const errors = new Map(
    outcome?.response.results.filter((r) => !r.ok).map((r) => [r.id, r.error ?? "the action failed"]),
  );

  const click = (a: RetireAction) => {
    if (a === "trash") setConfirming(trashable);
    else onRun(a, chosen.map((c) => c.id));
  };

  return (
    <div className="space-y-3">
      <p className="text-sm text-neutral-400">{tab.intro}</p>
      {outcome && <Results outcome={outcome} />}
      {state.error !== undefined && (
        <p role="alert" className="text-sm text-red-400">
          {errorMessage(state.error)}
        </p>
      )}
      {items.length === 0 ? (
        <p className="text-sm text-neutral-400">{tab.empty}</p>
      ) : (
        <>
          <div role="group" aria-label="Actions" className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              className={BUTTON}
              onClick={() => setPicked(selected.size === items.length ? new Set() : new Set(items.map((c) => c.id)))}
            >
              {selected.size === items.length ? "Clear selection" : "Select all"}
            </button>
            <span className="text-xs text-neutral-400" aria-live="polite">
              {selected.size} selected
            </span>
            {tab.actions.map((a) => (
              <button
                key={a}
                type="button"
                className={BUTTON}
                disabled={busy || tooMany || (a === "trash" ? trashable.length === 0 : chosen.length === 0)}
                onClick={() => click(a)}
              >
                {ACTION_LABELS[a]}
              </button>
            ))}
          </div>
          {tooMany && <p className="text-xs text-amber-300">Select at most {MAX_ACTION_IDS} files for one action.</p>}
          {tab.actions.includes("trash") && excluded > 0 && (
            <p className="text-xs text-amber-300">
              {plural(excluded, "selected file")} used in a film will not be moved to trash.
            </p>
          )}
          <ReviewGrid
            items={items}
            selected={selected}
            onSelectedChange={setPicked}
            errors={errors}
            deviceName={deviceName}
          />
        </>
      )}
      {confirming && (
        <TrashDialog
          items={confirming}
          onCancel={() => setConfirming(null)}
          onDone={(r, names) => {
            setConfirming(null);
            onTrashed(r, names);
          }}
        />
      )}
    </div>
  );
}

export default function ReviewPage() {
  const { data: me, isLoading: isMeLoading } = useMe();
  const isAdmin = me?.isAdmin === true;
  const { data: status } = usePublishStatus({ enabled: isAdmin });
  const { data: items, isLoading, error } = useRetireCandidates({ enabled: isAdmin });
  const { data: pairings } = usePairings({ enabled: isAdmin });
  const [params, setParams] = useSearchParams();
  const tab = TABS.find((t) => t.slug === params.get("tab")) ?? TABS[0];
  const action = useRetireActions();
  const [states, setStates] = useState<Partial<Record<RetireTrigger, TabState>>>({});

  if (isMeLoading) return <div className="p-6 text-neutral-400">Loading review list…</div>;
  if (!isAdmin) {
    return <div className="p-6 text-neutral-400">The review list is managed by an administrator.</div>;
  }

  const deviceName = (agentId: string) =>
    pairings?.pairings.find((p) => p.agentId === agentId)?.friendlyLabel ?? agentId;

  const change = (trigger: RetireTrigger, next: Partial<TabState>) =>
    setStates((prev) => ({ ...prev, [trigger]: { ...(prev[trigger] ?? EMPTY), ...next } }));
  const finish = (trigger: RetireTrigger, ran: RetireAction, response: RetireActionsResponse, names: Map<number, string>) =>
    change(trigger, {
      outcome: { action: ran, response, names },
      // Failed files stay selected, to try again.
      picked: new Set(response.results.filter((r) => !r.ok).map((r) => r.id)),
      error: undefined,
    });
  const run = (trigger: RetireTrigger, ran: RetireAction, ids: number[]) => {
    const names = new Map(items?.map((c) => [c.id, c.fileName]));
    change(trigger, { error: undefined });
    action.mutate(
      { ids, action: ran },
      {
        onSuccess: (r) => finish(trigger, ran, r, names),
        onError: (e) => change(trigger, { error: e }),
      },
    );
  };

  return (
    <div className="w-full min-w-0 space-y-4 p-6">
      <div>
        <h1 className="text-xl font-semibold text-neutral-100">Review</h1>
        <p className="mt-1 text-sm text-neutral-400">Files that could leave Immich or the archive. Nothing here is deleted directly.</p>
      </div>
      {error && (
        <p role="alert" className="text-sm text-red-400">
          Failed to load the review list: {errorMessage(error)}
        </p>
      )}
      {status && !status.enabled ? (
        <div className="max-w-2xl rounded-lg border border-neutral-800 bg-neutral-900 p-4 text-sm text-neutral-300">
          <h2 className="font-semibold text-neutral-100">Publishing is off</h2>
          <p className="mt-2">Files are listed for review only while publishing is on.</p>
          <p className="mt-2">
            <Link to="/settings/connections" className="text-indigo-400 underline">
              Go to the publishing setting
            </Link>
          </p>
        </div>
      ) : (
        <>
          {isLoading && <p className="text-sm text-neutral-400">Loading review list…</p>}
          {items && (
            <>
              <div className="flex flex-wrap gap-2" role="group" aria-label="Reason">
                {TABS.map((t) => (
                  <button
                    key={t.trigger}
                    type="button"
                    aria-pressed={t === tab}
                    onClick={() => setParams(t === TABS[0] ? {} : { tab: t.slug }, { replace: true })}
                    className={`rounded px-3 py-1.5 text-sm font-medium ${
                      t === tab ? "bg-neutral-800 text-neutral-100" : "text-neutral-400 hover:bg-neutral-900"
                    }`}
                  >
                    {t.label} ({items.filter((c) => c.trigger === t.trigger).length})
                  </button>
                ))}
              </div>
              <PeekProvider>
                <TabPanel
                  key={tab.trigger}
                  tab={tab}
                  items={items.filter((c) => c.trigger === tab.trigger)}
                  state={states[tab.trigger] ?? EMPTY}
                  busy={action.isPending}
                  onChange={(next) => change(tab.trigger, next)}
                  onRun={(a, ids) => run(tab.trigger, a, ids)}
                  onTrashed={(r, names) => finish(tab.trigger, "trash", r, names)}
                  deviceName={deviceName}
                />
              </PeekProvider>
            </>
          )}
        </>
      )}
    </div>
  );
}
