import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DISMISSED_SUGGESTIONS_STORAGE_KEY, TagRuleSuggestionsPanel } from "./TagRulesSettings";
import { api, ApiError } from "../../api/client";
import type { TagRule, TagRuleSuggestions } from "../../api/types";

vi.mock("../../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      listTagRuleSuggestions: vi.fn(),
      runTagRuleSuggestions: vi.fn(),
      acceptTagRuleSuggestion: vi.fn(),
      thumbnailUrl: (id: number) => `/api/v1/assets/${id}/thumbnail`,
    },
  };
});

function renderPanel() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <TagRuleSuggestionsPanel />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const completed: TagRuleSuggestions = {
  suggestions: [
    { prompt: "beach", tagName: "strand", matchCount: 30, sampleNodeIds: [9, 8, 7, 6, 5] },
    { prompt: "aerial shot", tagName: "luftaufnahme", matchCount: 12, sampleNodeIds: [4] },
  ],
  job: {
    id: 3,
    kind: "TAG_SUGGESTIONS",
    state: "COMPLETED",
    filesSeen: 348,
    filesHashed: 0,
    filesDuplicate: 0,
    filesFailed: 0,
    edgesCreated: 0,
  },
};

describe("TagRuleSuggestionsPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
  });

  it("lists suggestions with match counts and sample thumbnails", async () => {
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValue(completed);
    renderPanel();
    const list = await screen.findByRole("list", { name: "Tag rule suggestions" });
    const rows = within(list).getAllByRole("button", { name: /^Accept suggestion/ });
    expect(rows).toHaveLength(2);
    expect(screen.getByText("strand")).toBeInTheDocument();
    expect(screen.getByText("30 matches")).toBeInTheDocument();
    expect(screen.getByText("Last run scored 348 prompts.")).toBeInTheDocument();
    const samples = screen.getByRole("list", { name: "Samples for strand" });
    expect(within(samples).getAllByRole("img")).toHaveLength(5);
    expect(within(samples).getAllByRole("link")[0]).toHaveAttribute("href", "/assets/9");
  });

  it("accepts a suggestion as a disabled rule", async () => {
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValue(completed);
    vi.mocked(api.acceptTagRuleSuggestion).mockResolvedValue({
      id: 7,
      tag: "luftaufnahme",
      prompt: "aerial shot",
      threshold: 0.24,
      enabled: false,
      createdByUserId: 1,
      createdAt: 0,
      updatedAt: 0,
    } satisfies TagRule);
    renderPanel();
    await userEvent.click(
      await screen.findByRole("button", { name: "Accept suggestion luftaufnahme (aerial shot)" }),
    );
    expect(api.acceptTagRuleSuggestion).toHaveBeenCalledWith("aerial shot");
    expect(await screen.findByRole("status")).toHaveTextContent("Added a disabled rule for “luftaufnahme”");
  });

  it("shows an accept error", async () => {
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValue(completed);
    vi.mocked(api.acceptTagRuleSuggestion).mockRejectedValue(new ApiError(409, "a tag rule already uses this prompt"));
    renderPanel();
    await userEvent.click(await screen.findByRole("button", { name: "Accept suggestion strand (beach)" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Accept failed");
  });

  it("remembers dismissed suggestions and can show them again", async () => {
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValue(completed);
    const { unmount } = renderPanel();
    await userEvent.click(await screen.findByRole("button", { name: "Dismiss suggestion strand (beach)" }));
    expect(screen.queryByText("strand")).not.toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem(DISMISSED_SUGGESTIONS_STORAGE_KEY) ?? "[]")).toEqual(["beach"]);
    unmount();

    // A fresh mount still hides it.
    renderPanel();
    await screen.findByText("luftaufnahme");
    expect(screen.queryByText("strand")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Show 1 dismissed suggestion" }));
    expect(screen.getByText("strand")).toBeInTheDocument();
  });

  it("starts a job and disables the button while it runs", async () => {
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValueOnce({ suggestions: [] });
    vi.mocked(api.runTagRuleSuggestions).mockResolvedValue({ jobId: 4 });
    renderPanel();
    const button = await screen.findByRole("button", { name: "Find suggestions" });
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValue({
      suggestions: [],
      job: { ...completed.job!, id: 4, state: "RUNNING" },
    });
    await userEvent.click(button);
    expect(api.runTagRuleSuggestions).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.getByRole("button", { name: "Finding suggestions…" })).toBeDisabled());
    expect(screen.getByText("Scoring the vocabulary against your library…")).toBeInTheDocument();
  });

  it("shows why a run could not start", async () => {
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValue({ suggestions: [] });
    vi.mocked(api.runTagRuleSuggestions).mockRejectedValue(new ApiError(503, "smart search is off"));
    renderPanel();
    await userEvent.click(await screen.findByRole("button", { name: "Find suggestions" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not start");
  });
});
