import { DirtyFormContext, useDirtyFormProvider, useDirtyGuard } from "../hooks/useDirtyFormGuard";
import { useStorageHealth } from "../hooks/queries";
import { RestartToApplyButton } from "../components/RestartServerButton";
import Dialog from "../components/Dialog";
import { LocationGaugeCard } from "./storageHealth/LocationDetails";
import { AgentScratchGaugeCard } from "./storageHealth/AgentScratchGaugeCard";
import { PhoneHealthCard, UnreportedPairingCard } from "./storageHealth/PhoneHealthCard";

export default function StorageHealthPage() {
  const dirtyContextValue = useDirtyFormProvider();
  const blocker = useDirtyGuard(dirtyContextValue.dirtyCount);
  const { data: health, isLoading, isError } = useStorageHealth();

  if (isLoading) {
    return <div className="p-6 text-neutral-400">Loading storage health metrics…</div>;
  }

  if (isError || !health) {
    return <div className="p-6 text-red-400">Failed to load storage health metrics.</div>;
  }

  const { locations, queues, agents = [], phones = [], unreported = [] } = health;
  // Store.PendingRestart() (SettingsPage's banner) never covers
  // storage-location overrides -- they live outside the settings Field
  // registry by design (see AGENTS.md's storageLocation.<rootPath>.*
  // invariant) -- so this page needs its own restart affordance rather than
  // relying on that banner to ever appear for a location-only edit.
  const hasPendingLocationOverride = locations.some((loc) => loc.pendingRestart);

  return (
    <DirtyFormContext.Provider value={dirtyContextValue}>
      <div className="p-6 space-y-8">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">Storage Health</h1>
          <p className="mt-1 text-sm text-neutral-400">
            Real-time storage capacity across Tiers 1–3, connected workstation scratch disks, and background processing queue depths.
          </p>
        </div>
        {hasPendingLocationOverride && <RestartToApplyButton />}
      </div>

      <section className="space-y-4">
        <h2 className="text-lg font-semibold text-neutral-200">Storage Tier Capacity</h2>
        {locations.length === 0 ? (
          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-6 text-center text-neutral-400">
            No storage locations registered.
          </div>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {locations.map((loc) => (
              <LocationGaugeCard key={loc.id} loc={loc} />
            ))}
          </div>
        )}
      </section>

      {/* Workstation Scratch Storage (Tier 1) Section */}
      <section className="space-y-4">
        <div className="flex items-center justify-between">
          <div>
            <h2 className="text-lg font-semibold text-neutral-200">Workstation Scratch Storage (Tier 1)</h2>
            <p className="text-xs text-neutral-400">
              Workstation-local scratch NVMe capacity, render caches, proxies, and automated prune run statistics.
            </p>
          </div>
          {agents.length > 0 && (
            <span className="text-xs font-mono text-neutral-400">
              {agents.length} workstation{agents.length === 1 ? "" : "s"} reporting
            </span>
          )}
        </div>
        {agents.length === 0 ? (
          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-6 text-center text-neutral-400">
            No workstation agents reporting scratch telemetry yet.
          </div>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {agents.map((agent) => (
              <AgentScratchGaugeCard key={agent.agentId} agent={agent} />
            ))}
          </div>
        )}
      </section>

      {phones.length > 0 && (
        <section className="space-y-4" aria-labelledby="phones-heading">
          <div className="flex items-center justify-between">
            <div>
              <h2 id="phones-heading" className="text-lg font-semibold text-neutral-200">
                Phones
              </h2>
              <p className="text-xs text-neutral-400">
                Paired phones: when they last connected and uploaded, their upload queue, free space and what is safe to free.
              </p>
            </div>
            <span className="text-xs font-mono text-neutral-400">
              {phones.length} phone{phones.length === 1 ? "" : "s"} paired
            </span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {phones.map((phone) => (
              <PhoneHealthCard key={phone.agentId} phone={phone} />
            ))}
          </div>
        </section>
      )}

      {unreported.length > 0 && (
        <section className="space-y-4" aria-labelledby="unreported-heading">
          <div className="flex items-center justify-between">
            <div>
              <h2 id="unreported-heading" className="text-lg font-semibold text-neutral-200">
                Paired, not reported yet
              </h2>
              <p className="text-xs text-neutral-400">
                Each device appears under workstations or phones once it sends its first status report.
              </p>
            </div>
            <span className="text-xs font-mono text-neutral-400">
              {unreported.length} device{unreported.length === 1 ? "" : "s"}
            </span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {unreported.map((pairing) => (
              <UnreportedPairingCard key={pairing.agentId} pairing={pairing} />
            ))}
          </div>
        </section>
      )}

      <section className="space-y-4">
        <div>
          <h2 className="text-lg font-semibold text-neutral-200">Queue & Worker Pool Status</h2>
          <p className="text-xs text-neutral-400">
            Ingest runs as two stages: hashing (file I/O) hands each file to probing (exiftool, ffprobe,
            perceptual hashes) over a bounded queue, so a slow hash cannot stall a quick probe and vice versa.
          </p>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash In-Flight
            </span>
            <span className="mt-2 text-2xl font-bold text-indigo-400 block">
              {queues.hash.inFlight}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Hash-stage jobs in flight</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash Queue
            </span>
            <span className="mt-2 text-2xl font-bold text-amber-400 block">
              {queues.hash.queued} / {queues.hash.capacity || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Pending hash queue depth</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash Workers
            </span>
            <span className="mt-2 text-2xl font-bold text-emerald-400 block">
              {queues.hash.workers || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Configured hash pool size</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Probe In-Flight
            </span>
            <span className="mt-2 text-2xl font-bold text-sky-400 block">
              {queues.probe.inFlight}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Probe-stage jobs in flight</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Probe Queue
            </span>
            <span className="mt-2 text-2xl font-bold text-amber-400 block">
              {queues.probe.queued} / {queues.probe.capacity || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Pending probe queue depth</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Probe Workers
            </span>
            <span className="mt-2 text-2xl font-bold text-emerald-400 block">
              {queues.probe.workers || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Configured probe pool size</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Running Scan Jobs
            </span>
            <span className="mt-2 text-2xl font-bold text-blue-400 block">
              {queues.runningScanJobs}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Active pipeline scans</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash Backfill Backlog
            </span>
            <span className="mt-2 text-2xl font-bold text-amber-400 block">
              {queues.hashBackfillBacklog ?? 0}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">
              Files still missing a full hash (paused during scans)
            </span>
          </div>
        </div>
      </section>
    </div>
    {blocker.state === "blocked" && (
      <Dialog
        title="Unsaved Changes"
        onClose={() => blocker.reset()}
        overlayClassName="z-50 bg-black/60"
        panelClassName="w-full max-w-sm rounded-lg border border-neutral-800 bg-neutral-900 p-6 shadow-xl"
        titleClassName="text-lg font-semibold text-neutral-100 mb-2"
      >
        <p className="text-sm text-neutral-400 mb-4">
          You have unsaved changes. Leave without saving?
        </p>
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={() => blocker.reset()}
            className="rounded bg-neutral-800 px-4 py-2 text-sm text-neutral-300 hover:bg-neutral-700"
          >
            Stay
          </button>
          <button
            type="button"
            onClick={() => blocker.proceed()}
            className="rounded bg-red-700 px-4 py-2 text-sm text-white hover:bg-red-600"
          >
            Leave
          </button>
        </div>
      </Dialog>
    )}
    </DirtyFormContext.Provider>
  );
}
