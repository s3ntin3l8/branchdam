import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, MemoryRouter, RouterProvider } from "react-router";
import { describe, expect, it, vi } from "vitest";
import AuditLogPage from "./AuditLogPage";
import { api } from "../api/client";

vi.mock("../api/client", () => ({
  api: {
    listAudit: vi.fn(),
    me: vi.fn().mockResolvedValue({ isAdmin: true, kind: "user", name: "admin" }),
    listUsers: vi.fn().mockResolvedValue({
      users: [{ id: 7, username: "bob", authProvider: "local", externalUid: "bob", createdAt: 1, lastSeenAt: 1 }],
      total: 1,
    }),
  },
}));

function renderWithClient(ui: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>
  );
}

describe("AuditLogPage", () => {
  it("renders audit entries and handles details expansion", async () => {
    vi.mocked(api.listAudit).mockResolvedValueOnce({
      entries: [
        {
          id: 1,
          source: "actor_audit",
          actorKind: "user",
          actorName: "alice",
          event: "settings.updated",
          resourceType: "app_setting",
          resourceId: "metadata.autoInherit",
          detailsJson: JSON.stringify({ key: "metadata.autoInherit", value: true }),
          createdAt: 1700000000,
        },
      ],
      total: 1,
    });

    renderWithClient(<AuditLogPage />);

    await waitFor(() => {
      expect(screen.getByText("settings.updated")).toBeInTheDocument();
    });

    expect(screen.getByText("alice")).toBeInTheDocument();
    expect(screen.getByText("app_setting:")).toBeInTheDocument();
    expect(screen.getByText("metadata.autoInherit")).toBeInTheDocument();

    // Click "View Details"
    const viewDetailsBtn = screen.getByRole("button", { name: /view details/i });
    await userEvent.click(viewDetailsBtn);

    expect(screen.getByText(/Hide Details/i)).toBeInTheDocument();
  });

  it("shows a via-token chip when patName is set", async () => {
    vi.mocked(api.listAudit).mockResolvedValueOnce({
      entries: [
        {
          id: 2,
          source: "actor_audit",
          actorKind: "user",
          actorName: "alice",
          event: "edge.review_confirmed",
          authProvider: "pat",
          patId: 9,
          patName: "claude-desktop",
          createdAt: 1700000000,
        },
      ],
      total: 1,
    });

    renderWithClient(<AuditLogPage />);

    expect(await screen.findByText("via token claude-desktop")).toBeInTheDocument();
    expect(screen.getByText("alice")).toBeInTheDocument();
  });

  it("shows empty state when no entries returned", async () => {
    vi.mocked(api.listAudit).mockResolvedValueOnce({
      entries: [],
      total: 0,
    });

    renderWithClient(<AuditLogPage />);

    await waitFor(() => {
      expect(screen.getByText(/no audit entries recorded/i)).toBeInTheDocument();
    });
  });

  it("queries with event and resourceType server-side filters", async () => {
    vi.mocked(api.listAudit).mockResolvedValue({
      entries: [],
      total: 0,
    });

    renderWithClient(<AuditLogPage />);

    const eventInput = screen.getByLabelText(/filter event/i);
    await userEvent.type(eventInput, "scan.started");

    await waitFor(() => {
      expect(api.listAudit).toHaveBeenCalledWith(
        expect.objectContaining({ event: "scan.started" })
      );
    });
  });

  it("shows access restricted when user is not admin", async () => {
    vi.mocked(api.me).mockResolvedValueOnce({
      authenticated: true,
      isAdmin: false,
      kind: "user",
      name: "regular_user",
    });

    renderWithClient(<AuditLogPage />);

    await waitFor(() => {
      expect(screen.getByText(/Access Restricted/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/Administrator privileges are required/i)).toBeInTheDocument();
    expect(api.listAudit).not.toHaveBeenCalled();
  });
});

describe("AuditLogPage: filters and loading", () => {
  it("shows a loading state, not an empty log, while /me is still loading", async () => {
    let resolveMe: (v: unknown) => void = () => {};
    vi.mocked(api.me).mockImplementationOnce(() => new Promise((r) => (resolveMe = r)) as never);
    vi.mocked(api.listAudit).mockResolvedValue({ entries: [], total: 0 });
    renderWithClient(<AuditLogPage />);

    expect(screen.getByText("Loading audit log…")).toBeInTheDocument();
    expect(screen.queryByText(/no audit entries/i)).not.toBeInTheDocument();

    resolveMe({ isAdmin: true, kind: "user", name: "admin", authenticated: true });
    expect(await screen.findByText(/no audit entries recorded/i)).toBeInTheDocument();
  });

  it("sends the actor and an inclusive date range to the server", async () => {
    vi.mocked(api.listAudit).mockResolvedValue({ entries: [], total: 0 });
    renderWithClient(<AuditLogPage />);

    await screen.findByRole("option", { name: "bob" });
    fireEvent.change(screen.getByLabelText("Actor"), { target: { value: "7" } });
    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-03-01" } });
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "2026-03-02" } });

    const since = Math.floor(new Date(2026, 2, 1).getTime() / 1000);
    const until = Math.floor(new Date(2026, 2, 3).getTime() / 1000);
    await waitFor(() =>
      expect(api.listAudit).toHaveBeenLastCalledWith(
        expect.objectContaining({ actorUserId: 7, sinceUnix: since, untilUnix: until }),
      ),
    );
  });

  it("flags a reversed date range instead of querying it", async () => {
    vi.mocked(api.listAudit).mockResolvedValue({ entries: [], total: 0 });
    renderWithClient(<AuditLogPage />);
    await screen.findByText(/no audit entries recorded/i);
    vi.mocked(api.listAudit).mockClear();

    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-03-05" } });
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "2026-03-01" } });

    expect(await screen.findByRole("alert")).toHaveTextContent(/must not be before/);
    expect(api.listAudit).not.toHaveBeenCalledWith(expect.objectContaining({ untilUnix: expect.any(Number) }));
  });

  it("shows only the range alert while the range is invalid, not results for an unsent query", async () => {
    vi.mocked(api.listAudit).mockResolvedValue({
      entries: [
        {
          id: 1,
          source: "actor_audit",
          actorKind: "user",
          actorName: "alice",
          event: "settings.updated",
          resourceType: "app_setting",
          resourceId: "metadata.autoInherit",
          detailsJson: "{}",
          createdAt: 1700000000,
        },
      ],
      total: 1,
    });
    renderWithClient(<AuditLogPage />);
    await screen.findByText("settings.updated");

    // An empty result for a valid range is still reported as such.
    vi.mocked(api.listAudit).mockResolvedValue({ entries: [], total: 0 });
    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-03-05" } });
    expect(await screen.findByText("No audit entries match the specified filters.")).toBeInTheDocument();
    vi.mocked(api.listAudit).mockClear();

    fireEvent.change(screen.getByLabelText("To"), { target: { value: "2026-03-01" } });

    expect(await screen.findByRole("alert")).toHaveTextContent(/must not be before/);
    expect(screen.queryByText(/No audit entries/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Loading audit log/)).not.toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByText(/records$/)).not.toBeInTheDocument();
    expect(api.listAudit).not.toHaveBeenCalled();

    // Fixing the range brings the results back.
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "2026-03-09" } });
    expect(await screen.findByText("No audit entries match the specified filters.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("applies filters to the login stream, without the resource type", async () => {
    vi.mocked(api.listAudit).mockResolvedValue({ entries: [], total: 0 });
    renderWithClient(<AuditLogPage />);
    await screen.findByText(/no audit entries recorded/i);

    fireEvent.change(screen.getByLabelText(/filter resource type/i), { target: { value: "asset" } });
    fireEvent.change(screen.getByLabelText("Log Stream"), { target: { value: "login" } });
    expect(screen.queryByLabelText(/filter resource type/i)).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/filter event/i), { target: { value: "bad-password" } });

    await waitFor(() =>
      expect(api.listAudit).toHaveBeenLastCalledWith(
        expect.objectContaining({ type: "login", event: "bad-password", resourceType: undefined }),
      ),
    );
  });
});

describe("AuditLogPage: URL state", () => {
  function renderAt(url: string) {
    const router = createMemoryRouter([{ path: "/audit-log", element: <AuditLogPage /> }], {
      initialEntries: [url],
    });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
    return router;
  }
  const params = (router: ReturnType<typeof renderAt>) => new URLSearchParams(router.state.location.search);

  it("restores the filters and page from the URL", async () => {
    vi.mocked(api.listAudit).mockReset().mockResolvedValue({ entries: [], total: 500 });
    renderAt("/audit-log?type=login&actor=2&since=2026-01-01&page=3");

    await waitFor(() =>
      expect(api.listAudit).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "login",
          actorUserId: 2,
          sinceUnix: Math.floor(new Date(2026, 0, 1).getTime() / 1000),
          offset: 100,
        }),
      ),
    );
    expect(screen.getByLabelText("Log Stream")).toHaveValue("login");
    expect(screen.getByLabelText("Actor")).toHaveValue("2");
    expect(screen.getByLabelText("From")).toHaveValue("2026-01-01");
  });

  it("keeps a year below 100 in the request instead of reading it as 19xx", async () => {
    vi.mocked(api.listAudit).mockReset().mockResolvedValue({ entries: [], total: 0 });
    renderAt("/audit-log?since=0001-01-01");

    const midnight = new Date(0);
    midnight.setFullYear(1, 0, 1);
    midnight.setHours(0, 0, 0, 0);
    await waitFor(() =>
      expect(api.listAudit).toHaveBeenLastCalledWith(
        expect.objectContaining({ sinceUnix: Math.floor(midnight.getTime() / 1000) }),
      ),
    );
    expect(screen.getByLabelText("From")).toHaveValue("0001-01-01");
  });

  it("ignores malformed values", async () => {
    vi.mocked(api.listAudit).mockReset().mockResolvedValue({ entries: [], total: 0 });
    renderAt("/audit-log?type=nope&actor=abc&since=2026-02-31&until=yesterday&page=x");

    await screen.findByText("No audit entries recorded for this stream.");
    expect(api.listAudit).toHaveBeenLastCalledWith(
      expect.objectContaining({
        type: "activity",
        actorUserId: undefined,
        sinceUnix: undefined,
        untilUnix: undefined,
        offset: 0,
      }),
    );
  });

  it("writes filters to the URL, resetting the page, and clears all but the stream", async () => {
    vi.mocked(api.listAudit).mockReset().mockResolvedValue({ entries: [], total: 500 });
    const router = renderAt("/audit-log?type=login&page=3");
    await screen.findByRole("option", { name: "bob" });

    fireEvent.change(screen.getByLabelText("Actor"), { target: { value: "7" } });
    await waitFor(() => expect(params(router).get("actor")).toBe("7"));
    expect(params(router).has("page")).toBe(false);

    await userEvent.type(screen.getByLabelText(/filter event/i), "bad password");
    await waitFor(() => expect(params(router).get("event")).toBe("bad password"));
    expect(screen.getByLabelText(/filter event/i)).toHaveValue("bad password");

    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-01-01" } });
    await waitFor(() => expect(params(router).get("since")).toBe("2026-01-01"));

    await userEvent.click(screen.getByRole("button", { name: /clear filters/i }));
    await waitFor(() => expect(router.state.location.search).toBe("?type=login"));
    await new Promise((r) => setTimeout(r, 400));
    expect(router.state.location.search).toBe("?type=login");
    expect(screen.getByLabelText(/filter event/i)).toHaveValue("");
  });

  it("follows the URL when it changes elsewhere", async () => {
    vi.mocked(api.listAudit).mockReset().mockResolvedValue({ entries: [], total: 0 });
    const router = renderAt("/audit-log?event=scan.started");
    const input = screen.getByLabelText(/filter event/i);
    expect(input).toHaveValue("scan.started");

    await act(() => router.navigate("/audit-log"));
    expect(input).toHaveValue("");
    await act(() => router.navigate(-1));
    expect(input).toHaveValue("scan.started");
    await new Promise((r) => setTimeout(r, 400));
    expect(params(router).get("event")).toBe("scan.started");
  });

  it("steps back from a page past the end", async () => {
    vi.mocked(api.listAudit).mockReset().mockResolvedValue({ entries: [], total: 60 });
    const router = renderAt("/audit-log?page=9");
    await waitFor(() => expect(params(router).get("page")).toBe("2"));
  });
});
