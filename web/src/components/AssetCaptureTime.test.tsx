import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AssetDetail } from "../api/types";
import AssetCaptureTime from "./AssetCaptureTime";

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
