/**
 * Tag rules for the demo (docs/smart-search.md "Tag rules"). The rule is a
 * real row, created through the API. Its preview is not: scoring a prompt
 * needs the CLIP model of the Immich ML service, which the demo does not
 * run, so the preview endpoints answer 503 here. The visual check's
 * `tag-rules` scene answers them with the canned scores below instead
 * (visual/hooks.mjs), resolved to the demo's own assets by file name.
 */

export const DEMO_TAG_RULE = {
  tag: "mountains",
  prompt: "snowy mountain peaks at sunrise",
  threshold: 0.24,
};

// Best first. The Dolomites shoot scores high, Atacama falls under the
// rule's threshold: moving the slider below 0.24 brings it in.
export const DEMO_TAG_RULE_SCORES = [
  ["DSC01101.ARW", 0.312],
  ["DSC01102.ARW", 0.298],
  ["DSC01103.ARW", 0.287],
  ["DSC01104.ARW", 0.271],
  ["DSC01105.ARW", 0.259],
  ["DSC01106.ARW", 0.246],
  ["DSC01301.ARW", 0.231],
  ["DSC01302.ARW", 0.218],
];

/**
 * The preview response (TagRulePreview, web/src/api/types/tag-rules.ts) for threshold
 * over the demo's assets. A file with no master in assets is left out.
 */
export function cannedTagRulePreview(assets, threshold) {
  const byName = new Map();
  for (const a of assets) {
    // The master (lowest id) of a file name: the archive RAW, not an export.
    if (!byName.has(a.fileName) || a.id < byName.get(a.fileName).id) byName.set(a.fileName, a);
  }
  const matches = DEMO_TAG_RULE_SCORES.filter(([name, score]) => score >= threshold && byName.has(name)).map(
    ([name, score]) => {
      const a = byName.get(name);
      return { assetId: a.id, nodeUuid: a.nodeUuid, fileName: a.fileName, lifecycleState: a.lifecycleState, score, frameMs: 0 };
    },
  );
  return { count: matches.length, model: "ViT-B-32__openai", matches };
}
