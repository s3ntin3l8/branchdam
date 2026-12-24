// The video production fields (#741) out of an asset's node_metadata rows:
// frame rate, timecode, rotation, HDR, bit depth, audio and the
// reel/scene/take naming. The keys mirror internal/probe's FFProbeKey*
// constants and internal/pipeline's exiftool allowlist (docs/schema.md
// "Video production fields").

export interface VideoProductionField {
  label: string;
  value: string;
  // href, when set, is the asset list filtered by this value (the frame
  // rate, dynamic range and colour profile rows; GET /api/v1/assets fps / hdr / colorProfile).
  href?: string;
}

type Row = { source: string; key: string; value: string };

const HDR_LABELS: Record<string, string> = { pq: "HDR (PQ)", hlg: "HDR (HLG)", none: "SDR" };

const COLOR_PROFILE_LABELS: Record<string, string> = {
  dlog_m: "D-Log M (log, needs a LUT)",
  hlg: "HLG",
  normal: "Standard",
};

const COLOR_PROFILE_FILTERS: Record<string, string> = {
  dlog_m: "log",
  hlg: "hlg",
  normal: "normal",
};

const LOG_COLOR_PROFILE_BADGES: Record<string, string> = {
  dlog_m: "D-Log M",
};

// logColorProfileLabel returns the short badge label for a log colour profile
// (for example "D-Log M"), or undefined for non-log or unknown values.
export function logColorProfileLabel(profile?: string): string | undefined {
  if (!profile) return undefined;
  return Object.hasOwn(LOG_COLOR_PROFILE_BADGES, profile) ? LOG_COLOR_PROFILE_BADGES[profile] : undefined;
}

// CAPTURE_FPS_KEYS are the camera's own capture rate tags, which differ from
// the playback rate in slow motion (Sony XAVC, Android).
const CAPTURE_FPS_KEYS = ["XML:VideoFormatVideoFrameCaptureFps", "QuickTime:AndroidCaptureFPS"];

// TIMECODE_KEYS in precedence order: the stream's timecode, then what the
// camera or an editor wrote.
const TIMECODE_KEYS = ["ffprobe:start_timecode", "QuickTime:StartTimecode", "XMP:StartTimecodeTimeValue"];

const NAMING_FIELDS: [string, string][] = [
  ["Reel", "XMP:TapeName"],
  ["Scene", "XMP:Scene"],
  ["Take", "XMP:TakeNumber"],
  ["Shot", "XMP:ShotName"],
  ["Camera", "XMP:CameraLabel"],
];

function trimFps(v: string): string {
  // "120p" and "29.97" both read as a rate; a trailing unit is dropped.
  return v.trim().replace(/[pi]$/i, "");
}

// summarizeVideoProduction returns the production fields present in rows,
// in display order. Empty for a still image or a video scanned before #741.
export function summarizeVideoProduction(rows: Row[]): VideoProductionField[] {
  const byKey = new Map<string, string>();
  for (const r of rows) {
    const v = r.value.trim();
    if (v && !byKey.has(r.key)) byKey.set(r.key, v);
  }
  const out: VideoProductionField[] = [];
  const push = (label: string, value: string | undefined, href?: string) => {
    if (value) out.push(href ? { label, value, href } : { label, value });
  };

  const fps = byKey.get("ffprobe:fps");
  const fpsNumber = Number(fps);
  push(
    "Frame rate",
    fps ? `${fps} fps` : undefined,
    fps && Number.isFinite(fpsNumber) && fpsNumber > 0 ? `/assets?fps=${encodeURIComponent(fps)}` : undefined,
  );
  for (const key of CAPTURE_FPS_KEYS) {
    const capture = byKey.get(key);
    // Compared as numbers with a tolerance: a camera labels 24000/1001 as
    // "23.98p" where ffprobe:fps says 23.976, which is the same rate.
    if (capture && !(Math.abs(Number(trimFps(capture)) - Number(fps)) < 0.01)) {
      push("Capture rate", `${trimFps(capture)} fps`);
      break;
    }
  }
  push("Start timecode", TIMECODE_KEYS.map((k) => byKey.get(k)).find(Boolean));

  const rotation = byKey.get("ffprobe:rotation");
  if (rotation && rotation !== "0") push("Rotation", `${rotation}°`);

  const hdr = byKey.get("ffprobe:hdr");
  push("Dynamic range", hdr ? (HDR_LABELS[hdr] ?? hdr) : undefined, hdr && Object.hasOwn(HDR_LABELS, hdr) ? `/assets?hdr=${hdr}` : undefined);
  const colorProfile = byKey.get("internal:color_profile");
  push(
    "Colour profile",
    colorProfile ? (COLOR_PROFILE_LABELS[colorProfile] ?? colorProfile) : undefined,
    colorProfile && Object.hasOwn(COLOR_PROFILE_FILTERS, colorProfile)
      ? `/assets?colorProfile=${COLOR_PROFILE_FILTERS[colorProfile]}`
      : undefined,
  );
  push("Transfer", byKey.get("ffprobe:color_transfer"));
  push("Primaries", byKey.get("ffprobe:color_primaries"));
  const depth = byKey.get("ffprobe:bit_depth");
  push("Bit depth", depth ? `${depth}-bit` : undefined);

  const channels = byKey.get("ffprobe:audio_channels");
  const rate = Number(byKey.get("ffprobe:audio_sample_rate"));
  const audio = [
    channels ? `${channels} ch` : "",
    Number.isFinite(rate) && rate > 0 ? `${rate / 1000} kHz` : "",
  ].filter(Boolean);
  push("Audio", audio.length > 0 ? audio.join(" · ") : undefined);

  for (const [label, key] of NAMING_FIELDS) push(label, byKey.get(key));
  return out;
}

export const PREVIEWABLE_VIDEO_EXTENSIONS = new Set(["mp4", "webm", "mov", "m4v", "ogv", "mkv", "lrf"]);

export function isPreviewableVideo(ext: string): boolean {
  return PREVIEWABLE_VIDEO_EXTENSIONS.has(ext.toLowerCase());
}

/** Render a media offset as m:ss, or h:mm:ss from an hour. */
export function formatMediaTime(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const sec = String(total % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${sec}` : `${m}:${sec}`;
}
