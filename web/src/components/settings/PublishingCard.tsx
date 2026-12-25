import { useState, type ReactNode } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useLocation, useNavigate } from "react-router";
import { api, ApiError } from "../../api/client";
import type { PublishPreview, PublishPreviewSet, PublishStatus } from "../../api/types";
import { useSettings } from "../../hooks/queries";
import { usePublishStatus } from "../../hooks/queries/publish";
import { useMe } from "../../hooks/queries/users";
import { errorMessage } from "../../lib/errorMessage";
import ConfirmDialog from "../ConfirmDialog";
import PublishConfirmDialog from "../PublishConfirmDialog";

const BUTTON =
  "rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50";
const PRIMARY = "rounded bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500";
const LINK = "text-indigo-300 underline";

function useRefreshPublishing() {
  const queryClient = useQueryClient();
  return () => {
    for (const key of ["publish-status", "settings", "assets", "asset-publish", "collections", "collection-count"]) {
      void queryClient.invalidateQueries({ queryKey: [key] });
    }
  };
}

function PreviewCount({ count, label, to }: { count: number; label: string; to: string }) {
  return (
    <li>
      <span className="font-semibold text-neutral-100">{count.toLocaleString()}</span> {label}
      {count > 0 && (
        <>
          {" · "}
          <Link to={to} className={LINK}>
            Show these files
          </Link>
        </>
      )}
    </li>
  );
}

// Before activation: a dry run, then a confirmation with that run's token.
function Activation() {
  const settings = useSettings();
  const refresh = useRefreshPublishing();
  const autoExport = settings.data?.fields.find((f) => f.key === "immich.autoExport")?.value === true;
  // The rule choice lives in the history state: a preview list links back with
  // it, and the browser's Back button returns to the entry that holds it.
  const location = useLocation();
  const navigate = useNavigate();
  const backFrom = location.state as { photosRule?: boolean } | null;
  const [wantsRule, setWantsRule] = useState(backFrom?.photosRule ?? true);
  const photosRule = autoExport && wantsRule;
  const [confirming, setConfirming] = useState(false);
  const [changed, setChanged] = useState(false);

  const preview = useMutation({
    mutationFn: (rule: boolean) => api.previewPublish({ activate: { photosRule: rule } }),
    // A 409 here means publishing is already on: the status says so.
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) refresh();
    },
  });
  const activate = useMutation({
    mutationFn: (data: PublishPreview) => api.activatePublishing({ photosRule, token: data.token }),
    onSuccess: refresh,
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) {
        setConfirming(false);
        setChanged(true);
        refresh();
        preview.mutate(photosRule);
      }
    },
  });
  const data = preview.data;
  // The server rebuilds the same set from the rule choice and checks the token.
  const previewListPath = (set: PublishPreviewSet, token: string) =>
    `/publish-preview?${new URLSearchParams({ set, token, ...(photosRule && { photosRule: "true" }) })}`;

  return (
    <>
      <p className="mb-3 text-sm text-neutral-200">
        Publishing replaces the automatic export: Immich shows only what a person or a collection with “Publish to
        Immich” selects, and rejected files are hidden. Nothing changes until you turn it on, and it cannot be turned
        off here.
      </p>
      {autoExport && (
        <div className="mb-3 text-xs">
          <label className="flex items-center gap-2 text-neutral-200">
            <input
              type="checkbox"
              checked={wantsRule}
              disabled={preview.isPending || activate.isPending}
              onChange={(e) => {
                setWantsRule(e.target.checked);
                void navigate(location, {
                  replace: true,
                  preventScrollReset: true,
                  state: { photosRule: e.target.checked },
                });
                setChanged(false);
                preview.reset();
                activate.reset();
              }}
            />
            Add the rule “Photos to Immich”, so new photos keep appearing
          </label>
          <p className="mt-1 text-neutral-500">New videos no longer appear by themselves.</p>
        </div>
      )}
      <button
        type="button"
        className={BUTTON}
        disabled={!settings.data || preview.isPending || activate.isPending}
        onClick={() => {
          setChanged(false);
          activate.reset();
          preview.mutate(photosRule);
        }}
      >
        Preview
      </button>
      {settings.isError && (
        <p role="alert" className="mt-3 text-sm text-red-400">
          Could not load the settings: {errorMessage(settings.error)}
        </p>
      )}
      <div aria-live="polite" className="text-sm text-neutral-300">
        {changed && <p className="mt-3 text-amber-300">The library changed since the preview. Check the new numbers.</p>}
        {preview.isPending && <p className="mt-3">Checking what would change…</p>}
        {preview.isError && (
          <p className="mt-3 text-red-400">Could not preview: {errorMessage(preview.error)}</p>
        )}
        {data && (
          <ul className="mt-3 space-y-1">
            <PreviewCount count={data.toPublish} label="would be published" to={previewListPath("published", data.token)} />
            <PreviewCount count={data.toUnpublish} label="would be removed" to={previewListPath("removed", data.token)} />
            <PreviewCount
              count={data.activation?.rejected ?? 0}
              label="would be hidden because they are rejected"
              to={previewListPath("rejected", data.token)}
            />
          </ul>
        )}
      </div>
      {data && (
        <button type="button" className={`${PRIMARY} mt-3`} onClick={() => setConfirming(true)}>
          Turn on publishing
        </button>
      )}
      {confirming && data && (
        <ConfirmDialog
          title="Turn on publishing?"
          body={`Files appearing in Immich: ${data.toPublish.toLocaleString()}. Files removed: ${data.toUnpublish.toLocaleString()}. Publishing cannot be turned off here.`}
          confirmLabel="Turn on"
          pendingLabel="Turning on…"
          isPending={activate.isPending}
          error={activate.error}
          errorLabel="Could not turn publishing on"
          onConfirm={() => activate.mutate(data)}
          onCancel={() => {
            setConfirming(false);
            activate.reset();
          }}
        />
      )}
    </>
  );
}

function Count({ label, value, children }: { label: string; value: number; children?: ReactNode }) {
  return (
    <div>
      <dt className="text-xs text-neutral-500">{label}</dt>
      <dd className="text-neutral-100">
        {value.toLocaleString()}
        {value > 0 && children}
      </dd>
    </div>
  );
}

function Active({ status }: { status: PublishStatus }) {
  const refresh = useRefreshPublishing();
  const [applying, setApplying] = useState(false);
  const { counts, problems } = status;
  const problemTotal = counts.conflict + counts.failed;

  return (
    <>
      <p className="mb-3 text-sm text-neutral-200">Publishing is on.</p>
      <dl className="mb-3 grid grid-cols-2 gap-2 text-sm sm:grid-cols-4">
        <Count label="Published" value={counts.published}>
          {" · "}
          <Link to="/assets?published=yes" className={LINK}>
            Show published
          </Link>
        </Count>
        <Count label="Waiting" value={status.pendingWork} />
        <Count label="Removed" value={counts.removed} />
        <Count label="Conflicts" value={counts.conflict}>
          {" · "}
          <Link to="/assets?published=conflict" className={LINK}>
            Show conflicts
          </Link>
        </Count>
        <Count label="Errors" value={counts.failed} />
      </dl>
      {problems.length > 0 && (
        <div className="mb-3 text-sm">
          <h4 className="mb-1 text-xs font-semibold text-neutral-400">Conflicts and errors</h4>
          <ul className="space-y-1">
            {problems.map((p) => (
              <li key={`${p.nodeId}:${p.path}`} className="break-all text-neutral-300">
                <Link to={`/assets/${p.nodeId}`} className={LINK}>
                  {p.path}
                </Link>
                {p.error && <span className="text-neutral-500">: {p.error}</span>}
              </li>
            ))}
          </ul>
          {problemTotal > problems.length && (
            <p className="mt-1 text-xs text-neutral-500">
              Showing the newest {problems.length} of {problemTotal.toLocaleString()}.
            </p>
          )}
        </div>
      )}
      <button type="button" className={BUTTON} onClick={() => setApplying(true)}>
        Apply rules to existing exports
      </button>
      {applying && (
        <PublishConfirmDialog
          title="Apply rules to existing exports?"
          change={{ applyRules: true }}
          confirmLabel="Apply rules"
          onApply={async (token) => {
            await api.applyPublishRules({ token });
            refresh();
          }}
          onClose={() => setApplying(false)}
        >
          <p>
            Exports kept from before publishing was turned on then follow the collections and manual choices like every
            other file.
          </p>
        </PublishConfirmDialog>
      )}
    </>
  );
}

// PublishingCard turns publishing on and then shows how it is doing
// (docs/curation.md 9). Its routes are admin-only, so it renders nothing for
// anyone else.
export function PublishingCard() {
  const isAdmin = Boolean(useMe().data?.isAdmin);
  const status = usePublishStatus({ enabled: isAdmin });
  if (!isAdmin) return null;

  return (
    <section
      data-testid="publishing-card"
      aria-labelledby="publishing-heading"
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
    >
      <h3 id="publishing-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Publishing
      </h3>
      {status.isPending && (
        <p data-testid="publishing-loading" className="text-sm text-neutral-500">
          Loading status…
        </p>
      )}
      {status.isError && (
        <p role="alert" className="text-sm text-red-400">
          Could not load the publish status: {errorMessage(status.error)}
        </p>
      )}
      {status.data && (status.data.enabled ? <Active status={status.data} /> : <Activation />)}
    </section>
  );
}
