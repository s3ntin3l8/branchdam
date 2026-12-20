import { fireEvent, render as renderPlain, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import type { AssetDetail, Me } from "../api/types";
import AssetCaptureTime from "./AssetCaptureTime";

vi.mock("../api/client", () => ({
  api: { me: vi.fn(), setCaptureTime: vi.fn(), resetCaptureTime: vi.fn() },
}));

const person: Me = { kind: "user", name: "alice", authenticated: true, isAdmin: false } as Me;

function render(ui: ReactElement) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return renderPlain(<QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  vi.mocked(api.me).mockReset().mockResolvedValue(person);
  vi.mocked(api.setCaptureTime).mockReset();
  vi.mocked(api.resetCaptureTime).mockReset();
});

const asset: AssetDetail = {
  id: 7,
  nodeUuid: "uuid-7",
  filePath: "/archive/clip.mp4",
  fileName: "clip.mp4",
  fileExt: "mp4",
  sizeBytes: 1024,
  indexingStatus: "INDEXED_FULL",
  graphStatus: "LINKED",
  lifecycleState: "ACTIVE",
  storageLocationId: 1,
  thumbState: "READY",
  orphanedCompanion: false,
  capturedAtUnix: 1_760_000_000,
  duplicateCopies: [],
  metadataConflicts: [],
  catalogEdits: [],
};

describe("AssetCaptureTime", () => {
  it("labels the corrected QuickTime end-of-recording source", () => {
    render(<AssetCaptureTime asset={{ ...asset, captureTimeSource: "quicktime_utc_end" }} />);

    expect(screen.getByText("QuickTime UTC (end of recording, corrected)")).toBeVisible();
  });

  it.each([
    ["client", "Time sent by the uploading device"],
    ["filename", "Date in the file name"],
    ["upload_time", "Upload time (no capture time found)"],
  ])("labels the upload fallback source %s", (captureTimeSource, label) => {
    render(<AssetCaptureTime asset={{ ...asset, captureTimeSource }} />);

    expect(screen.getByText(label)).toBeVisible();
  });

  it.each([
    ["gps", "from GPS"],
    ["camera", "from camera setting"],
    ["neighbours", "from nearby geotagged files"],
    ["default", "default time zone"],
  ])("shows the zone chosen by %s for local camera time", (captureTzSource, label) => {
    render(<AssetCaptureTime asset={{
      ...asset, captureTimeSource: "exif_local", captureTz: "Europe/Berlin", captureTzSource,
    }} />);

    expect(screen.getByText(`Camera local time · Europe/Berlin, ${label}`)).toBeVisible();
  });

  it("shows only the source label for camera time with a zone", () => {
    render(<AssetCaptureTime asset={{
      ...asset, captureTimeSource: "exif_offset", captureTz: "Europe/Berlin", captureTzSource: "gps",
    }} />);

    expect(screen.getByText("Camera time with zone")).toBeVisible();
    expect(screen.queryByText(/Europe\/Berlin/)).not.toBeInTheDocument();
  });

  it("shows an unknown capture time source verbatim", () => {
    render(<AssetCaptureTime asset={{ ...asset, captureTimeSource: "future_source" }} />);

    expect(screen.getByText("future_source")).toBeVisible();
  });

  it("shows only the timestamp when no provenance is supplied", () => {
    render(<AssetCaptureTime asset={asset} />);

    expect(screen.getByRole("definition").textContent).toBe(screen.getByRole("time").textContent);
  });
});

describe("AssetCaptureTime at the place of capture", () => {
  const viewerOffset = -new Date(asset.capturedAtUnix! * 1000).getTimezoneOffset();

  it("shows local time with the offset and the viewer's time on a second line", () => {
    const offset = viewerOffset + 120;
    render(<AssetCaptureTime asset={{ ...asset, captureUtcOffsetMin: offset }} />);

    const local = screen.getAllByText(/\(UTC/)[0];
    expect(local).toHaveAttribute("title", expect.stringMatching(/place of capture/i));
    expect(screen.getByText(/Your time:/)).toBeVisible();
  });

  it("leaves out the viewer's time when it matches the local one", () => {
    render(<AssetCaptureTime asset={{ ...asset, captureUtcOffsetMin: viewerOffset }} />);

    expect(screen.getAllByText(/\(UTC/).length).toBeGreaterThan(0);
    expect(screen.queryByText(/Your time:/)).toBeNull();
  });

  it("renders the browser-zone time without an offset", () => {
    const { container } = render(<AssetCaptureTime asset={asset} />);

    expect(screen.queryByText(/Your time:/)).toBeNull();
    expect(container.querySelector("time")).not.toHaveAttribute("title");
    expect(container.textContent).not.toMatch(/\(UTC/);
  });
});

describe("AssetCaptureTime hand-set time", () => {
  const withZone = { ...asset, captureTimeSource: "exif_local", captureTz: "Europe/Berlin" };

  it("hides Edit from a device and a signed-out viewer", async () => {
    vi.mocked(api.me).mockResolvedValue({ kind: "machine", authenticated: false, isAdmin: false } as Me);
    render(<AssetCaptureTime asset={asset} />);

    await waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
  });

  it("saves the typed time in the chosen zone and shows where the file moved", async () => {
    vi.mocked(api.setCaptureTime).mockResolvedValue({
      capturedAtUnix: 1, captureTimeSource: "user", moved: true, filePath: "/archive/2024/05/06/clip.mp4",
    });
    render(<AssetCaptureTime asset={withZone} />);

    await userEvent.click(await screen.findByRole("button", { name: "Edit" }));
    const form = screen.getByRole("form", { name: "Set capture time" });
    expect(form).toBeVisible();
    expect(screen.getByLabelText("Time zone")).toHaveValue("Europe/Berlin");
    fireEvent.change(screen.getByLabelText("Date and time"), { target: { value: "2024-05-06T07:08:09" } });
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(api.setCaptureTime).toHaveBeenCalledWith(7, "2024-05-06T07:08:09+02:00"));
    expect(await screen.findByRole("status")).toHaveTextContent("Moved to …/2024/05/06");
    expect(screen.queryByRole("form", { name: "Set capture time" })).not.toBeInTheDocument();
  });

  it("explains a move that did not happen", async () => {
    vi.mocked(api.setCaptureTime).mockResolvedValue({ moved: false, moveNote: "The date was saved, but the file could not be moved." });
    render(<AssetCaptureTime asset={withZone} />);

    await userEvent.click(await screen.findByRole("button", { name: "Edit" }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByRole("status")).toHaveTextContent("file could not be moved");
  });

  it("refuses an unknown zone without calling the server", async () => {
    render(<AssetCaptureTime asset={withZone} />);

    await userEvent.click(await screen.findByRole("button", { name: "Edit" }));
    await userEvent.clear(screen.getByLabelText("Time zone"));
    await userEvent.type(screen.getByLabelText("Time zone"), "Mars/Olympus");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("time zone");
    expect(api.setCaptureTime).not.toHaveBeenCalled();
  });

  it("labels a hand-set time and resets it to the file time", async () => {
    vi.mocked(api.resetCaptureTime).mockResolvedValue({ capturedAtUnix: 5, captureTimeSource: "exif_local", moved: false });
    render(<AssetCaptureTime asset={{ ...asset, captureTimeSource: "user" }} />);

    expect(screen.getByText("Set by hand")).toBeVisible();
    await userEvent.click(await screen.findByRole("button", { name: "Reset to file time" }));

    await waitFor(() => expect(api.resetCaptureTime).toHaveBeenCalledWith(7));
  });

  it("offers no reset for a time read from the file", async () => {
    render(<AssetCaptureTime asset={withZone} />);

    await screen.findByRole("button", { name: "Edit" });
    expect(screen.queryByRole("button", { name: "Reset to file time" })).not.toBeInTheDocument();
  });

  it("lets a person set a time on an asset that has none", async () => {
    const undated: AssetDetail = { ...asset, capturedAtUnix: undefined };
    render(<AssetCaptureTime asset={undated} />);

    expect(await screen.findByText("No capture time recorded.")).toBeVisible();
    expect(screen.getByRole("button", { name: "Edit" })).toBeVisible();
  });

  it("shows nothing for an undated asset to someone who cannot edit", async () => {
    vi.mocked(api.me).mockResolvedValue({ kind: "machine", authenticated: false, isAdmin: false } as Me);
    const undated: AssetDetail = { ...asset, capturedAtUnix: undefined };
    const { container } = render(<AssetCaptureTime asset={undated} />);

    await waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });
});
