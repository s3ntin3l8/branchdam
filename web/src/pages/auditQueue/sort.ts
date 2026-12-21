import type { ReviewSort } from "../../api/types";

// sortFromUrl parses the ?sort= URL param; anything outside the known
// values keeps the panel's default order.
export function sortFromUrl(param: string | null): ReviewSort {
  return param === "delta" ? "delta" : "confidence";
}
