import { describe, expect, it } from "vitest";
import { logColorProfileLabel, summarizeVideoProduction } from "./videoMetadata";

const row = (source: string, key: string, value: string) => ({ source, key, value });

describe("summarizeVideoProduction", () => {
  it("lists the production fields in display order", () => {
    const fields = summarizeVideoProduction([
      row("ffprobe", "ffprobe:fps", "29.97"),
      row("ffprobe", "ffprobe:start_timecode", "01:02:03;04"),
      row("ffprobe", "ffprobe:rotation", "90"),
      row("ffprobe", "ffprobe:hdr", "hlg"),
      row("ffprobe", "ffprobe:color_transfer", "arib-std-b67"),
      row("ffprobe", "ffprobe:bit_depth", "10"),
      row("ffprobe", "ffprobe:audio_channels", "2"),
      row("ffprobe", "ffprobe:audio_sample_rate", "48000"),
      row("exiftool", "XML:VideoFormatVideoFrameCaptureFps", "120p"),
      row("exiftool", "XMP:TapeName", "A001"),
      row("exiftool", "XMP:TakeNumber", "3"),
    ]);
    expect(fields).toEqual([
      { label: "Frame rate", value: "29.97 fps", href: "/assets?fps=29.97" },
      { label: "Capture rate", value: "120 fps" },
      { label: "Start timecode", value: "01:02:03;04" },
      { label: "Rotation", value: "90°" },
      { label: "Dynamic range", value: "HDR (HLG)", href: "/assets?hdr=hlg" },
      { label: "Transfer", value: "arib-std-b67" },
      { label: "Bit depth", value: "10-bit" },
      { label: "Audio", value: "2 ch · 48 kHz" },
      { label: "Reel", value: "A001" },
      { label: "Take", value: "3" },
    ]);
  });

  it("hides a capture rate equal to the playback rate and a zero rotation", () => {
    const fields = summarizeVideoProduction([
      row("ffprobe", "ffprobe:fps", "30"),
      row("exiftool", "QuickTime:AndroidCaptureFPS", "30"),
      row("ffprobe", "ffprobe:rotation", "0"),
      row("ffprobe", "ffprobe:hdr", "none"),
    ]);
    expect(fields).toEqual([
      { label: "Frame rate", value: "30 fps", href: "/assets?fps=30" },
      { label: "Dynamic range", value: "SDR", href: "/assets?hdr=none" },
    ]);
  });

  it("treats a camera's rounded label for the playback rate as the same rate", () => {
    expect(
      summarizeVideoProduction([
        row("ffprobe", "ffprobe:fps", "23.976"),
        row("exiftool", "XML:VideoFormatVideoFrameCaptureFps", "23.98p"),
      ]),
    ).toEqual([{ label: "Frame rate", value: "23.976 fps", href: "/assets?fps=23.976" }]);
  });

  it("links only values the asset list can filter by", () => {
    expect(
      summarizeVideoProduction([row("ffprobe", "ffprobe:fps", "n/a"), row("ffprobe", "ffprobe:hdr", "dolby")]),
    ).toEqual([
      { label: "Frame rate", value: "n/a fps" },
      { label: "Dynamic range", value: "dolby" },
    ]);
  });

  it("falls back to the camera's start timecode", () => {
    expect(summarizeVideoProduction([row("exiftool", "QuickTime:StartTimecode", "10:00:00:00")])).toEqual([
      { label: "Start timecode", value: "10:00:00:00" },
    ]);
  });

  it("is empty for a still image", () => {
    expect(summarizeVideoProduction([row("exiftool", "EXIF:ISO", "100")])).toEqual([]);
  });

  it("formats camera colour profiles and omits them when absent", () => {
    expect(summarizeVideoProduction([row("internal", "internal:color_profile", "dlog_m")])).toEqual([
      { label: "Colour profile", value: "D-Log M (log, needs a LUT)", href: "/assets?colorProfile=log" },
    ]);
    expect(summarizeVideoProduction([row("internal", "internal:color_profile", "hlg")])).toEqual([
      { label: "Colour profile", value: "HLG", href: "/assets?colorProfile=hlg" },
    ]);
    expect(summarizeVideoProduction([row("internal", "internal:color_profile", "normal")])).toEqual([
      { label: "Colour profile", value: "Standard", href: "/assets?colorProfile=normal" },
    ]);
    expect(summarizeVideoProduction([row("internal", "internal:color_profile", "custom")])).toEqual([
      { label: "Colour profile", value: "custom" },
    ]);
  });
});

describe("logColorProfileLabel", () => {
  it("returns D-Log M only for log profiles", () => {
    expect(logColorProfileLabel("dlog_m")).toBe("D-Log M");
    expect(logColorProfileLabel("hlg")).toBeUndefined();
    expect(logColorProfileLabel("normal")).toBeUndefined();
    expect(logColorProfileLabel(undefined)).toBeUndefined();
  });
});
