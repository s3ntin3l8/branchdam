import type { PhoneHealth, UnreportedPairing } from "../../api/types";
import { formatBytes } from "../../lib/formatBytes";
import { formatRelativeTime } from "./format";

// What a phone's queued uploads are waiting for, derived from its last
// report: Wi-Fi unless it is on Wi-Fi, and the charger when the battery is low
// and it is not charging. Empty when nothing is queued or nothing is missing.
const LOW_BATTERY_PERCENT = 20;

function phoneWaitingFor(t: NonNullable<PhoneHealth["telemetry"]>): string[] {
  if (t.pendingQueueCount <= 0) return [];
  const waits: string[] = [];
  if (t.networkType !== "wifi") waits.push("Wi-Fi");
  if (!t.isCharging && t.batteryLevel < LOW_BATTERY_PERCENT) waits.push("charger");
  return waits;
}

export function PhoneHealthCard({ phone }: { phone: PhoneHealth }) {
  const t = phone.telemetry;
  const waits = t ? phoneWaitingFor(t) : [];
  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-5 shadow-sm space-y-3" data-testid="phone-card">
      <div className="flex items-start justify-between gap-2">
        <div>
          <h3 className="text-base font-semibold text-neutral-100">{phone.label}</h3>
          <p className="mt-0.5 text-xs font-mono text-neutral-400 break-all">{phone.agentId}</p>
        </div>
        <div className="flex flex-wrap gap-1.5 justify-end">
          {!t && (
            <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
              NOT REPORTED
            </span>
          )}
          {phone.isStale && (
            <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
              STALE
            </span>
          )}
        </div>
      </div>

      <dl className="grid grid-cols-2 gap-2 text-xs">
        <div>
          <dt className="text-neutral-400">Last seen</dt>
          <dd className="font-semibold text-neutral-200">{formatRelativeTime(phone.lastSeenUnix)}</dd>
        </div>
        <div>
          <dt className="text-neutral-400">Last upload</dt>
          <dd className="font-semibold text-neutral-200">
            {formatRelativeTime(phone.lastUploadUnix)}
            <span className="font-normal text-neutral-400">
              {" "}
              · {phone.uploadCount} upload{phone.uploadCount === 1 ? "" : "s"}
            </span>
          </dd>
        </div>
        {t && (
          <>
            <div>
              <dt className="text-neutral-400">Queue</dt>
              <dd className="font-semibold text-neutral-200">
                {t.pendingQueueCount} pending
                <span className={t.failedQueueCount > 0 ? "text-red-400" : "text-neutral-400"}>
                  {" "}
                  · {t.failedQueueCount} failed
                </span>
              </dd>
            </div>
            <div>
              <dt className="text-neutral-400">Space</dt>
              <dd className="font-semibold text-neutral-200">
                {formatBytes(t.freeBytes)} free
                <span className="font-normal text-neutral-400"> of {formatBytes(t.totalBytes)}</span>
              </dd>
            </div>
          </>
        )}
      </dl>

      {t && (
        <>
          <div className="rounded bg-neutral-950/40 p-3 border border-neutral-800 text-xs space-y-1.5 text-neutral-300">
            <div>
              <span className="font-semibold text-neutral-200">{formatBytes(t.backedUpBytes)}</span> in{" "}
              {t.backedUpCount} item{t.backedUpCount === 1 ? "" : "s"} backed up,{" "}
              <span className="font-semibold text-emerald-400">{formatBytes(t.safeToFreeBytes)}</span> in{" "}
              {t.safeToFreeCount} item{t.safeToFreeCount === 1 ? "" : "s"} safe to free
            </div>
            <div className="text-neutral-400">
              Battery {t.batteryLevel}%{t.isCharging ? " (charging)" : ""} ·{" "}
              {t.networkType === "wifi" ? "Wi-Fi" : t.networkType === "cellular" ? "Cellular" : "Offline"}
            </div>
            {waits.length > 0 && (
              <div className="text-amber-300" data-testid="phone-waiting">
                Waiting for {waits.join(" / ")}
              </div>
            )}
          </div>
          <div className="text-right text-[11px] text-neutral-500">
            Last reported {formatRelativeTime(t.reportedAtUnix)}
          </div>
        </>
      )}
    </div>
  );
}

export function UnreportedPairingCard({ pairing }: { pairing: UnreportedPairing }) {
  const displayName = pairing.label || pairing.agentId;
  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-5 shadow-sm space-y-3" data-testid="unreported-card">
      <div className="flex items-start justify-between gap-2">
        <div>
          <h3 className="text-base font-semibold text-neutral-100">{displayName}</h3>
          {pairing.label && (
            <p className="mt-0.5 text-xs font-mono text-neutral-400 break-all">{pairing.agentId}</p>
          )}
        </div>
        <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
          NOT REPORTED
        </span>
      </div>
      <dl className="grid grid-cols-3 gap-2 text-xs">
        <div>
          <dt className="text-neutral-400">Paired</dt>
          <dd className="font-semibold text-neutral-200">{formatRelativeTime(pairing.pairedAtUnix)}</dd>
        </div>
        <div>
          <dt className="text-neutral-400">Last seen</dt>
          <dd className="font-semibold text-neutral-200">{formatRelativeTime(pairing.lastSeenUnix)}</dd>
        </div>
        <div>
          <dt className="text-neutral-400">Last upload</dt>
          <dd className="font-semibold text-neutral-200">
            {formatRelativeTime(pairing.lastUploadUnix)}
            <span className="font-normal text-neutral-400">
              {" "}
              · {pairing.uploadCount} upload{pairing.uploadCount === 1 ? "" : "s"}
            </span>
          </dd>
        </div>
      </dl>
    </div>
  );
}
