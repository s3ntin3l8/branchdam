import path from "node:path";
import { SEEDED_AT } from "./faces.mjs";

// The demo's inbox rows, one per state, for the Inbox page. No file is in the inbox folder: the poller keeps the
// rows of a folder it has never seen a file in (internal/inbox folderStillThere), so they stay as written.
export async function seedInbox(dbPath, inboxDir) {
  const { DatabaseSync } = await import("node:sqlite");
  const db = new DatabaseSync(dbPath);
  try {
    db.exec("PRAGMA busy_timeout = 30000; PRAGMA foreign_keys = ON;");
    // The visual base uses this demo harness too. Older server builds may predate the table.
    if (!db.prepare("SELECT 1 FROM sqlite_schema WHERE name = 'inbox_items'").get()) return;
    const findNode = db.prepare(
      "SELECT id, file_name, file_path FROM media_nodes WHERE file_name = ? AND lifecycle_state = 'ACTIVE' AND superseded_by IS NULL",
    );
    const node = (file) => {
      const rows = findNode.all(file);
      if (rows.length !== 1) throw new Error(`demo inbox: ${rows.length} live assets named ${file}, want 1`);
      return rows[0];
    };
    const candidates = ["DSC01101.ARW", "DSC01102.ARW"].map((file) => {
      const n = node(file);
      return { nodeId: n.id, fileName: n.file_name, filePath: n.file_path };
    });
    const insert = db.prepare(
      `INSERT INTO inbox_items (file_name, path, origin_kind, agent_id, size_bytes, mtime_ns, state, reason,
         candidates_json, filed_node_id, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?)`,
    );
    for (const [file, agent, size, state, reason, matches, filed] of [
      ["DSC0110_bw.jpg", "demo-macbook", 6_400_000, "HELD", "several_matches", JSON.stringify(candidates), null],
      ["summer-reel.mp4", null, 482_000_000, "WAITING", null, null, null],
      ["DSC01101_edit.jpg", "demo-pixel-9", 3_100_000, "FILED", "edit", null, node("DSC01101_edit.jpg").id],
      ["IMG_4410.jpg", null, 2_200_000, "FAILED", "filing_failed", null, null],
      ["screenshot.png", null, 310_000, "DISMISSED", null, null, null],
    ]) {
      insert.run(
        file, path.join(inboxDir, file), agent ? (agent === "demo-pixel-9" ? "mobile" : "agent") : "share", agent,
        size, state, reason, matches, filed, SEEDED_AT, SEEDED_AT,
      );
    }
  } finally {
    db.close();
  }
}
