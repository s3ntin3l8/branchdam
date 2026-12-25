import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { settingsRoute } from "../router";
import { ThemeProvider } from "../components/theme/ThemeProvider";
import { api } from "../api/client";
import type { LLMStatus, SettingsField, SettingsResponse } from "../api/types";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      config: vi.fn().mockResolvedValue({ version: "v1" }),
      getSettings: vi.fn(),
      immichPeopleStatus: vi.fn().mockResolvedValue({ configured: false, running: false, lastStartedAt: 0, lastFinishedAt: 0, lastError: "", imported: 0, unmatched: 0 }),
      putSettings: vi.fn(),
      me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true }),
      listPlaces: vi.fn().mockResolvedValue({ places: [] }),
      getCameras: vi.fn().mockResolvedValue({ cameras: [] }),
      listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
      listTagRules: vi.fn().mockResolvedValue({ rules: [] }),
      listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
      getRepathStatus: vi.fn().mockResolvedValue({ running: false, total: 0, moved: 0, skipped: 0, skippedItems: [] }),
      getLLMStatus: vi.fn(),
      testLLMConnection: vi.fn(),
      getLLMModels: vi.fn(),
    },
  };
});

function field(overrides: Partial<SettingsField>): SettingsField {
  return {
    key: "llm.enabled",
    type: "bool",
    label: "Enable LLM",
    group: "LLM",
    value: true,
    source: "override",
    applyMode: "live",
    secret: false,
    editable: true,
    ...overrides,
  };
}

function settings(): SettingsResponse {
  return {
    fields: [
      field({}),
      field({ key: "llm.baseUrl", type: "string", label: "LLM Endpoint URL", value: "http://ollama:11434" }),
      field({ key: "llm.model", type: "string", label: "LLM Model", value: "qwen2.5:7b" }),
      field({ key: "llm.apiKey", type: "string", label: "LLM API Key", value: undefined, secret: true, hasValue: true }),
      field({ key: "llm.summaries.enabled", label: "Transcript Summaries", value: false, source: "config" }),
    ],
    pendingRestart: [],
    secretsAvailable: true,
  };
}

const status: LLMStatus = {
  enabled: true, summariesEnabled: true, configured: true, reachable: true, model: "qwen2.5:7b",
  host: "ollama:11434", privateEndpoint: true, summarized: 4, backlog: 2, failed: 1,
};

function renderPage() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter([settingsRoute], { initialEntries: ["/settings/llm"] });
  return render(
    <ThemeProvider>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </ThemeProvider>,
  );
}

// The model select is a disabled "Loading models…" one until the list lands.
async function loadedModelSelect(): Promise<HTMLElement> {
  await waitFor(() => expect(screen.getByRole("combobox", { name: /LLM Model/ })).not.toBeDisabled());
  return screen.getByRole("combobox", { name: /LLM Model/ });
}

describe("SettingsPage: LLM group", () => {
  beforeEach(() => {
    vi.mocked(api.getSettings).mockResolvedValue(settings());
    vi.mocked(api.putSettings).mockResolvedValue(settings());
    vi.mocked(api.getLLMStatus).mockResolvedValue(status);
    vi.mocked(api.getLLMModels).mockResolvedValue({ models: ["qwen2.5:7b", "llama3.1:8b"] });
  });

  it("renders the fields, masks the key and saves an edited URL", async () => {
    const user = userEvent.setup();
    renderPage();

    const url = await screen.findByDisplayValue("http://ollama:11434");
    expect(await loadedModelSelect()).toHaveValue("qwen2.5:7b");
    expect(screen.getByText("Transcript Summaries")).toBeInTheDocument();
    const key = screen.getByPlaceholderText("Set -- enter a new value to replace");
    expect(key).toHaveAttribute("type", "password");
    expect(key).toHaveValue("");

    await user.clear(url);
    await user.type(url, "http://gpu-box.local:8000");
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({ set: { "llm.baseUrl": "http://gpu-box.local:8000" } });
    });
  });

  it("shows which data leaves and to which host, without a warning for a private host", async () => {
    renderPage();
    const card = await screen.findByRole("region", { name: "LLM status" });
    expect(await within(card).findByText("ollama:11434", { selector: "dd" })).toBeInTheDocument();
    expect(within(card).getByText("Transcript text with segment times, and the file name")).toBeInTheDocument();
    expect(within(card).getByText("4 summarized · 2 to do · 1 failed")).toBeInTheDocument();
    expect(within(card).queryByText(/is not on a private network/)).not.toBeInTheDocument();
  });

  it("warns when the endpoint is not on a private network", async () => {
    vi.mocked(api.getLLMStatus).mockResolvedValue({ ...status, host: "api.example.com", privateEndpoint: false });
    renderPage();
    const card = await screen.findByRole("region", { name: "LLM status" });
    expect(await within(card).findByText(/is not on a private network/)).toBeInTheDocument();
  });

  it("reports Test connection success and failure", async () => {
    const user = userEvent.setup();
    vi.mocked(api.testLLMConnection)
      .mockResolvedValueOnce({ ok: true })
      .mockResolvedValueOnce({ ok: false, error: "llm endpoint unavailable: models status 401" });
    renderPage();
    const card = await screen.findByRole("region", { name: "LLM status" });
    const button = await within(card).findByRole("button", { name: "Test connection" });

    await user.click(button);
    expect(await within(card).findByText("Connection OK")).toBeInTheDocument();

    await user.click(within(card).getByRole("button", { name: "Test connection" }));
    expect(await within(card).findByRole("alert")).toHaveTextContent("Connection failed: llm endpoint unavailable: models status 401");
  });

  it("disables Test connection while the LLM is off", async () => {
    vi.mocked(api.getLLMStatus).mockResolvedValue({ ...status, enabled: false, reachable: false });
    renderPage();
    const card = await screen.findByRole("region", { name: "LLM status" });
    expect(await within(card).findByRole("button", { name: "Test connection" })).toBeDisabled();
    expect(within(card).getByText("Not checked (LLM is off)")).toBeInTheDocument();
  });

  it("lists the endpoint's models and saves a pick", async () => {
    const user = userEvent.setup();
    renderPage();
    const select = await loadedModelSelect();
    expect(within(select).getAllByRole("option").map((o) => o.textContent)).toEqual([
      "qwen2.5:7b",
      "llama3.1:8b",
      "Other…",
    ]);
    await user.selectOptions(select, "llama3.1:8b");
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({ set: { "llm.model": "llama3.1:8b" } });
    });
  });

  it("keeps a saved model the server does not list selected", async () => {
    vi.mocked(api.getLLMModels).mockResolvedValue({ models: ["llama3.1:8b"] });
    renderPage();
    const select = await loadedModelSelect();
    expect(select).toHaveValue("qwen2.5:7b");
    expect(within(select).getByRole("option", { name: "qwen2.5:7b (not offered by the server)" })).toBeInTheDocument();
  });

  it("falls back to the text input with a hint when the list is unavailable", async () => {
    vi.mocked(api.getLLMModels).mockResolvedValue({ models: [], error: "Enable the LLM first." });
    renderPage();
    expect(await screen.findByText("Model list unavailable: Enable the LLM first.")).toBeInTheDocument();
    expect(screen.getByDisplayValue("qwen2.5:7b").tagName).toBe("INPUT");
  });

  it("refetches the model list after saving the endpoint URL", async () => {
    const user = userEvent.setup();
    renderPage();
    const url = await screen.findByDisplayValue("http://ollama:11434");
    await loadedModelSelect();
    expect(api.getLLMModels).toHaveBeenCalledTimes(1);
    await user.clear(url);
    await user.type(url, "http://gpu-box.local:8000");
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.getLLMModels).toHaveBeenCalledTimes(2));
  });

  it("lets Other… enter a model name the server does not list", async () => {
    const user = userEvent.setup();
    renderPage();
    const select = await loadedModelSelect();
    await user.selectOptions(select, "Other…");
    const custom = await screen.findByLabelText("Custom model name");
    await user.clear(custom);
    await user.type(custom, "my-private-model");
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.putSettings).toHaveBeenCalledWith(
        expect.objectContaining({ set: expect.objectContaining({ "llm.model": "my-private-model" }) }),
      ),
    );
  });

  it("refetches the model list after reverting the endpoint URL", async () => {
    const user = userEvent.setup();
    renderPage();
    await loadedModelSelect();
    expect(api.getLLMModels).toHaveBeenCalledTimes(1);
    const row = screen.getByText("LLM Endpoint URL").closest("div");
    const revert = within(row!.parentElement as HTMLElement).queryByRole("button", { name: /revert|reset/i });
    expect(revert).not.toBeNull();
    await user.click(revert!);
    await waitFor(() => expect(api.putSettings).toHaveBeenCalledWith(expect.objectContaining({ unset: ["llm.baseUrl"] })));
    await waitFor(() => expect(api.getLLMModels).toHaveBeenCalledTimes(2));
  });
});
