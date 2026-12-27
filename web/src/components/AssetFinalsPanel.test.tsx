import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";
import type { LineageResponse } from "../api/types";
import AssetFinalsPanel from "./AssetFinalsPanel";

const lineage = {
  rootId: 1,
  nodes: [
    { id: 1, fileName: "A001.mp4" },
    { id: 2, fileName: "trip.mp4" },
  ],
  edges: [
    { id: 1, sourceNodeId: 1, targetNodeId: 2, relationshipType: "USED_IN", reviewState: "AUTO_ACCEPTED" },
  ],
} as unknown as LineageResponse;

const view = (assetId: number) =>
  render(
    <MemoryRouter>
      <AssetFinalsPanel assetId={assetId} lineage={lineage} />
    </MemoryRouter>
  );

describe("AssetFinalsPanel", () => {
  it("lists the films a clip is used in", () => {
    view(1);
    expect(screen.getByRole("heading", { name: "Used in" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "trip.mp4" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Made from" })).toBeNull();
  });

  it("lists the clips a film is made from", () => {
    view(2);
    expect(screen.getByRole("heading", { name: "Made from" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "A001.mp4" })).toBeTruthy();
  });

  it("does not list a timeline linked by name as a clip", () => {
    const timeline = {
      ...lineage,
      edges: [{ ...lineage.edges[0], resolver: "resolve_timeline_name", confidence: 0.6 }],
    };
    render(
      <MemoryRouter>
        <AssetFinalsPanel assetId={2} lineage={timeline} />
      </MemoryRouter>
    );
    expect(screen.queryByRole("heading", { name: "Made from" })).toBeNull();
  });
});
