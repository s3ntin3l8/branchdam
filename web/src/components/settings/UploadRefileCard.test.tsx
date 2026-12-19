import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import UploadRefileCard from "./UploadRefileCard";
import { api } from "../../api/client";
import type { UploadRefileResponse } from "../../api/types";

vi.mock("../../api/client", () => ({ api: { uploadRefile: vi.fn() } }));

const dry: UploadRefileResponse = {
  applied: false,
  items: [
    {
      nodeId: 1,
      fileName: "IMG-20260812-WA0001.jpg",
      redated: true,
      oldCapturedAtUnix: 1797584400,
      newCapturedAtUnix: 1786536000,
      moves: [{ nodeId: 1, from: "2026/2026-12-18_x/IMG-20260812-WA0001.jpg", to: "2026/2026-08-12_x/IMG-20260812-WA0001.jpg" }],
    },
  ],
  skipped: [{ nodeId: 2, fileName: "holiday.jpg", reason: "no date in file name" }],
  skippedTotal: 1,
  redated: 0,
  moved: 0,
  failed: [],
  more: false,
};

function renderCard() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <UploadRefileCard />
    </QueryClientProvider>,
  );
}

describe("UploadRefileCard", () => {
  beforeEach(() => vi.mocked(api.uploadRefile).mockReset());

  it("does nothing until asked, then lists a dry run without applying", async () => {
    vi.mocked(api.uploadRefile).mockResolvedValue(dry);
    renderCard();
    expect(api.uploadRefile).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Dry run" }));
    expect(await screen.findByText(/2026\/2026-08-12_x\/IMG-20260812-WA0001\.jpg/)).toBeInTheDocument();
    expect(screen.getByText(/no date in file name/)).toBeInTheDocument();
    expect(api.uploadRefile).toHaveBeenCalledWith({ apply: false });
  });

  it("applies after confirmation", async () => {
    vi.mocked(api.uploadRefile).mockResolvedValueOnce(dry);
    renderCard();
    await userEvent.click(screen.getByRole("button", { name: "Dry run" }));
    await screen.findByText(/Dry run: 1 upload/);

    vi.mocked(api.uploadRefile).mockResolvedValueOnce({ ...dry, applied: true, redated: 1, moved: 1 });
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(screen.getAllByRole("button", { name: "Apply" }).find((b) => dialog.contains(b))!);
    await waitFor(() => expect(api.uploadRefile).toHaveBeenLastCalledWith({ apply: true }));
    expect(await screen.findByText(/Re-dated 1 upload, moved 1 file/)).toBeInTheDocument();
  });
});
