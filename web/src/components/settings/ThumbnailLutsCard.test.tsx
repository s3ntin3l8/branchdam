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
      luts: [
        { profile: "dlog_m", label: "D-Log M", camera: "", configured: false },
      ],
      footage: [],
    });

    renderCard();

    expect(await screen.findByText("D-Log M LUT")).toBeInTheDocument();
    expect(screen.getByText("No LUT uploaded")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Upload" })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Remove" }),
    ).not.toBeInTheDocument();
    expect(screen.getByText(/never to the original file/i)).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: /DJI Downloads/i }),
    ).toHaveAttribute(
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
      expect(api.deleteSettingsLUT).toHaveBeenCalledWith("dlog_m", "");
    });
  });

  it("displays validation error from upload", async () => {
    vi.mocked(api.listSettingsLUTs).mockResolvedValue({
      luts: [
        { profile: "dlog_m", label: "D-Log M", camera: "", configured: false },
      ],
      footage: [],
    });
    vi.mocked(api.uploadSettingsLUT).mockRejectedValue(
      new ApiError(422, "thumbs: invalid .cube LUT: missing LUT_3D_SIZE"),
    );

    renderCard();
    await screen.findByText("D-Log M LUT");

    const input = screen.getByLabelText("Select D-Log M LUT file");
    const file = new File(["bad"], "bad.cube", { type: "text/plain" });
    fireEvent.change(input, { target: { files: [file] } });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "missing LUT_3D_SIZE",
    );
  });

  const cameraList = () => {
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
        {
          profile: "dlog_m",
          label: "D-Log M",
          camera: "Osmo Pocket 3",
          configured: true,
          fileName: "pocket3.cube",
          sizeBytes: 1024,
          updatedAt: 1789862400,
        },
        {
          profile: "dlog_m",
          label: "D-Log M",
          camera: "Old Cam",
          configured: true,
          fileName: "old.cube",
          sizeBytes: 1024,
        },
      ],
      footage: [
        {
          profile: "dlog_m",
          cameras: [
            { camera: "Mavic 3", count: 1, configured: false },
            { camera: "Old Cam", count: 0, configured: true },
            { camera: "Osmo Pocket 3", count: 4, configured: true },
          ],
        },
      ],
    });
  };

  it("renders the default row and a row per camera from the list", async () => {
    cameraList();
    renderCard();

    expect(await screen.findByText("D-Log M LUT")).toBeInTheDocument();
    const pocket = screen.getByTestId("lut-row-dlog_m\u0000Osmo Pocket 3");
    expect(pocket).toHaveTextContent("Osmo Pocket 3");
    expect(pocket).toHaveTextContent("4 clips");
    expect(pocket).toHaveTextContent("pocket3.cube · 2026-09-20");
    const mavic = screen.getByTestId("lut-row-dlog_m\u0000Mavic 3");
    expect(mavic).toHaveTextContent("1 clip");
    expect(mavic).toHaveTextContent("Uses default");
    expect(
      screen.getByRole("button", { name: "Upload LUT for D-Log M on Mavic 3" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", {
        name: "Replace LUT for D-Log M on Osmo Pocket 3",
      }),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Renaming a camera under Camera names detaches its LUT/),
    ).toBeInTheDocument();
  });

  it("marks a camera LUT without footage as unused", async () => {
    cameraList();
    renderCard();
    await screen.findByText("D-Log M LUT");

    const old = screen.getByTestId("lut-row-dlog_m\u0000Old Cam");
    expect(old).toHaveTextContent("Unused");
    expect(old).toHaveTextContent("No footage");
    expect(
      screen.getByTestId("lut-row-dlog_m\u0000Osmo Pocket 3"),
    ).not.toHaveTextContent("Unused");
  });

  it("uploads a camera LUT with that camera", async () => {
    cameraList();
    vi.mocked(api.uploadSettingsLUT).mockResolvedValue({
      profile: "dlog_m",
      label: "D-Log M",
      camera: "Mavic 3",
      configured: true,
    });
    renderCard();
    await screen.findByText("D-Log M LUT");

    const file = new File(["x"], "mavic.cube", { type: "text/plain" });
    fireEvent.change(
      screen.getByLabelText("Select D-Log M LUT file for Mavic 3"),
      { target: { files: [file] } },
    );

    await waitFor(() => {
      expect(api.uploadSettingsLUT).toHaveBeenCalledWith(
        "dlog_m",
        file,
        "Mavic 3",
      );
    });
  });

  it("removes a camera LUT with that camera and says it falls back to the default", async () => {
    cameraList();
    vi.mocked(api.deleteSettingsLUT).mockResolvedValue({
      profile: "dlog_m",
      label: "D-Log M",
      camera: "Osmo Pocket 3",
      configured: false,
    });
    renderCard();
    await screen.findByText("D-Log M LUT");

    const remove = screen.getByRole("button", {
      name: "Remove LUT for D-Log M on Osmo Pocket 3; the camera falls back to the default LUT",
    });
    fireEvent.click(remove);

    await waitFor(() => {
      expect(api.deleteSettingsLUT).toHaveBeenCalledWith(
        "dlog_m",
        "Osmo Pocket 3",
      );
    });
  });

  it("shows a camera upload error on its own row", async () => {
    cameraList();
    vi.mocked(api.uploadSettingsLUT).mockRejectedValue(
      new ApiError(422, "thumbs: invalid .cube LUT"),
    );
    renderCard();
    await screen.findByText("D-Log M LUT");

    const file = new File(["bad"], "bad.cube", { type: "text/plain" });
    fireEvent.change(
      screen.getByLabelText("Select D-Log M LUT file for Mavic 3"),
      { target: { files: [file] } },
    );

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("invalid .cube LUT");
    expect(screen.getByTestId("lut-row-dlog_m\u0000Mavic 3")).toContainElement(
      alert,
    );
    expect(
      screen.getByTestId("lut-row-dlog_m\u0000Osmo Pocket 3"),
    ).not.toContainElement(alert);
  });
});
