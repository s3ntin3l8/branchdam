import { PREVIEWABLE_VIDEO_EXTENSIONS } from "./videoMetadata";

export const AUDIO_EXTENSIONS = new Set(["mp3", "wav", "flac", "aac", "ogg", "m4a"]);

// Other transcribable formats use the thumbnail preview.
const TRANSCRIPT_ONLY_EXTENSIONS = [
  "avi", "wmv", "mts", "m2ts", "ts", "3gp", "flv", "mpg", "mpeg", "lrf",
  "braw", "r3d", "crm", "ari", "mxf", "oga", "opus", "wma", "aif", "aiff", "alac",
];

// Every extension the server transcribes: must equal Go's
// mediatype.TranscribableExtensions() (transcriptFormats.test.ts).
// ogv plays in the browser but is never transcribed.
export const TRANSCRIPT_EXTENSIONS: ReadonlySet<string> = new Set(
  [...PREVIEWABLE_VIDEO_EXTENSIONS, ...AUDIO_EXTENSIONS, ...TRANSCRIPT_ONLY_EXTENSIONS]
    .filter((ext) => ext !== "ogv"),
);
