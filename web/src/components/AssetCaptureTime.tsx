import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api } from "../api/client";
import type { Asset, AssetDetail, CaptureTimeResult } from "../api/types";
import { useMe, useResetCaptureTime, useSetCaptureClockOffset, useSetCaptureTime } from "../hooks/queries";
import {
  browserTimeZone, captureTimeTitle, formatCaptureTime, hasCaptureOffset, isValidTimeZone,
  wallTimeInZone, wallTimeToRfc3339,
} from "../lib/captureTime";
import { captureTimeLabels } from "../lib/captureTimeLabels";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { isPreviewableVideo } from "../lib/videoMetadata";
import NodePickerModal from "./NodePickerModal";
import { errorMessage } from "../lib/errorMessage";

const inputClass = "rounded border border-neutral-700 bg-neutral-950 px-2 py-1.5 text-sm text-neutral-100";
const buttonClass = "rounded border border-neutral-700 px-2.5 py-1.5 text-sm text-neutral-200 hover:bg-neutral-800 disabled:opacity-50";

const captureZoneLabels = new Map([
  ["gps", "from GPS"],
  ["camera", "from camera setting"],
  ["neighbours", "from nearby geotagged files"],
  ["default", "default time zone"],
]);

const captureTimeFormat: Intl.DateTimeFormatOptions = { dateStyle: "medium", timeStyle: "medium" };

function CaptureTime({ epoch, offsetMin }: { epoch: number; offsetMin?: number }) {
  const date = new Date(epoch * 1000);
  return (
    <>
      <time dateTime={date.toISOString()} title={captureTimeTitle(offsetMin)}>
        {formatCaptureTime(epoch, offsetMin, captureTimeFormat)}
      </time>
      {hasCaptureOffset(offsetMin) && -date.getTimezoneOffset() !== offsetMin && (
        <span className="mt-1 block text-neutral-400">
          Your time: <time dateTime={date.toISOString()}>{formatCaptureTime(epoch, undefined, captureTimeFormat)}</time>
        </span>
      )}
    </>
  );
}

// MOVE_NOTE_MS is how long the result of a save stays on screen.
const MOVE_NOTE_MS = 8000;

// movedTo shortens the new absolute path to its last folders, enough to read
// the year and month the file now sits in.
function movedTo(filePath: string): string {
  const folders = filePath.split("/").slice(0, -1).filter(Boolean);
  return `${folders.length > 3 ? "…/" : "/"}${folders.slice(-3).join("/")}`;
}

function saveNote(result: CaptureTimeResult): string | undefined {
  if (result.moved && result.filePath) return `Moved to ${movedTo(result.filePath)}`;
  return result.moveNote;
}

export default function AssetCaptureTime({ asset }: { asset: AssetDetail }) {
  const { data: me } = useMe();
  const canEdit = me?.kind === "user" && me.authenticated;
  const [editing, setEditing] = useState(false);
  const [note, setNote] = useState<string>();
  const reset = useResetCaptureTime(asset.id);
  useEffect(() => {
    if (!note) return;
    const timer = setTimeout(() => setNote(undefined), MOVE_NOTE_MS);
    return () => clearTimeout(timer);
  }, [note]);

  const hasTime = asset.capturedAtUnix !== undefined && Number.isFinite(new Date(asset.capturedAtUnix * 1000).getTime());
  if (!hasTime && !canEdit) return null;
  const rawTime = asset.capturedAtRawUnix;
  const { captureTimeSource, captureTz, captureTzSource } = asset;
  const zoneLabel = captureTzSource ? captureZoneLabels.get(captureTzSource) : undefined;

  return (
    <section className="mt-4" aria-labelledby="asset-capture-time-heading">
      <h2 id="asset-capture-time-heading" className="mb-2 text-sm font-medium text-neutral-400">Capture time</h2>
      <div className="space-y-3 rounded border border-neutral-800 p-3">
        {asset.capturedAtUnix !== undefined && hasTime ? (
        <dl className="flex flex-wrap gap-x-8 gap-y-2 text-sm">
          <div>
            <dt className="text-neutral-400">{rawTime === undefined ? "Recorded" : "Corrected"}</dt>
            <dd className="text-neutral-100">
              <CaptureTime epoch={asset.capturedAtUnix} offsetMin={asset.captureUtcOffsetMin} />
              {captureTimeSource && (
                <span className="mt-1 block text-neutral-400">
                  {captureTimeLabels.get(captureTimeSource) ?? captureTimeSource}
                  {(captureTimeSource === "exif_local" || captureTimeSource === "filename") && captureTz && (
                    <> · {captureTz}{zoneLabel && `, ${zoneLabel}`}</>
                  )}
                </span>
              )}
            </dd>
          </div>
          {rawTime !== undefined && Number.isFinite(new Date(rawTime * 1000).getTime()) && (
            <div>
              <dt className="text-neutral-400">Camera recorded</dt>
              <dd className="text-neutral-100"><CaptureTime epoch={rawTime} offsetMin={asset.captureUtcOffsetMin} /></dd>
            </div>
          )}
        </dl>
        ) : (
          <p className="text-sm text-neutral-400">No capture time recorded.</p>
        )}
        {canEdit && !editing && (
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <button type="button" className={buttonClass} onClick={() => { setNote(undefined); reset.reset(); setEditing(true); }}>
              Edit
            </button>
            {captureTimeSource === "user" && (
              <button type="button" className={buttonClass} disabled={reset.isPending}
                onClick={() => reset.mutate(undefined, { onSuccess: (result) => setNote(saveNote(result)) })}>
                {reset.isPending ? "Resetting…" : "Reset to file time"}
              </button>
            )}
          </div>
        )}
        {canEdit && editing && (
          <CaptureTimeForm asset={asset} onClose={() => setEditing(false)} onSaved={(result) => setNote(saveNote(result))} />
        )}
        {note && <p role="status" className="text-sm text-neutral-300">{note}</p>}
        {reset.isError && <p role="alert" className="text-sm text-red-400">{errorMessage(reset.error)}</p>}
        {hasTime && (asset.cameraSerial || asset.cameraModel) && <CaptureClockEditor asset={asset} />}
      </div>
    </section>
  );
}

function CaptureTimeForm({ asset, onClose, onSaved }: {
  asset: AssetDetail;
  onClose: () => void;
  onSaved: (result: CaptureTimeResult) => void;
}) {
  const save = useSetCaptureTime(asset.id);
  const dateId = useId();
  const zoneId = useId();
  const zonesId = useId();
  // A hand-set time carries no zone name of its own, so the file's zone would
  // be stale for it; the browser's is the better start there.
  const fileZone = asset.captureTimeSource !== "user" && asset.captureTz && isValidTimeZone(asset.captureTz) ? asset.captureTz : undefined;
  const [zone, setZone] = useState(fileZone ?? browserTimeZone());
  const [wall, setWall] = useState(() => (
    asset.capturedAtUnix === undefined ? "" : wallTimeInZone(asset.capturedAtUnix, fileZone ?? browserTimeZone())
  ));
  const [problem, setProblem] = useState("");
  const zones = typeof Intl.supportedValuesOf === "function" ? Intl.supportedValuesOf("timeZone") : [];

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const capturedAt = wallTimeToRfc3339(wall, zone);
    if (!capturedAt) {
      setProblem(isValidTimeZone(zone) ? "Enter a date and time." : "Choose a time zone from the list.");
      return;
    }
    setProblem("");
    save.mutate(capturedAt, {
      onSuccess: (result) => {
        onSaved(result);
        onClose();
      },
    });
  }

  return (
    <form aria-label="Set capture time" className="space-y-3 border-t border-neutral-800 pt-3 text-sm text-neutral-300" onSubmit={submit}>
      <p>Set the capture time of this asset only. Resetting brings back the time from the file.</p>
      <div className="flex flex-wrap items-end gap-3">
        <label htmlFor={dateId} className="grid gap-1">
          Date and time
          <input id={dateId} type="datetime-local" step="1" required className={inputClass} value={wall}
            onChange={(event) => setWall(event.target.value)} />
        </label>
        <label htmlFor={zoneId} className="grid gap-1">
          Time zone
          <input id={zoneId} list={zonesId} required className={`${inputClass} w-56`} value={zone}
            onChange={(event) => setZone(event.target.value)} />
          <datalist id={zonesId}>
            {zones.map((name) => <option key={name} value={name} />)}
          </datalist>
        </label>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <button type="submit" disabled={save.isPending}
          className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50">
          {save.isPending ? "Saving…" : "Save"}
        </button>
        <button type="button" className={buttonClass} disabled={save.isPending} onClick={onClose}>Cancel</button>
        {problem && <p role="alert" className="text-red-400">{problem}</p>}
        {save.isError && <p role="alert" className="text-red-400">{errorMessage(save.error)}</p>}
      </div>
    </form>
  );
}

function CaptureClockEditor({ asset }: { asset: Asset }) {
  const { data: me } = useMe();
  const [open, setOpen] = useState(false);
  if (!me?.isAdmin) return null;
  return (
    <details onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary className="w-fit cursor-pointer text-sm font-medium text-indigo-300">
        Set offset from a reference
      </summary>
      {open && <CaptureClockForm asset={asset} />}
    </details>
  );
}

function FramePosition({ asset, label, name }: { asset: Asset; label: string; name: string }) {
  const inputRef = useRef<HTMLInputElement>(null);
  const playerRef = useRef<HTMLVideoElement>(null);
  const [ready, setReady] = useState(false);
  const previewable = isPreviewableVideo(asset.fileExt);
  const id = useId();
  return (
    <fieldset className="min-w-0 space-y-2">
      <legend className="font-medium text-neutral-200">{label}</legend>
      <p className="break-all text-neutral-400">{asset.fileName}</p>
      {previewable && (
        <video
          aria-label={`${label} preview`}
          ref={playerRef}
          controls
          preload="metadata"
          poster={api.thumbnailUrl(asset.id, thumbnailVersion(asset))}
          src={api.streamUrl(asset.id, asset.fullHash ?? asset.fastHash)}
          onLoadedMetadata={() => setReady(true)}
          onError={() => setReady(false)}
          className="aspect-video max-h-56 w-full rounded bg-black object-contain"
        />
      )}
      <div className="flex flex-wrap items-end gap-2">
        <label htmlFor={id} className="grid gap-1">
          Seconds from clip start
          <input ref={inputRef} id={id} className={`${inputClass} w-36`} name={name}
            type="number" step="0.001" min="0" defaultValue="0" required />
        </label>
        {previewable && (
          <button type="button" className={buttonClass} disabled={!ready} onClick={() => {
            if (playerRef.current && inputRef.current) {
              inputRef.current.value = playerRef.current.currentTime.toFixed(3);
            }
          }}>
            Use playhead
          </button>
        )}
      </div>
    </fieldset>
  );
}

function CaptureClockForm({ asset }: { asset: Asset }) {
  const [mode, setMode] = useState<"time" | "clip">("time");
  const [reference, setReference] = useState<Asset>();
  const [picking, setPicking] = useState(false);
  const [selectionError, setSelectionError] = useState("");
  const save = useSetCaptureClockOffset(asset.id);
  const camera = asset.cameraSerial || asset.cameraModel;

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const frameMs = Math.round(Number(data.get("frame")) * 1000);
    if (mode === "clip" && reference) {
      save.mutate({ frameMs, referenceNodeId: reference.id, referenceFrameMs: Math.round(Number(data.get("referenceFrame")) * 1000) });
    } else if (mode === "time") {
      save.mutate({ frameMs, trueTimeMs: Date.parse(`${data.get("trueTime")}Z`) });
    }
  }

  return (
    <form className="mt-3 space-y-4 border-t border-neutral-800 pt-3 text-sm text-neutral-300" onSubmit={submit}>
      <p>Save a clock offset for <strong className="text-neutral-100">{camera}</strong>. It applies to all assets with this camera {asset.cameraSerial ? "serial" : "model and no serial"}.</p>
      <label className="grid w-fit gap-1">
        Reference
        <select className={inputClass} value={mode} onChange={(event) => {
          setMode(event.target.value === "clip" ? "clip" : "time");
          setSelectionError("");
          save.reset();
        }} disabled={save.isPending}>
          <option value="time">Known time</option>
          <option value="clip">Another clip</option>
        </select>
      </label>
      {mode === "clip" && (
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" className={buttonClass} disabled={save.isPending} onClick={() => setPicking(true)}>
            {reference ? "Change reference clip" : "Choose reference clip"}
          </button>
          <p>Use the same moment in both clips.</p>
          {selectionError && <p role="alert" className="text-red-400">{selectionError}</p>}
        </div>
      )}
      <div className="grid gap-4 lg:grid-cols-2">
        <FramePosition asset={asset} label="Frame to correct" name="frame" />
        {mode === "clip" && reference && (
          <FramePosition key={reference.id} asset={reference} label="Reference frame" name="referenceFrame" />
        )}
        {mode === "time" && (
          <label className="grid w-fit content-start gap-1">
            True time of the frame (UTC)
            <input type="datetime-local" name="trueTime" step="1" className={inputClass} required />
          </label>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <button type="submit" className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          disabled={save.isPending || (mode === "clip" && !reference)}>
          {save.isPending ? "Saving…" : "Save offset"}
        </button>
        {save.data && (
          <p role="status">Saved {save.data.offsetSeconds > 0 ? "+" : ""}{save.data.offsetSeconds} s. Existing assets update in batches.</p>
        )}
        {save.isError && <p role="alert" className="text-red-400">{errorMessage(save.error)}</p>}
      </div>
      <NodePickerModal isOpen={picking} onClose={() => setPicking(false)} selectedAssetId={reference?.id}
        title="Choose a reference clip" onSelect={(candidate) => {
          save.reset();
          if (candidate.id === asset.id || (candidate.cameraSerial && asset.cameraSerial
            ? candidate.cameraSerial === asset.cameraSerial
            : Boolean(candidate.cameraModel && candidate.cameraModel === asset.cameraModel))) {
            setReference(undefined);
            setSelectionError("Choose an asset from a different camera.");
          } else if (candidate.capturedAtUnix === undefined) {
            setReference(undefined);
            setSelectionError("Choose an asset with a recorded capture time.");
          } else {
            setSelectionError("");
            setReference(candidate);
          }
        }} />
    </form>
  );
}
