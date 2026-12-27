import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import path from "node:path";

/**
 * Face recognition data for the demo (docs/people.md). The demo has no
 * machine-learning engine, so the rows the face worker would write are
 * inserted directly into the demo's own SQLite database, after the scans,
 * and each face crop is a solid-colour JPEG. Everything is fixed: the same
 * people, the same clips, the same timestamps and colours on every run, and
 * a fresh database hands out the same AUTOINCREMENT ids.
 *
 * The people (nothing here is a real person):
 *   Anna    named, four faces (originals only: a proxy takes its master's
 *           people, as faces_proxy tags), one of them a proposal awaiting review
 *   Ben     named, three faces, one of them a proposal awaiting review
 *   two unnamed groups of strangers, alike enough to be listed as probably
 *           the same person (/people/same), and one hidden group
 *   one stranger seen only once, left off the people page until
 *           "Show people seen once" (minAppearances)
 */

// The model the server's config defaults to (internal/config): face data of
// another model would flag a mismatch on the status card.
export const DEMO_FACE_MODEL = "buffalo_l";

// 2026-09-20T00:00:00Z: after every demo shoot, before DEMO_NOW.
export const SEEDED_AT = 1789862400;
const EMBEDDING_DIM = 512;

// clusters: name (null = unnamed), hidden, colour of its crops.
// faces: file, state, assignedBy, similarity, bestFrameMs, firstMs, lastMs, frames, box.
export const DEMO_PEOPLE = [
  {
    name: "Anna",
    colour: "0xC98B6B",
    faces: [
      { file: "DSC01101.ARW", state: "ASSIGNED", by: "auto", sim: 0.82, best: 0, first: 0, last: 0, frames: 1, box: [0.42, 0.22, 0.58, 0.48] },
      { file: "DSC01102.ARW", state: "ASSIGNED", by: "user", sim: 0.91, best: 0, first: 0, last: 0, frames: 1, box: [0.3, 0.2, 0.44, 0.44] },
      { file: "DSC01201.RAF", state: "ASSIGNED", by: "auto", sim: 0.74, best: 0, first: 0, last: 0, frames: 1, box: [0.55, 0.25, 0.7, 0.5] },
      { file: "DSC01401.RAF", state: "NEEDS_REVIEW", sim: 0.52, best: 0, first: 0, last: 0, frames: 1, box: [0.2, 0.3, 0.33, 0.52] },
    ],
  },
  {
    name: "Ben",
    colour: "0x6B8FC9",
    faces: [
      { file: "DSC01103.ARW", state: "ASSIGNED", by: "auto", sim: 0.77, best: 0, first: 0, last: 0, frames: 1, box: [0.6, 0.24, 0.74, 0.48] },
      { file: "DSC01301.ARW", state: "ASSIGNED", by: "auto", sim: 0.8, best: 0, first: 0, last: 0, frames: 1, box: [0.35, 0.28, 0.48, 0.5] },
      { file: "DSC01101.ARW", state: "NEEDS_REVIEW", sim: 0.48, best: 0, first: 0, last: 0, frames: 1, box: [0.66, 0.3, 0.78, 0.5] },
    ],
  },
  {
    name: null,
    axis: 2,
    colour: "0x8FB07A",
    faces: [
      { file: "DSC01202.RAF", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.4, 0.3, 0.52, 0.5] },
      { file: "DSC01402.RAF", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.5, 0.26, 0.63, 0.47] },
      { file: "DSC01403.RAF", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.25, 0.22, 0.38, 0.45] },
    ],
  },
  {
    name: null,
    // Cosine 0.72 to the group above; every other person has an axis of their
    // own, so this is the demo's only pair.
    axis: 3,
    alike: { axis: 2, cosine: 0.72 },
    colour: "0xB07AA8",
    faces: [
      { file: "DSC01302.ARW", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.45, 0.3, 0.57, 0.5] },
      { file: "DSC01303.ARW", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.3, 0.25, 0.42, 0.46] },
    ],
  },
  {
    name: null,
    hidden: true,
    colour: "0x9A9A9A",
    faces: [
      { file: "DSC01204.RAF", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.5, 0.3, 0.6, 0.48] },
      { file: "DSC01205.RAF", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.52, 0.32, 0.62, 0.5] },
    ],
  },
  {
    name: null,
    seenOnce: true,
    colour: "0xC9B46B",
    faces: [
      { file: "DSC01404.RAF", state: "UNNAMED", sim: 0, best: 0, first: 0, last: 0, frames: 1, box: [0.38, 0.26, 0.5, 0.48] },
    ],
  },
];

/** Where the server reads a crop: internal/faces/crops.go's Crops.Path under CropDir. */
export function cropPath(thumbsDir, id) {
  return path.join(thumbsDir, "faces", (id % 256).toString(16).padStart(2, "0"), `${id}.jpg`);
}

// A unit vector along one axis per person, times scale: well-formed
// fingerprints (512 float32) that are unlike each other. A person with `alike`
// leans towards that axis, which is what GET /api/v1/faces/same-person compares.
export function fingerprint({ axis, alike }, index, scale = 1) {
  const buf = Buffer.alloc(EMBEDDING_DIM * 4);
  const cosine = alike?.cosine ?? 0;
  buf.writeFloatLE(scale * Math.sqrt(1 - cosine * cosine), ((axis ?? index) % EMBEDDING_DIM) * 4);
  if (alike) buf.writeFloatLE(scale * cosine, alike.axis * 4);
  return buf;
}

/**
 * Inserts the demo people into the database at dbPath, after the scans.
 * Runs while the server holds the database open (WAL), so it waits on a
 * busy writer instead of failing.
 */
export async function seedFaces({ dbPath, thumbsDir }) {
  const { DatabaseSync } = await import("node:sqlite");
  const db = new DatabaseSync(dbPath);
  db.exec("PRAGMA busy_timeout = 30000; PRAGMA foreign_keys = ON;");
  const crops = [];
  let appearances = 0;
  try {
    db.exec("BEGIN IMMEDIATE");
    // Every demo file name is unique among the live nodes; refuse to guess otherwise.
    const findNode = db.prepare(
      "SELECT id FROM media_nodes WHERE file_name = ? AND lifecycle_state = 'ACTIVE' AND superseded_by IS NULL",
    );
    const nodeId = (file) => {
      const rows = findNode.all(file);
      if (rows.length !== 1) throw new Error(`demo faces: ${rows.length} live assets named ${file}, want 1`);
      return rows[0].id;
    };
    const insertCluster = db.prepare(
      "INSERT INTO face_clusters (person_name, hidden, embedding_sum, n, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)",
    );
    const insertFace = db.prepare(
      `INSERT INTO face_appearances (node_id, cluster_id, embedding, best_score, best_frame_ms, x1, y1, x2, y2,
         first_ms, last_ms, frames, state, assigned_by, similarity, model, created_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
    );
    const tagNode = db.prepare(
      "INSERT OR IGNORE INTO node_people (node_id, person_name, source, created_at) VALUES (?, ?, ?, ?)",
    );
    const scanned = db.prepare(
      `INSERT OR IGNORE INTO face_scan_state (node_id, state, reason, attempts, model, stamp, frames, scanned_at)
       VALUES (?, 'DONE', '', 1, ?, '', ?, ?)`,
    );
    // Visual checks reuse this demo harness with the merge base's schema.
    const hasSuggestions = db.prepare("SELECT 1 FROM sqlite_schema WHERE name = 'face_name_suggestions'").get();
    const insertSuggestion = hasSuggestions && db.prepare(
      `INSERT INTO face_name_suggestions (appearance_id, cluster_id, name, rationale, source_user_id, created_at)
       SELECT ?, ?, ?, ?, id, ? FROM users WHERE auth_provider = 'system' AND external_uid = 'system'`,
    );
    DEMO_PEOPLE.forEach((person, index) => {
      // n and the sum count members only (ASSIGNED/UNNAMED), not proposals.
      const members = person.faces.filter((f) => f.state !== "NEEDS_REVIEW").length;
      const cluster = insertCluster.run(
        person.name,
        person.hidden ? 1 : 0,
        fingerprint(person, index, members),
        members,
        SEEDED_AT,
        SEEDED_AT,
      ).lastInsertRowid;
      person.faces.forEach((face, n) => {
        const node = nodeId(face.file);
        const id = insertFace.run(
          node,
          cluster,
          fingerprint(person, index),
          0.9 - n * 0.02,
          face.best,
          ...face.box,
          face.first,
          face.last,
          face.frames,
          face.state,
          face.state === "ASSIGNED" ? face.by : null,
          face.sim,
          DEMO_FACE_MODEL,
          SEEDED_AT,
        ).lastInsertRowid;
        if (face.file === "DSC01202.RAF") {
          insertSuggestion?.run(id, cluster, "Mara", "Named in the event caption.", SEEDED_AT);
        }
        appearances++;
        crops.push({ id: Number(id), colour: person.colour });
        scanned.run(node, DEMO_FACE_MODEL, face.frames, SEEDED_AT);
        if (person.name && !person.hidden && face.state === "ASSIGNED") {
          tagNode.run(node, person.name, "faces", SEEDED_AT);
        }
      });
    });
    // What the server's people refresh does next (InsertMissingFacesProxyPeople
    // in internal/db/queries/faces.sql): a proxy shows its master's picture,
    // so it gets the master's face-recognised people as faces_proxy tags.
    db.prepare(
      `INSERT INTO node_people (node_id, person_name, source, source_node_id, created_at)
       SELECT e.target_node_id, m.person_name, 'faces_proxy', min(e.source_node_id), ?
       FROM media_edges e
       JOIN node_people m ON m.node_id = e.source_node_id AND m.source = 'faces'
       WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
         AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
         AND NOT EXISTS (SELECT 1 FROM node_people_hidden h
                         WHERE h.node_id = e.target_node_id AND h.person_name = m.person_name)
       GROUP BY e.target_node_id, m.person_name
       ON CONFLICT (node_id, person_name) DO NOTHING`,
    ).run(SEEDED_AT);
    db.exec("COMMIT");
  } catch (err) {
    if (db.isTransaction) db.exec("ROLLBACK");
    throw err;
  } finally {
    db.close();
  }
  for (const { id, colour } of crops) {
    const file = cropPath(thumbsDir, id);
    mkdirSync(path.dirname(file), { recursive: true });
    execFileSync("ffmpeg", [
      "-loglevel", "error", "-y", "-f", "lavfi", "-i", `color=c=${colour}:s=256x256`,
      "-frames:v", "1", "-q:v", "4", file,
    ]);
  }
  return { people: DEMO_PEOPLE.length, appearances };
}
