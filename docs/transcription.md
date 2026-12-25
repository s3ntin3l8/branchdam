# Spoken-word transcription

branchDAM can transcribe what is said in footage and index the words into the
same `q=` search as file names, EXIF, tags and keywords. It is opt-in and runs
against a **private** OpenAI-compatible speech-to-text engine on the local
network — the audio never leaves the server, and the engine never leaves the
private network.

In the web UI, the asset's Transcript panel lets you filter segments and select
a timestamp to seek when playback is available. Spoken-word search hits link
directly to the matching moment in the asset. The API and MCP tools below also
provide access to transcripts.

## How it works

`internal/transcribe` runs a background worker (same shape as face recognition
and smart search):

1. **Candidates** are live (`ACTIVE`/`HIDDEN`, not superseded) video files and
   standalone audio files on any storage tier. A proxy is skipped: it is
   transcribed through its master, like CLIP vectors.
2. `ffprobe` checks the file for an audio stream and its duration. A video
   without audio is recorded `SKIPPED` ("no audio stream"); a clip longer than
   `transcribe.maxDurationMin` (default 120) is `SKIPPED` too. Raising the cap
   re-queues the clips that were skipped for length, so a longer interview can
   be picked up later without touching the files. ffprobe, ffmpeg and the HTTP
   call all run **outside** transactions.
3. `ffmpeg` decodes the first audio stream to a temp file: mono, 16 kHz,
   16-bit WAV, under `/data/tmp` (never inside a storage location). ffmpeg
   reads the original in place; branchDAM opens it through `storage.Guard`
   first, so a file outside every configured location is never read.
4. The temp file is uploaded as `POST /v1/audio/transcriptions` with
   `response_format=verbose_json`. The engine returns the detected language
   and segments with start/end times. The temp file is removed whether the
   call succeeded or failed. With `transcribe.wordTimestamps` on, the request
   also carries `timestamp_granularities[]=word` and `=segment` and the reply's
   `words` are read (see [Word timestamps](#word-timestamps)). With
   `transcribe.speechFilter` on, the request also carries `vad_filter=true`.
5. The worker filters the reply and stores the result in one short writer
   transaction. A successful engine response replaces earlier segments and
   words. If no segments remain, the worker records `SKIPPED` with reason
   `no speech detected` and clears any old segments, words and search index
   entry. Skips for missing audio or excessive duration also clear old
   transcript data. A `FAILED` scan keeps earlier segments and words and is
   retried up to three attempts for the same `mtime:size` stamp and model.
6. After each completed transcript the worker kicks the SSE hub: search
   results and transcript consumers re-fetch.

A file is retranscribed when its `mtime:size` stamp changes,
`transcribe.model` changes, or it was skipped for length and
`transcribe.maxDurationMin` grows past the cap that skipped it.
Changing the engine URL (`transcribe.url`), or installing `ffmpeg`/`ffprobe`
and restarting, resets `FAILED` items' `attempts` to `0` at the start of the
next usable pass (via `worker_fingerprints`) so configuration failures recover
automatically.
`transcribe.enabled`, `url`, `model`, `language`, `languages`, `maxDurationMin` and
`wordTimestamps` and `speechFilter` are live. `concurrency` applies on restart. The HTTP call's deadline scales with
the clip (plus upload slack), so a long clip the cap allows is not cut off by
a fixed timeout. When a request times out or gets a 5xx answer and the engine
also fails its health check, the pass records nothing and waits; the node is
retried on the next pass. If the health check passes, the per-file timeout or
engine error counts as a failed attempt for that file (`FAILED`, at most three).

## Filtering invented speech

**Skip Non-Speech** (`transcribe.speechFilter`, default `true`, live) asks
compatible engines such as speaches to skip non-speech with voice activity
detection. If the engine rejects the request, branchDAM retries without
`vad_filter`. If it still rejects the request and word timestamps were
requested, branchDAM tries once more without them.

BranchDAM always filters the engine's reply, including when the setting is
off. It drops a segment when any of these rules match:

- `no_speech_prob` is greater than 0.6 **and** `avg_logprob` is below −1.0.
- `compression_ratio` is greater than 2.4.
- It is the third or later identical line in a run of kept segments, ignoring
  case, punctuation and surrounding spaces. The first two lines are kept.

A rule that needs a quality field applies only if the engine reports that
field. Words whose start falls within a dropped segment are removed with it.

After upgrading, the worker re-transcribes every finished (`DONE`) transcript
once while transcription is enabled, even with **Skip Non-Speech** off. It sends
each clip's audio to the engine again. The worker records the current filter
version on each outcome, so that version triggers the rescan only once.

## Word timestamps

Segments often run 10 to 12 seconds, too coarse to start or end a sound bite on
a sentence. With `transcribe.wordTimestamps: true` (default `false`, live) the
worker asks the engine for the time of every word and stores them in
`transcript_words` (`node_id`, `start_ms`, `end_ms`, `word`; migration 00101).
Only the audio already sent today is sent. The words are not in the FTS index,
and the web UI does not show them.

- The engine must support `timestamp_granularities[]` (OpenAI-compatible
  servers return a top-level `words: [{word, start, end}]`; a list nested in
  each segment is read too). One that ignores it answers without words and the
  transcript stays `DONE` without them. One that refuses the parameter with a
  4xx is asked again without it, so a finished transcript is never turned into
  a failure by this setting.
- `transcripts.words_requested` records that the last `DONE` run asked,
  `words_returned` that any word came back. Turning the setting on makes every
  `DONE` transcript with `words_requested = 0` a candidate again **once**: the
  re-run sets `words_requested`, whether or not words came back, so an engine
  without word support is not retried. This re-transcribes the library, so
  expect the engine to be busy for as long as the first pass took. A rerun
  rewrites the transcript row, so its generated summary is regenerated too
  ([llm.md](llm.md)).
- Segments and words are replaced in one writer transaction, and read in one
  snapshot, so a reader never sees words from an older run. A re-transcription
  with the setting off removes the old words with the old segments.
- Turning the setting off keeps stored words and re-runs nothing.

Read them with `GET /api/v1/assets/{id}/transcript?words=true` or the MCP tool
`get_transcript` with `words: true`: each segment then carries
`words: [{startMs, endMs, word}]` (omitted when the transcript has none).
`fromMs` and `toMs` (milliseconds, both optional) keep only the segments that
overlap the window (`endMs > fromMs` and `startMs < toMs`); a segment's words
are never trimmed to the window. Without these inputs the output is unchanged.

## Search

One FTS row per transcript with speech holds the node's segment texts joined with spaces,
so `q`'s ANDed terms may match in different segments of the same clip.
`transcript_fts` is FTS5 (`unicode61`, the same tokenizer as the asset search),
rebuilt inside the worker's writer transaction. `GET /api/v1/assets?q=…` and
the MCP `search_assets` tool therefore find spoken words on top of file names,
EXIF, tags, annotations, people, places, keywords and descriptions. A result
found through its transcript carries:

```json
"transcriptMatch": {"startMs": 34200, "text": "Morgen regnet es im Hafen."}
```

`startMs` is the start of the earliest matching segment. A proxy returns its
master's match, the way a proxy is ranked with its master's CLIP vectors.
A match on an `.aac` companion also finds the video when the companion edge
is active and accepted.

The full transcript is available from `GET /api/v1/assets/{id}/transcript`:

```json
{
  "nodeId": 42,
  "language": "german",
  "model": "Systran/faster-whisper-large-v3-turbo",
  "state": "DONE",
  "segments": [
    {"startMs": 0, "endMs": 3200, "text": "Guten Tag, heute sprechen wir über das Wetter."},
    {"startMs": 3400, "endMs": 6100, "text": "Morgen regnet es im Hafen."}
  ]
}
```

`state` is `DONE`, `FAILED` (with `error`) or `SKIPPED` (with `error`, e.g.
`no audio stream` or `longer than 120 minutes`). An asset that was never
transcribed answers `404`. A proxy answers with its master's transcript and
names it in `sourceNodeId`.

A video with no transcript of its own, including a video skipped for having
no audio stream, shows the transcript of its `.aac` companion on an active,
accepted `DERIVED_FROM` edge. If several companions qualify, the lowest node ID
wins. `sourceNodeId` names the audio file, which keeps its own transcript,
summary and chapters.

MCP exposes the same data: `get_transcript` returns the whole transcript, and
`get_asset` includes a short `transcript` excerpt (language, state, segment
count and up to 500 characters), or `null` when there is none.

## Status

`GET /api/v1/transcribe/status` reports the worker:

| Field | Meaning |
|---|---|
| `enabled`, `configured` | `transcribe.enabled`, and whether `transcribe.url` is set |
| `reachable` | the engine answered `GET /v1/models` (checked only when enabled and configured). Cached for up to 30 seconds, so the status card can lag; a new URL is checked at once |
| `model`, `language` | the active settings |
| `transcribed` | assets with a `DONE` transcript for the active model |
| `backlog` | assets still to transcribe: new, changed, another model, or `FAILED` with retries left |
| `failed`, `skipped` | the scans that last ended `FAILED` or `SKIPPED` for the active model |

### Per-asset status

`GET /api/v1/assets/{id}/enrichment` says what every background enrichment did for one
asset, so "not processed yet", "does not apply" and "feature off" can be told apart. It has
the same 404s as the other asset sub-routes (an unknown or archived id) and is open to any
signed-in person. The asset page's "Processing" row shows it; a failed chip links to
`/processing`, where it can be retried.

```json
{
  "nodeId": 42,
  "faces":       {"state": "done", "reason": "", "updatedAt": 1767225600},
  "smartSearch": {"state": "done", "reason": "", "updatedAt": 1767225600},
  "transcript":  {"state": "failed", "reason": "engine unreachable", "updatedAt": 1767225700},
  "ocr":         {"state": "pending", "reason": ""},
  "summary":     {"state": "notApplicable", "reason": "no finished transcript"}
}
```

| `state` | Meaning |
|---|---|
| `done`, `failed`, `skipped` | The stored outcome, as is, with its reason. `updatedAt` (unix seconds) is set for `done` and `failed`. A summary the user removed is `skipped` with reason `removed`. |
| `pending` | The asset is a candidate, the worker is on, and there is no result yet (or the stored summary is for an older transcript). |
| `notApplicable` | The asset is outside the worker's candidate rules, such as a still image for transcription, a proxy for faces and smart search (covered through its master), or a timelapse or panorama set member a worker skips. For summaries, this also covers transcripts with [too little speech](llm.md#summaries-and-chapters). |
| `disabled` | The worker's setting is off (the same checks the worker runs: `enabled` plus its engine URL and model; summaries also need `llm.summaries.enabled`). A disabled worker never reads as `pending`. A stored result is still reported as it is. |

A proxy has no transcript or OCR scan of its own, so it reports its master's, with reason
`from the master`, the same way `GET .../transcript` and `GET .../ocr` resolve it.
When a video's transcript comes from its `.aac` companion, its transcript and
summary status use the audio file and report `from the audio companion` for
completed results.

## Compose profile

`compose.yaml` carries a `transcribe` profile service:

```sh
docker compose --profile transcribe up -d
```

It runs [speaches](https://speaches.ai) (faster-whisper behind an
OpenAI-compatible API) as `branchdam-whisper`, pinned to
`ghcr.io/speaches-ai/speaches:0.8.3-cpu`, on its own private `transcribe`
network with **no published port** and no Traefik labels. It has no
authentication and receives audio of your footage; only the branchdam
container reaches it.

Then enable it, either in `config.yaml`:

```yaml
transcribe:
  enabled: true
  url: http://branchdam-whisper:8000
  model: Systran/faster-whisper-large-v3-turbo
  language: auto        # or "de" / "en"
  languages: []         # e.g. ["de", "en"]; empty allows any language
  maxDurationMin: 120
  concurrency: 1
  speechFilter: true    # ask the engine to skip non-speech
  wordTimestamps: false # true: also store per-word times (re-transcribes once)
```

or under **Settings → Transcription** in the web UI (all but `concurrency`
apply live).

The service preloads `WHISPER__MODEL` (set to the same model name in
`compose.yaml`) on its first start and keeps it in the
`whisper-model-cache` volume. The first start therefore downloads the model;
watch `docker compose --profile transcribe logs -f branchdam-whisper` before
expecting transcription to make progress.

### GPU

The CPU image is the default because it needs no driver setup. For a GPU,
change the image to `ghcr.io/speaches-ai/speaches:0.8.3-cuda-12.6.3` (or
`0.8.3-cuda`) and add the usual compose device reservation:

```yaml
    deploy:
      resources:
        reservations:
          devices:
            - driver: nvidia
              count: all
              capabilities: [gpu]
```

faster-whisper on a GPU is roughly an order of magnitude faster than CPU for
large models.

## Model choice and resources

The default, `Systran/faster-whisper-large-v3-turbo`, is multilingual (German,
English and about 90 more), detects each clip's language, and is the best
quality/speed trade-off for a small server. Budget about 1.5–2 GB of RAM for
the engine and expect CPU transcription to run at roughly real time or slower
on a small machine; a long first backlog takes hours. On a GPU the same model
runs far faster than real time.

Any other multilingual faster-whisper model the engine serves works:
`Systran/faster-whisper-small` and `-medium` are lighter and less accurate.
`distil-whisper` variants are English-only. Changing `transcribe.model`
retranscribes every asset, because segments from two models are not
comparable.

Set `transcribe.language` to `de` or `en` to skip language detection when
everything in the library is one language; leave it at `auto` for a mixed
library. When a household speaks a few languages, leave `transcribe.language`
at `auto` and list the allowed ISO 639-1 codes in `transcribe.languages`
(for example `["de", "en"]`; duplicates are removed and entries are
lower-cased). If the engine reports a language outside that list, the worker
asks the engine once more with `language` set to the first entry (the main
language) and stores that second answer (or the main language if the second
answer still reports an outside language or none). If the second answer has no
segments, the transcript is recorded `SKIPPED` (`no speech detected`).
Setting `transcribe.languages` also re-scans existing `DONE` transcripts whose
stored non-empty language is outside the list. An engine that reports no
language is left alone, and `transcribe.languages` has no effect when
`transcribe.language` is a fixed code. The `language` recorded on a transcript
is what the engine reported (or the hint when it reported none).

## Privacy

- Originals are read in place through `storage.Guard`; nothing is copied to
  the engine except the decoded mono 16 kHz WAV.
- The temp WAV lives in `/data/tmp`, the volume the process already owns, and
  is removed after every attempt, successful or not. A process that is killed
  mid-attempt cannot remove it, so the worker deletes `transcribe-*.wav` files
  there that are older than one minute when it starts.
- The engine receives no file names, metadata or database content — only the
  audio file part, the model name and the optional language hint.
- The engine URL is validated like `faces.mlUrl` (http/https, host, no
  userinfo, query or fragment), and the client refuses redirects, so audio
  cannot be sent to another host.
- Transcript text stays in this server's SQLite database (`transcripts`,
  `transcript_segments`) and its FTS index (`transcript_fts`). Nothing is sent
  anywhere else, unless the separate, opt-in LLM integration is switched on
  for summaries and chapters: then the transcript text goes to the configured
  chat endpoint ([llm.md](llm.md)).
