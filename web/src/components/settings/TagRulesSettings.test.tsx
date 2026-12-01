import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TagRulesSettings } from "./TagRulesSettings";
import { api, ApiError } from "../../api/client";
import type { TagRule, TagRulePreview } from "../../api/types";

vi.mock("../../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      listTagRules: vi.fn(),
      createTagRule: vi.fn(),
      updateTagRule: vi.fn(),
      deleteTagRule: vi.fn(),
      previewTagRule: vi.fn(),
      previewSavedTagRule: vi.fn(),
      listTagRuleSuggestions: vi.fn(),
      runTagRuleSuggestions: vi.fn(),
      acceptTagRuleSuggestion: vi.fn(),
      me: vi.fn(),
      thumbnailUrl: (id: number) => `/api/v1/assets/${id}/thumbnail`,
    },
  };
});

function renderRules() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <TagRulesSettings />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const beachRule: TagRule = {
  id: 1,
  tag: "beach",
  prompt: "a photo of a beach",
  threshold: 0.24,
  enabled: true,
  createdByUserId: 1,
  createdAt: 1000,
  updatedAt: 1000,
};

const preview = (count: number, files: string[]): TagRulePreview => ({
  count,
  model: "ViT-B-32__openai",
  matches: files.map((fileName, i) => ({
    assetId: i + 10,
    nodeUuid: `uuid-${fileName}`,
    fileName,
    lifecycleState: "ACTIVE",
    score: 0.3 - i * 0.01,
    frameMs: 0,
  })),
});

describe("TagRulesSettings", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true } as Awaited<
      ReturnType<typeof api.me>
    >);
    vi.mocked(api.previewSavedTagRule).mockResolvedValue(preview(7, []));
    vi.mocked(api.previewTagRule).mockResolvedValue(preview(0, []));
    vi.mocked(api.listTagRuleSuggestions).mockResolvedValue({ suggestions: [] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("lists rules with tag, prompt, threshold, state and match count", async () => {
    vi.mocked(api.listTagRules).mockResolvedValue({
      rules: [beachRule, { ...beachRule, id: 2, tag: "snow", prompt: "snowy mountains", threshold: 0.3, enabled: false }],
    });
    renderRules();

    const list = await screen.findByRole("list", { name: "Tag rules" });
    expect(within(list).getByText("beach")).toBeInTheDocument();
    expect(within(list).getByText("“a photo of a beach”")).toBeInTheDocument();
    expect(within(list).getByText("≥ 0.24")).toBeInTheDocument();
    expect(within(list).getByText("Enabled")).toBeInTheDocument();
    expect(within(list).getByText("Disabled")).toBeInTheDocument();
    await waitFor(() => expect(within(list).getAllByText("7 matches")).toHaveLength(2));
    expect(api.previewSavedTagRule).toHaveBeenCalledWith(1);
    expect(api.previewSavedTagRule).toHaveBeenCalledWith(2);
  });

  it("shows a non-admin the rules without edit controls or scoring requests", async () => {
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false } as Awaited<
      ReturnType<typeof api.me>
    >);
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [beachRule] });
    renderRules();

    expect(await screen.findByText("“a photo of a beach”")).toBeInTheDocument();
    await waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "Add rule" })).not.toBeInTheDocument();
    expect(screen.getByText(/Only admins can edit rules/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit rule beach (threshold 0.24)" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete rule beach (threshold 0.24)" })).not.toBeInTheDocument();
    expect(api.previewSavedTagRule).not.toHaveBeenCalled();
  });

  it("shows a dash when a rule's count cannot be scored", async () => {
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [beachRule] });
    vi.mocked(api.previewSavedTagRule).mockRejectedValue(new ApiError(503, "smart search is off"));
    renderRules();

    expect(await screen.findByText("— matches")).toHaveAttribute("title", "smart search is off");
  });

  it("validates and creates a rule", async () => {
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [] });
    vi.mocked(api.createTagRule).mockResolvedValue(beachRule);
    renderRules();

    await screen.findByText("No tag rules yet.");
    await userEvent.click(await screen.findByRole("button", { name: "Add rule" }));
    await userEvent.click(screen.getByRole("button", { name: "Create rule" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Tag is required.");

    await userEvent.type(screen.getByLabelText("Tag"), "beach");
    await userEvent.type(screen.getByLabelText("Prompt"), "a photo of a beach");
    fireEvent.change(screen.getByLabelText(/Threshold/), { target: { value: "0.27" } });
    await userEvent.click(screen.getByRole("button", { name: "Create rule" }));

    await waitFor(() =>
      expect(api.createTagRule).toHaveBeenCalledWith({
        tag: "beach",
        prompt: "a photo of a beach",
        threshold: 0.27,
        enabled: true,
      }),
    );
    await waitFor(() => expect(screen.queryByRole("button", { name: "Create rule" })).not.toBeInTheDocument());
  });

  it("shows a server error on create and keeps the form open", async () => {
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [] });
    vi.mocked(api.createTagRule).mockRejectedValue(new ApiError(403, "tag rules are managed by a person"));
    renderRules();

    await userEvent.click(await screen.findByRole("button", { name: "Add rule" }));
    await userEvent.type(screen.getByLabelText("Tag"), "beach");
    await userEvent.type(screen.getByLabelText("Prompt"), "a beach");
    await userEvent.click(screen.getByRole("button", { name: "Create rule" }));

    expect(await screen.findByText("tag rules are managed by a person")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create rule" })).toBeInTheDocument();
  });

  it("edits a rule, keeping its values and toggling enabled", async () => {
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [beachRule] });
    vi.mocked(api.updateTagRule).mockResolvedValue({ ...beachRule, enabled: false });
    renderRules();

    await userEvent.click(await screen.findByRole("button", { name: "Edit rule beach (threshold 0.24)" }));
    expect(screen.getByLabelText("Tag")).toHaveValue("beach");
    expect(screen.getByLabelText("Prompt")).toHaveValue("a photo of a beach");
    expect(screen.getByLabelText(/Threshold/)).toHaveValue("0.24");

    await userEvent.clear(screen.getByLabelText("Prompt"));
    await userEvent.type(screen.getByLabelText("Prompt"), "a sandy beach");
    await userEvent.click(screen.getByLabelText("Enabled"));
    await userEvent.click(screen.getByRole("button", { name: "Save rule" }));

    await waitFor(() =>
      expect(api.updateTagRule).toHaveBeenCalledWith(1, {
        tag: "beach",
        prompt: "a sandy beach",
        threshold: 0.24,
        enabled: false,
      }),
    );
    await waitFor(() => expect(screen.queryByRole("button", { name: "Save rule" })).not.toBeInTheDocument());
  });

  it("deletes a rule only after confirming", async () => {
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [beachRule] });
    vi.mocked(api.deleteTagRule).mockResolvedValue({ ok: true });
    renderRules();

    await userEvent.click(await screen.findByRole("button", { name: "Delete rule beach (threshold 0.24)" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Delete the rule for beach?");

    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.deleteTagRule).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Delete rule beach (threshold 0.24)" }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(api.deleteTagRule).toHaveBeenCalledWith(1));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("debounces the live preview and shows the match grid", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [] });
    const scored = preview(23, ["DSC01101.ARW", "DSC01102.ARW"]);
    scored.matches[1].lifecycleState = "TRASHED";
    vi.mocked(api.previewTagRule).mockResolvedValue(scored);
    renderRules();

    await user.click(await screen.findByRole("button", { name: "Add rule" }));
    expect(screen.getByText("Type a prompt to preview which assets it would tag.")).toBeInTheDocument();

    // A burst of keystrokes and slider steps inside the debounce window is
    // one request, made with the values it settled on.
    await user.type(screen.getByLabelText("Prompt"), "beach");
    fireEvent.change(screen.getByLabelText(/Threshold/), { target: { value: "0.2" } });
    fireEvent.change(screen.getByLabelText(/Threshold/), { target: { value: "0.22" } });
    expect(api.previewTagRule).not.toHaveBeenCalled();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(400);
    });
    await waitFor(() => expect(api.previewTagRule).toHaveBeenCalledTimes(1));
    expect(api.previewTagRule).toHaveBeenCalledWith({ prompt: "beach", threshold: 0.22 });

    const grid = await screen.findByRole("list", { name: "Preview matches" });
    expect(within(grid).getByText("DSC01101.ARW")).toBeInTheDocument();
    expect(within(grid).getByText("0.300")).toBeInTheDocument();
    const links = within(grid).getAllByRole("link");
    expect(links[0]).toHaveAttribute("href", "/assets/10");
    // A new tab, so the unsaved prompt and threshold survive following a match.
    expect(links[0]).toHaveAttribute("target", "_blank");
    expect(within(links[0]).queryByText("trashed")).not.toBeInTheDocument();
    expect(within(links[1]).getByText("trashed")).toBeInTheDocument();
    expect(screen.getByText(/23 assets would be tagged/)).toHaveTextContent("(best 2 shown)");

    // Moving the slider again re-scores once it settles.
    fireEvent.change(screen.getByLabelText(/Threshold/), { target: { value: "0.3" } });
    expect(api.previewTagRule).toHaveBeenCalledTimes(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(400);
    });
    await waitFor(() => expect(api.previewTagRule).toHaveBeenCalledTimes(2));
    expect(api.previewTagRule).toHaveBeenLastCalledWith({ prompt: "beach", threshold: 0.3 });
  });

  it("shows why a preview failed", async () => {
    vi.mocked(api.listTagRules).mockResolvedValue({ rules: [beachRule] });
    vi.mocked(api.previewTagRule).mockRejectedValue(new ApiError(503, "smart search is off"));
    renderRules();

    await userEvent.click(await screen.findByRole("button", { name: "Edit rule beach (threshold 0.24)" }));
    expect(await screen.findByText("Preview failed: smart search is off", {}, { timeout: 2000 })).toBeInTheDocument();
  });
});
