export type ReviewAction = "confirm" | "reject";

// A decision made on this page this session, kept so it can be undone
// (POST /edges/{id}/reset-review) after the edge has left the queue.
export interface RecentDecision {
  id: number;
  action: ReviewAction;
  summary: string;
}
