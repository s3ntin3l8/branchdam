import type { AssetPublish, PublishReason } from "../api/types";

const REASONS: Record<Exclude<PublishReason, "rule">, string> = {
  manual_publish: "Published by hand",
  manual_unpublish: "Hidden: unpublished by hand",
  original_unpublished: "Hidden: the original was unpublished",
  rejected: "Hidden: rejected",
  device_deleted: "Hidden: deleted on a device, waiting for review",
  original_published: "Published with its original",
  adopted: "Kept from before publishing was turned on",
  not_selected: "No one published it and no collection selects it",
  replaced_by_edit: "Hidden: an edit is shown in its place",
  older_edit_version: "Hidden: a newer version of this edit is shown",
  in_review: "Hidden: used in a film and waiting for review",
  raw: "A RAW file is never published itself",
  not_active: "Only active files are published",
  companion: "Companion files are not published",
  published_copy: "This is the copy in Immich's folder",
  rule_error: "A collection's filters cannot run, so this file stays as it is",
  awaiting_export: "Awaiting export: the RAW's preview cannot be used",
};

// publishReasonText says in plain words why a file is or is not published.
export function publishReasonText({ reason, rules, detail }: Pick<AssetPublish, "reason" | "rules" | "detail">): string {
  // The server's detail says what is wrong with this RAW's preview.
  if (reason === "awaiting_export" && detail) return detail.charAt(0).toUpperCase() + detail.slice(1);
  if (reason !== "rule") return REASONS[reason];
  const names = rules.map((r) => r.name).join(", ");
  return rules.length === 1 ? `Published by the collection ${names}` : `Published by the collections ${names}`;
}

export const PUBLISHING_OFF_NOTE = "Publishing is off: nothing changes in Immich until it is turned on.";

// Each applied request changes what the next preview would show, so a change
// to a publishing collection has to fit one request.
export const publishingLimitText = (max: number) =>
  `A publishing collection takes at most ${max} assets at a time. Select fewer and try again.`;
