import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import ThumbnailLutsCard from "./ThumbnailLutsCard";
import { api, ApiError } from "../../api/client";

vi.mock("../../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      listSettingsLUTs: vi.fn(),
      uploadSettingsLUT: vi.fn(),
      deleteSettingsLUT: vi.fn(),
    },
  };
});

function renderCard() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ThumbnailLutsCard />
    </QueryClientProvider>,
  );
}

describe("ThumbnailLutsCard", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("shows Upload button and DJI help text when no LUT is configured", async () => {
    vi.mocked(api.listSettingsLUTs).mockResolvedValue({
      luts: [{ profile: "dlog_m", label: "D-Log M", camera: "", configured: false }],
      footage: [],
    });

    renderCard();

    expect(await screen.findByText("D-Log M LUT")).toBeInTheDocument();
    expect(screen.getByText("No LUT uploaded")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Upload" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove" })).not.toBeInTheDocument();
    expect(screen.getByText(/never to the original file/i)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /DJI Downloads/i })).toHaveAttribute(
      "href",
      "https://www.dji.com/mobile/downloads/softwares/dlog-m-to-rec709-lut",
    );
  });

  it("shows filename, size, Replace and Remove when configured", async () => {
    vi.mocked(api.listSettingsLUTs).mockResolvedValue({
      luts: [
        {
          profile: "dlog_m",
          label: "D-Log M",
          camera: "",
          configured: true,
          fileName: "dlog_m.cube",
          sizeBytes: 2048,
        },
      ],
      footage: [],
    });
    vi.mocked(api.deleteSettingsLUT).mockResolvedValue({
      profile: "dlog_m",
      label: "D-Log M",
      camera: "",
      configured: false,
    });

    renderCard();

    expect(await screen.findByText("dlog_m.cube · 2.0 KB")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Replace" })).toBeInTheDocument();
    const removeBtn = screen.getByRole("button", { name: "Remove" });
    fireEvent.click(removeBtn);

    await waitFor(() => {
      expect(api.deleteSettingsLUT).toHaveBeenCalledWith("dlog_m");
    });
  });

  it("displays validation error from upload", async () => {
    vi.mocked(api.listSettingsLUTs).mockResolvedValue({
      luts: [{ profile: "dlog_m", label: "D-Log M", camera: "", configured: false }],
      footage: [],
    });
    vi.mocked(api.uploadSettingsLUT).mockRejectedValue(new ApiError(422, "thumbs: invalid .cube LUT: missing LUT_3D_SIZE"));

    renderCard();
    await screen.findByText("D-Log M LUT");

    const input = screen.getByLabelText("Select D-Log M LUT file");
    const file = new File(["bad"], "bad.cube", { type: "text/plain" });
    fireEvent.change(input, { target: { files: [file] } });

    expect(await screen.findByRole("alert")).toHaveTextContent("missing LUT_3D_SIZE");
  });
});
