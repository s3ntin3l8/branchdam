import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ImmichPeopleCard } from "./ImmichPeopleCard";
import { api, ApiError } from "../../api/client";
import type { ImmichPeopleStatus } from "../../api/types";

vi.mock("../../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: { me: vi.fn(), immichPeopleStatus: vi.fn(), syncImmichPeople: vi.fn() },
  };
});

const NEVER: ImmichPeopleStatus = {
  configured: true,
  running: false,
  lastStartedAt: 0,
  lastFinishedAt: 0,
  lastError: "",
  imported: 0,
  unmatched: 0,
};

function renderCard(status: ImmichPeopleStatus = NEVER, isAdmin = true) {
  vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin } as Awaited<ReturnType<typeof api.me>>);
  vi.mocked(api.immichPeopleStatus).mockResolvedValue(status);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <ImmichPeopleCard />
    </QueryClientProvider>,
  );
}

const button = () => screen.getByRole("button", { name: "Sync people now" });

describe("ImmichPeopleCard", () => {
  beforeEach(() => vi.clearAllMocks());

  it("shows the never-synced state", async () => {
    renderCard();
    expect(await screen.findByText("Never synced")).toBeInTheDocument();
    expect(button()).toBeEnabled();
  });

  it("shows the last result", async () => {
    renderCard({ ...NEVER, lastStartedAt: 1_700_000_000, lastFinishedAt: 1_700_000_100, imported: 3, unmatched: 2 });
    expect(await screen.findByText(/^Last synced .*: 3 people, 2 unmatched$/)).toBeInTheDocument();
  });

  it("shows the error in the error style", async () => {
    renderCard({ ...NEVER, lastFinishedAt: 1_700_000_100, lastError: "immich: status 401" });
    expect(await screen.findByText("immich: status 401")).toHaveClass("text-red-400");
  });

  it("disables the button while running", async () => {
    renderCard({ ...NEVER, running: true });
    expect(await screen.findByText("Sync running…")).toBeInTheDocument();
    expect(button()).toBeDisabled();
  });

  it("disables the button when Immich is not configured", async () => {
    renderCard({ ...NEVER, configured: false });
    expect(await screen.findByText("Immich is not configured")).toBeInTheDocument();
    expect(button()).toBeDisabled();
  });

  it("syncs once and re-fetches the status", async () => {
    vi.mocked(api.syncImmichPeople).mockResolvedValue({ ok: true });
    renderCard();
    await screen.findByText("Never synced");
    await userEvent.click(button());
    expect(api.syncImmichPeople).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(api.immichPeopleStatus).toHaveBeenCalledTimes(2));
  });

  it("reports a 503 as not configured", async () => {
    vi.mocked(api.syncImmichPeople).mockRejectedValue(new ApiError(503, "shutting down"));
    renderCard();
    await screen.findByText("Never synced");
    await userEvent.click(button());
    expect(await screen.findByRole("alert")).toHaveTextContent("Immich is not configured");
  });

  it("renders nothing for a non-admin", async () => {
    renderCard(NEVER, false);
    await waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(screen.queryByText("Immich people")).not.toBeInTheDocument();
    expect(api.immichPeopleStatus).not.toHaveBeenCalled();
  });
});
