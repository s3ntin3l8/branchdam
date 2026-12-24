import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { NodePanel } from "./edgeReview";

describe("NodePanel", () => {
  it("shows the pHash string unchanged", () => {
    render(
      <MemoryRouter>
        <NodePanel
          heading="Source"
          headingClass=""
          nodeId={1}
          node={{
            id: 1,
            nodeUuid: "u",
            fileName: "a.jpg",
            filePath: "/a.jpg",
            thumbState: "PENDING",
            phash: "aaaaaaaaaaaaaaaa",
          }}
        />
      </MemoryRouter>,
    );
    expect(screen.getByText("aaaaaaaaaaaaaaaa")).toBeInTheDocument();
  });
});
