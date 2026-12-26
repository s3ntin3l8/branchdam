import assert from "node:assert/strict";
import { test } from "node:test";
import { cannedRetireList, cannedRetireTrash } from "./retire.mjs";

const assets = [
  "ridge-portrait.jpg",
  "valley-panorama.jpg",
  "IMG_2041.jpg",
  "DSC01103.ARW",
  "DSC01103.JPG",
  "DJI_0001.mp4",
  "DSC01101_edit.jpg",
  "DSC01106.ARW",
  "DSC01304.ARW",
  "trailhead-walkthrough.mp4",
].map((fileName, i) => ({ id: i + 1, fileName, filePath: `/demo/${fileName}` }));
const idOf = (file) => assets.find((a) => a.fileName === file).id;

test("canned review list covers all three triggers over the demo's assets", () => {
  const { items, hasMore } = cannedRetireList(assets);
  assert.equal(hasMore, false);
  assert.deepEqual([...new Set(items.map((c) => c.trigger))], ["REJECTED", "USED_IN_FINAL", "DEVICE_DELETE"]);
  for (const c of items) assert.equal(c.nodeId, idOf(c.fileName));
});

test("canned review list names the film, the device and the pair's other half", () => {
  const byName = new Map(cannedRetireList(assets).items.map((c) => [c.fileName, c]));
  assert.deepEqual(byName.get("DJI_0001.mp4").finalNodeIds, [idOf("trailhead-walkthrough.mp4")]);
  assert.deepEqual(byName.get("DSC01106.ARW").agentIds, ["demo-pixel-9"]);
  assert.deepEqual(byName.get("DSC01103.ARW").pairedWith, { nodeId: idOf("DSC01103.JPG"), fileName: "DSC01103.JPG" });
});

test("a renamed demo asset is named in the error", () => {
  assert.throws(() => cannedRetireList(assets.slice(1)), /no asset named ridge-portrait\.jpg/);
});

test("canned trash dry run answers one result per id", () => {
  const res = cannedRetireTrash([1, 2]);
  assert.equal(res.succeeded, 2);
  assert.equal(res.failed, 0);
  assert.deepEqual(res.results, [
    { id: 1, ok: true },
    { id: 2, ok: true },
  ]);
  assert.equal(res.trash.files, 2);
  assert.ok(res.trash.bytes > 0 && res.trash.deleteAfter > 0);
});
