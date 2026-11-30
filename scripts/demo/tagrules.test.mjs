import assert from "node:assert/strict";
import { test } from "node:test";
import { cannedTagRulePreview, DEMO_TAG_RULE } from "./tagrules.mjs";

const assets = [
  { id: 1, nodeUuid: "a", fileName: "DSC01101.ARW", lifecycleState: "ACTIVE" },
  { id: 2, nodeUuid: "b", fileName: "DSC01102.ARW", lifecycleState: "ACTIVE" },
  { id: 3, nodeUuid: "c", fileName: "DSC01301.ARW", lifecycleState: "ACTIVE" },
  { id: 9, nodeUuid: "z", fileName: "DSC01101.ARW", lifecycleState: "ACTIVE" },
];

test("canned preview keeps the scores at or above the threshold, best first", () => {
  const p = cannedTagRulePreview(assets, DEMO_TAG_RULE.threshold);
  assert.deepEqual(
    p.matches.map((m) => [m.assetId, m.score]),
    [
      [1, 0.312],
      [2, 0.298],
    ],
  );
  assert.equal(p.count, 2);
});

test("a lower threshold brings in the files under the rule's", () => {
  assert.equal(cannedTagRulePreview(assets, 0.2).count, 3);
});
