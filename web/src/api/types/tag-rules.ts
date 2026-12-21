import type { ScanJob } from "./scans";

/** A CLIP text prompt that auto-tags footage (docs/smart-search.md "Tag rules"). */
export interface TagRule {
  id: number;
  tag: string;
  prompt: string;
  /** Best-frame CLIP score (0..1) at or above which an asset gets the tag. */
  threshold: number;
  enabled: boolean;
  createdByUserId: number;
  createdAt: number;
  updatedAt: number;
}

export interface TagRuleInput {
  tag: string;
  prompt: string;
  threshold: number;
  /** Defaults to true on create; omitted on update keeps the current state. */
  enabled?: boolean;
}

export interface TagRuleMatch {
  assetId: number;
  nodeUuid: string;
  fileName: string;
  lifecycleState: string;
  score: number;
  frameMs: number;
  thumbUpdatedAt?: number;
}

/** POST /api/v1/tag-rules/preview and /api/v1/tag-rules/{id}/preview. Writes nothing. */
export interface TagRulePreview {
  count: number;
  model: string;
  /** The best 20 matches, best first. */
  matches: TagRuleMatch[];
}

/** One proposal of the tag-rule suggestion job (vocabulary sweep). */
export interface TagRuleSuggestion {
  prompt: string;
  /** The (German) tag an accepted rule assigns. */
  tagName: string;
  /** Assets scoring at or above the suggestion threshold when the job ran. */
  matchCount: number;
  /** Up to five of them (asset ids), best first. */
  sampleNodeIds: number[];
}

/** GET /api/v1/tag-rules/suggestions (admin only). */
export interface TagRuleSuggestions {
  suggestions: TagRuleSuggestion[];
  /** The latest suggestion job, absent before the first run. */
  job?: ScanJob;
}
