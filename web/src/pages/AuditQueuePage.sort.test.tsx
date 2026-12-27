import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import AuditQueuePage from "./AuditQueuePage";
import { api } from "../api/client";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn().mockResolvedValue({ kind: "user", name: "bob", isAdmin: false }),
    listAuditQueue: vi.fn(),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    listLocationSuggestions: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
  },
}));

function renderPage(initial: string) {
  const router = createMemoryRouter([{ path: "/audit", element: <AuditQueuePage /> }], {
    initialEntries: [initial],
  });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

const node = (id: number) => ({
  id,
  nodeUuid: `uuid-${id}`,
  fileName: `IMG_${id}.jpg`,
  filePath: `/media/IMG_${id}.jpg`,
  thumbState: "READY" as const,
});

// The Edges filter bar (and its sort select) shows once the queue has rows.
const queue = {
  entries: [
    {
      id: 1,
      sourceNodeId: 10,
      targetNodeId: 20,
      relationshipType: "DERIVED_FROM" as const,
      confidence: 0.9,
      tier: 2,
      resolver: "stem",
      evidenceJson: "{}",
      parentAlive: true,
      parentMissing: false,
      sourceNode: node(10),
      targetNode: node(20),
    },
  ],
  total: 1,
};

beforeEach(() => {
  vi.mocked(api.listAuditQueue).mockReset().mockResolvedValue(queue);
  vi.mocked(api.listLocationSuggestions).mockReset().mockResolvedValue({ suggestions: [], total: 0 });
});

describe("review queue sort select", () => {
  it("sorts the Edges tab by capture-time gap and keeps the choice in the URL", async () => {
    const user = userEvent.setup();
    const router = renderPage("/audit");
    const select = await screen.findByLabelText("Sort");
    expect(select).toHaveValue("confidence");
    expect(vi.mocked(api.listAuditQueue).mock.calls[0][0]?.sort).toBeUndefined();

    await user.selectOptions(select, "delta");
    await waitFor(() =>
      expect(vi.mocked(api.listAuditQueue).mock.calls.at(-1)?.[0]).toMatchObject({ sort: "delta" }),
    );
    expect(router.state.location.search).toContain("sort=delta");

    await user.selectOptions(select, "confidence");
    await waitFor(() => expect(router.state.location.search).not.toContain("sort="));
    expect(vi.mocked(api.listAuditQueue).mock.calls.at(-1)?.[0]?.sort).toBeUndefined();
  });

  it("reads the Edges sort from the URL", async () => {
    renderPage("/audit?sort=delta");
    expect(await screen.findByLabelText("Sort")).toHaveValue("delta");
    await waitFor(() =>
      expect(vi.mocked(api.listAuditQueue).mock.calls[0][0]).toMatchObject({ sort: "delta" }),
    );
  });

  it("sorts the Locations tab by the closest clip by default and keeps the choice in the URL", async () => {
    const user = userEvent.setup();
    const router = renderPage("/audit?tab=locations&view=list");
    const select = await screen.findByLabelText("Sort");
    expect(select).toHaveValue("delta");
    expect(vi.mocked(api.listLocationSuggestions).mock.calls[0][0]).toMatchObject({
      sort: "delta",
      offset: 0,
    });

    await user.selectOptions(select, "confidence");
    await waitFor(() => {
      const last = vi.mocked(api.listLocationSuggestions).mock.calls.at(-1)?.[0];
      expect(last).toMatchObject({ offset: 0 });
      expect(last?.sort).toBeUndefined();
    });
    expect(router.state.location.search).toContain("tab=locations");
    expect(router.state.location.search).toContain("sort=confidence");

    await user.selectOptions(select, "delta");
    await waitFor(() => expect(router.state.location.search).not.toContain("sort="));
  });
});
