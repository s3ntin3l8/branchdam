// The demo's review list, for the Review page scenes. The server lists candidates only while publishing is on, and
// switching it on in the demo would change every other scene, so visual/hooks.mjs answers these reads with rows
// over the demo's own assets.
import { SEEDED_AT } from "./faces.mjs";

// 30 days of retention after the clock the demo and its scenes run on.
const DELETE_AFTER = Date.parse("2026-11-14T10:00:00Z") / 1000;

const ROWS = [
  { id: 1, file: "ridge-portrait.jpg", trigger: "REJECTED" },
  { id: 2, file: "valley-panorama.jpg", trigger: "REJECTED" },
  { id: 3, file: "IMG_2041.jpg", trigger: "REJECTED", usedInFinal: true },
  { id: 4, file: "DSC01103.ARW", trigger: "REJECTED", pair: "DSC01103.JPG" },
  { id: 5, file: "DJI_0001.mp4", trigger: "USED_IN_FINAL", usedInFinal: true, final: "trailhead-walkthrough.mp4" },
  { id: 6, file: "DSC01101_edit.jpg", trigger: "USED_IN_FINAL", usedInFinal: true, final: "trailhead-walkthrough.mp4" },
  { id: 7, file: "DSC01106.ARW", trigger: "DEVICE_DELETE", agent: "demo-pixel-9" },
  { id: 8, file: "DSC01304.ARW", trigger: "DEVICE_DELETE", agent: "demo-pixel-9" },
];

// The GET /api/v1/retire body, built from the GET /api/v1/assets list.
export function cannedRetireList(assets) {
  const node = (file) => {
    const found = assets.find((a) => a.fileName === file);
    if (!found) throw new Error(`demo review list: no asset named ${file}`);
    return found;
  };
  const items = ROWS.map((row) => {
    const n = node(row.file);
    return {
      id: row.id,
      nodeId: n.id,
      fileName: n.fileName,
      filePath: n.filePath,
      trigger: row.trigger,
      state: "OPEN",
      finalNodeIds: row.final ? [node(row.final).id] : [],
      agentIds: row.agent ? [row.agent] : [],
      usedInFinal: row.usedInFinal === true,
      // The camera JPEG is a companion the list above does not return; only its name is on screen.
      ...(row.pair && { pairedWith: { nodeId: n.id, fileName: row.pair } }),
      createdAt: SEEDED_AT,
      updatedAt: SEEDED_AT,
    };
  });
  return { items, hasMore: false };
}

// The dry-run answer of POST /api/v1/retire/actions.
export function cannedRetireTrash(ids) {
  return {
    succeeded: ids.length,
    failed: 0,
    results: ids.map((id) => ({ id, ok: true })),
    trash: { files: ids.length, bytes: ids.length * 2_400_000, deleteAfter: DELETE_AFTER },
  };
}
