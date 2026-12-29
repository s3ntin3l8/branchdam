# On-screen text (OCR)

Slates, signs, screen recordings and title cards carry text that is visible
but not searchable. OCR is an optional, private engine that reads text from
sampled video frames and still images, stores it, indexes it into full-text
search, and shows it on the asset detail page. Like transcription it is off
by default and nothing is written until `ocr.enabled` is on.

The text never leaves this server except as the sampled frames sent to the
engine at `ocr.url`. That engine has no authentication, so it must stay on
the deployment's private network (`compose.yaml`'s `ocr` profile).

## Engine

`compose.yaml`'s `ocr` profile pulls and runs a pinned PaddleOCR serving
image, `ghcr.io/s3ntin3l8/branchdam-ocr` at the engine tag named there
(linux/amd64 and linux/arm64), on a private `ocr` network, with no published
port:

```sh
docker compose --profile ocr up -d
```

The pipeline (`deploy/ocr/ocr_config.yaml`) uses PP-OCRv5's multilingual
Latin recognition model, which reads **German and English**, with the larger
server detector for the small and angled text in real footage. Models are
downloaded into the `ocr-model-cache` volume on first start. branchDAM's
client (`internal/ocr/client.go`) speaks PaddleX basic serving's
`POST /ocr` JSON API and is tested against responses recorded from that
container (`internal/ocr/testdata/README.md`).

Then either edit `config.yaml` or set the values in Settings -> On-screen text:

```yaml
ocr:
  enabled: true
  url: http://branchdam-ocr:8080
```

The image is built from `deploy/ocr/Dockerfile` by
`.github/workflows/ocr-image.yml`, separately from branchDAM's own releases.
It runs on pushes to `main` and on pull requests that touch `deploy/ocr/`,
`compose.yaml`, the tag script or the workflow, and on manual dispatch. It
first checks that `compose.yaml`'s engine tag matches `deploy/ocr/` and fails
on a mismatch. It builds the image only when the engine or the workflow
changed, and publishes only from `main` (or a dispatch), under the engine
tag named in `compose.yaml`.

That tag is derived from `deploy/ocr/` by `scripts/ocr-image-tag.sh`:
`ppocr<version>-<language>-<paddleocr version>`, e.g. `ppocrv5-latin-3.7.0`.
The model part comes from the recognition model in `ocr_config.yaml`
(`latin_PP-OCRv5_mobile_rec`), the version from the Dockerfile's
`paddleocr==` pin. The pre-commit hook (or `make ocr-tag`) rewrites
`compose.yaml` when either changes, and the workflow fails on a mismatch.

The tag is immutable, so the workflow never overwrites a published one. An
engine change that moves neither part (the detector, a system package, a
serving dependency) needs a manual `-r<N>` suffix in `compose.yaml`, starting
at `-r2` (the script refuses `-r1`); a pull request that changes `deploy/ocr/` without a new tag fails
before merge. The suffix is dropped again when the derived part changes.

To build the engine yourself, uncomment the `build:` block in `compose.yaml`
and run `docker compose --profile ocr build`, or
`docker build -f deploy/ocr/Dockerfile .` from the repository root.

The engine is CPU-only in this profile. A GPU deployment can build the same
image with a `paddlepaddle-gpu` base and pass `--device gpu:0`; the client
does not change.

## What the worker does

The worker (`internal/ocr`) runs every five minutes and when a setting
changes. It skips timelapse and panorama sets whole: the first frame and every
frame joined to it by an active `FRAME_OF` edge that is not `REJECTED`. A frame
read before its set formed loses its lines, scan state and slate proposal on the
next pass; a frame rejected from its set is read again. For each other live video
or still that has no current scan:

- **Video**: samples the first five seconds densely (one frame per second;
  slates are usually at the head), then one frame every thirty seconds,
  capped by `ocr.maxFramesPerClip`.
- **Photo**: recognises the image itself, recorded at frame 0.

While files are being uploaded the worker starts no new file, until 60
seconds after the last upload activity, for at most 30 minutes per hold
(see [people.md](people.md) "How it works"). Held files stay "to do".

Each sampled frame is scaled to at most 1920 px and sent to the engine.
Recognised lines below `ocr.minConfidence` are dropped. A completed scan
replaces the node's lines in one short writer transaction; the
`ocr_scans` triggers rebuild the node's row in the `ocr_fts` full-text
index, so `q=` finds the words. A failed or skipped scan never erases text
an earlier scan found. A proxy has no lines of its own: the API resolves it
to its master, like transcripts and CLIP.

A RAW with a camera JPEG/HEIC is not read either: the JPEG's lines answer for it, and lines
read from the RAW before the pair existed are removed once the JPEG has been read
([people.md](people.md#rawjpeg-pairs)).

A scan that finds nothing is `SKIPPED`; raising `ocr.maxFramesPerClip` or
lowering `ocr.minConfidence` re-queues skipped assets. A failed scan
is retried up to three times for the same file stamp; changing `ocr.url` (or
installing `ffmpeg` and restarting) resets `FAILED` items' `attempts` to `0` at
the start of the next usable pass (via `worker_fingerprints`). If the engine is
unreachable the worker records nothing and tries again next pass. A per-file
timeout or engine error (5xx) from an engine that still passes its health check
counts as a failed attempt for that file.

## Settings

Every field is editable in Settings and applies live, with no `config.yaml`
edit or restart; a `config.yaml` value is the default underneath. A change
is picked up by the next worker pass.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `ocr.enabled` | bool | `false` | Turn the worker on. |
| `ocr.url` | string | empty | Base URL of the PaddleOCR serving endpoint, e.g. `http://branchdam-ocr:8080`. It receives frames of your footage and must stay on the internal network. |
| `ocr.minConfidence` | int (%) | `60` | Drop recognised lines below this confidence (1-99). Lowering it re-scans assets that found no text above the previous threshold. |
| `ocr.maxFramesPerClip` | int | `20` | Most frames sampled from one video (1-200). Raising it re-scans skipped clips. |

The Settings page shows an **OCR** group with the same fields and an OCR
status card next to the transcription card.

## API

- `GET /api/v1/assets/{id}/ocr` returns the node's state and lines:

  ```json
  {
    "nodeId": 42,
    "state": "DONE",
    "lines": [{ "frameMs": 1000, "text": "SZENE 12 TAKE 3", "confidence": 0.97 }]
  }
  ```

  A proxy returns its master's lines, and a paired RAW its JPEG's, and names that node in
  `sourceNodeId`. An
  asset that was never scanned is a 404.

- `GET /api/v1/ocr/status` reports `enabled`, `configured`, `reachable`,
  the live `minConfidence` and `maxFramesPerClip`, and `scanned`, `backlog`,
  `failed` and `skipped` counts. `reachable` (what the status card shows) is
  cached for up to 30 seconds; a new URL is checked at once.

- The asset list (`GET /api/v1/assets?q=`) gains `ocrMatch` on a result the
  on-screen text found: the earliest matching line's `frameMs` and `text`.
  Spoken-word matches still carry `transcriptMatch`.

- `GET /api/v1/assets/{id}/enrichment` includes this asset's `ocr` state (`done`,
  `failed`, `skipped`, `pending`, `notApplicable` or `disabled`). See
  [transcription.md](transcription.md#per-asset-status).

## Slate proposals

When the recognised text of a slate contains a `Scene 12 Take 3`-like pair
(`Szene`/`Scene` and `Take`, case-insensitive), the worker stores the pair
as `Scene` and `Take` in the asset's video production fields. The rows use
the low-precedence `ocr_evidence` source and the same `XMP:Scene` /
`XMP:TakeNumber` keys as the file's own XMP metadata, so a value the file
(or an editor) set outranks the proposal on the asset detail page. A later
scan that finds no slate removes an earlier proposal; a value a person set
always wins.

## Data and privacy

`ocr_scans` holds one row per scanned node (stamp, outcome, retry count and
the settings that produced it); `ocr_lines` holds the recognised lines with
their frame offset and confidence; `ocr_fts` is the full-text index over the
lines. All are auxiliary tables: a re-scan replaces the node's lines in the
caller's writer transaction, and every FK is `RESTRICT`. Recognised text
stays in this server's database.

## Limits

- Handwriting accuracy is not tuned; this feature targets printed slates,
  signs and screen text.
- Camera RAW stills need `exiftool` to supply an embedded preview, HEIC
  stills (ffmpeg 7.1 or newer) and videos need `ffmpeg`; without them the scan is failed or skipped
  with the reason on the asset.
- The web UI lists the text on asset detail and in the Settings group; there
  is no dedicated OCR page.
