import http from "node:http";

/**
 * Smart search for the demo (docs/smart-search.md). The demo has no
 * machine-learning engine, so it gets a demo-only stand-in for the Immich ML
 * service (`faces.mlUrl`) and seeded frame vectors:
 *
 *   - seedSmartSearch writes synthetic CLIP vectors (node_clip_frames) and
 *     DONE scans (clip_scan_state) for a few demo assets, before smart search
 *     is switched on, so the worker's first pass loads them into its index.
 *   - startMlStub answers GET /ping and POST /predict. A text query gets a
 *     canned vector for a few demo phrases ("mountains", "sunset", ...) and a
 *     vector that matches nothing otherwise. An image gets one fixed
 *     "background" vector, so every asset not seeded here is indexed but
 *     never matches.
 *
 * Every vector is a few unit axes: concept k is axis k, so a frame's score
 * for a phrase is exactly the weight seeded for that concept. Everything is
 * fixed, so two runs answer the same.
 */

// The model the server's config defaults to (internal/config); seeded rows of
// another model would be re-embedded.
export const DEMO_CLIP_MODEL = "ViT-B-32__openai";
export const CLIP_DIM = 512;

const CONCEPTS = ["mountains", "sunset", "ocean", "desert"];
const BACKGROUND_AXIS = CLIP_DIM - 1; // images nobody seeded
const FILLER_AXIS = CLIP_DIM - 2; // pads a seeded frame to unit length
const UNKNOWN_AXIS = CLIP_DIM - 3; // phrases with no canned vector

/** Demo phrases (lowercased, trimmed) and the concept each one asks for. */
export const DEMO_QUERIES = {
  mountains: "mountains",
  mountain: "mountains",
  "snowy peaks": "mountains",
  sunset: "sunset",
  "sunset at dusk": "sunset",
  ocean: "ocean",
  sea: "ocean",
  coast: "ocean",
  desert: "desert",
  dunes: "desert",
};

/**
 * Seeded assets by file name (a RAW+JPEG pair is embedded as its JPEG only, so the
 * photos are seeded on the camera JPEG): each frame's offset and its similarity per
 * concept (a cosine, so above minScorePercent 18 % = 0.18 matches). The
 * proxy clips are the demo's only videos; their own vectors take precedence
 * over their master's, so a match carries a frame time.
 */
export const DEMO_CLIP_FRAMES = [
  { file: "DSC01101.JPG", frames: [{ ms: 0, mountains: 0.33 }] },
  { file: "DSC01102.JPG", frames: [{ ms: 0, mountains: 0.29 }] },
  { file: "DSC01103.JPG", frames: [{ ms: 0, mountains: 0.24, sunset: 0.19 }] },
  {
    file: "DSC01101_proxy.mp4",
    frames: [
      { ms: 0, mountains: 0.21 },
      { ms: 2000, mountains: 0.31 },
    ],
  },
  { file: "DSC01401.JPG", frames: [{ ms: 0, sunset: 0.34 }] },
  { file: "DSC01402.JPG", frames: [{ ms: 0, sunset: 0.3 }] },
  {
    file: "DSC01401_proxy.mp4",
    frames: [
      { ms: 0, sunset: 0.22 },
      { ms: 1000, sunset: 0.27 },
    ],
  },
  { file: "DSC01201.JPG", frames: [{ ms: 0, ocean: 0.32 }] },
  { file: "DSC01202.JPG", frames: [{ ms: 0, ocean: 0.26, sunset: 0.2 }] },
  { file: "DSC01301.JPG", frames: [{ ms: 0, desert: 0.31 }] },
  { file: "DSC01302.JPG", frames: [{ ms: 0, desert: 0.25 }] },
];

// Pinned to internal/quality.Version so the worker keeps these synthetic
// measurements for its already-current CLIP scans. The face scores match
// the demo's appearances in faces.mjs so the face refresh keeps them too.
export const DEMO_QUALITY_VERSION = "2";
// internal/smartsearch.EmbedVersion: a seeded scan with any other value is re-embedded through the stub,
// which replaces the seeded vectors (smartsearch.test.mjs pins both versions to the Go constants).
export const DEMO_CLIP_VERSION = "1";
// internal/smartsearch.Sampling at the config defaults (frameIntervalSec:maxFramesPerClip). A seeded video scan
// with any other value is re-embedded through the stub (smartsearch.test.mjs pins it to the Go defaults).
export const DEMO_CLIP_SAMPLING = "5:360";
const DEMO_QUALITY = {
  "DSC01101.JPG": { score: 93.8, sharpness: 525.8, exposure_mean: 0.48, clipped_pct: 1.2, face_score: 0.03744 },
  "DSC01102.JPG": { score: 78.4, sharpness: 156.3, exposure_mean: 0.57, clipped_pct: 4.1, face_score: 0.029568 },
  "DSC01103.JPG": { score: 49.5, sharpness: 22.1, exposure_mean: 0.79, clipped_pct: 18.3, face_score: 0.03024 },
};

/** A unit vector with the given weights per axis, padded on padAxis. */
export function vectorOf(weights, padAxis) {
  const v = new Float32Array(CLIP_DIM);
  let sum = 0;
  for (const [axis, w] of weights) {
    v[axis] = w;
    sum += w * w;
  }
  if (sum > 1) throw new Error(`demo smart search: weights exceed unit length (${sum})`);
  if (padAxis !== undefined) v[padAxis] = Math.sqrt(1 - sum);
  return v;
}

/** The seeded vector of one DEMO_CLIP_FRAMES frame. */
export function frameVector(frame) {
  const weights = CONCEPTS.filter((c) => frame[c] !== undefined).map((c) => [CONCEPTS.indexOf(c), frame[c]]);
  return vectorOf(weights, FILLER_AXIS);
}

/** The canned query vector for a phrase (a vector matching nothing for an unknown one). */
export function textVector(text) {
  const concept = DEMO_QUERIES[String(text).trim().toLowerCase()];
  return concept ? vectorOf([[CONCEPTS.indexOf(concept), 1]]) : vectorOf([[UNKNOWN_AXIS, 1]]);
}

/** The vector every unseeded image gets. */
export const imageVector = () => vectorOf([[BACKGROUND_AXIS, 1]]);

/** The node_clip_frames BLOB: little-endian float32 (internal/smartsearch.EncodeVec). */
export function encodeVec(v) {
  const buf = Buffer.alloc(v.length * 4);
  v.forEach((x, i) => buf.writeFloatLE(x, i * 4));
  return buf;
}

/**
 * Writes seeded vectors, DONE scans and quality scores into the database at
 * dbPath after the scans and before smart search is switched on. The worker
 * treats these nodes as done and never re-embeds them only while the model, the
 * embed version, the sampling and the stamp (the node's mtime_unix:size_bytes)
 * all match what it would record itself.
 */
export async function seedSmartSearch({ dbPath, seededAt }) {
  const { DatabaseSync } = await import("node:sqlite");
  const db = new DatabaseSync(dbPath);
  db.exec("PRAGMA busy_timeout = 30000; PRAGMA foreign_keys = ON;");
  let frames = 0;
  try {
    db.exec("BEGIN IMMEDIATE");
    const findNode = db.prepare(
      "SELECT id, mtime_unix, size_bytes FROM media_nodes WHERE file_name = ? AND lifecycle_state = 'ACTIVE' AND superseded_by IS NULL",
    );
    const insertFrame = db.prepare(
      "INSERT INTO node_clip_frames (node_id, frame_ms, embedding, model) VALUES (?, ?, ?, ?)",
    );
    const insertState = db.prepare(
      `INSERT INTO clip_scan_state (node_id, state, reason, attempts, model, stamp, version, sampling, frames, scanned_at)
       VALUES (?, 'DONE', '', 1, ?, ?, ?, ?, ?, ?)`,
    );
    const insertMetadata = db.prepare(
      "INSERT INTO node_metadata (node_id, source, key, value) VALUES (?, 'internal', ?, ?)",
    );
    for (const { file, frames: list } of DEMO_CLIP_FRAMES) {
      const rows = findNode.all(file);
      if (rows.length !== 1) throw new Error(`demo smart search: ${rows.length} live assets named ${file}, want 1`);
      const node = rows[0];
      for (const frame of list) {
        insertFrame.run(node.id, frame.ms, encodeVec(frameVector(frame)), DEMO_CLIP_MODEL);
        frames++;
      }
      const stamp = `${node.mtime_unix}:${node.size_bytes}`;
      insertState.run(node.id, DEMO_CLIP_MODEL, stamp, DEMO_CLIP_VERSION, DEMO_CLIP_SAMPLING, list.length, seededAt);
      const quality = DEMO_QUALITY[file];
      if (quality) {
        insertMetadata.run(node.id, "quality:version", DEMO_QUALITY_VERSION);
        for (const [key, value] of Object.entries(quality)) {
          insertMetadata.run(node.id, `quality:${key}`, String(value));
        }
      }
    }
    db.exec("COMMIT");
  } catch (err) {
    if (db.isTransaction) db.exec("ROLLBACK");
    throw err;
  } finally {
    db.close();
  }
  return { assets: DEMO_CLIP_FRAMES.length, frames };
}

/** The /predict answer for one multipart request body (internal/immichml/client.go). */
export async function predict(request) {
  const form = await request.formData();
  let entries;
  try {
    entries = JSON.parse(String(form.get("entries") ?? ""));
  } catch {
    return { status: 422, body: { detail: "entries is not JSON" } };
  }
  const clip = entries?.clip;
  if (clip?.textual) {
    const text = form.get("text");
    if (typeof text !== "string") return { status: 422, body: { detail: "missing text" } };
    return { status: 200, body: { clip: JSON.stringify(Array.from(textVector(text))) } };
  }
  if (clip?.visual) {
    if (!form.get("image")) return { status: 422, body: { detail: "missing image" } };
    return { status: 200, body: { clip: JSON.stringify(Array.from(imageVector())) } };
  }
  // The demo stub only does CLIP: face recognition stays seeded (faces.mjs).
  return { status: 422, body: { detail: "the demo ML stub only answers clip requests" } };
}

/** Starts the stub on 127.0.0.1:port (0: any free port); resolves to { url, close }. */
export function startMlStub(port) {
  const server = http.createServer(async (req, res) => {
    const send = (status, body) => {
      const text = typeof body === "string" ? body : JSON.stringify(body);
      res.writeHead(status, { "Content-Type": typeof body === "string" ? "text/plain" : "application/json" });
      res.end(text);
    };
    try {
      if (req.method === "GET" && req.url === "/ping") return send(200, "pong");
      if (req.method === "POST" && req.url === "/predict") {
        const chunks = [];
        for await (const chunk of req) chunks.push(chunk);
        const request = new Request(`http://127.0.0.1${req.url}`, {
          method: "POST",
          headers: { "content-type": req.headers["content-type"] ?? "" },
          body: Buffer.concat(chunks),
        });
        const { status, body } = await predict(request);
        return send(status, body);
      }
      send(404, { detail: "not found" });
    } catch (err) {
      // Log the cause here; the client only learns the request was bad, never the error text.
      console.error("demo ML stub: bad request:", err);
      send(400, { detail: "bad request" });
    }
  });
  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(Number(port), "127.0.0.1", () =>
      resolve({
        url: `http://127.0.0.1:${server.address().port}`,
        close: () => new Promise((r) => server.close(() => r())),
      }),
    );
  });
}
