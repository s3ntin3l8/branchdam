import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { PruneControl } from "./PruneControl";

const candidate = (nodeId: number, extra: { purged?: boolean; gone?: boolean }) => ({
  nodeId,
  filePath: `/cache/${nodeId}.mp4`,
  sizeBytes: 100,
  purged: false,
  ...extra,
});

const mutate = vi.fn((req: { execute?: boolean }, opts: { onSuccess: (res: unknown) => void }) =>
  opts.onSuccess({
    executed: !!req.execute,
    candidates: req.execute
      ? [candidate(1, { purged: true }), candidate(2, { gone: true })]
      : [candidate(1, {}), candidate(2, {})],
  }),
);

vi.mock("../../hooks/queries", () => ({
  usePruneCache: () => ({ mutate, isPending: false, isError: false }),
}));

describe("PruneControl", () => {
  it("reports an already-gone file as neither purged nor failed", () => {
    render(<PruneControl locationId={1} />);
    fireEvent.click(screen.getByRole("button"));
    fireEvent.click(screen.getByRole("button", { name: /Confirm Purge/ }));
    expect(screen.getByText("Purged 1 file, 1 already gone.")).toBeTruthy();
    expect(screen.queryByRole("listitem")).toBeNull();
  });
});
