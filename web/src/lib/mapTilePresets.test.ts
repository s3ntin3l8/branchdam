import { describe, expect, it } from "vitest";
import { MAP_TILE_PRESETS, presetForUrl, tileUrlForTheme } from "./mapTilePresets";

describe("mapTilePresets", () => {
  it("lists the built-in providers, each with an https template and attribution", () => {
    expect(MAP_TILE_PRESETS.map((p) => p.id)).toEqual([
      "osm",
      "carto-positron",
      "carto-voyager",
      "carto-dark-matter",
      "opentopomap",
    ]);
    for (const p of MAP_TILE_PRESETS) {
      expect(p.url).toMatch(/^https:\/\/.*\{z\}.*\{x\}.*\{y\}/);
      expect(p.attribution).not.toBe("");
      expect(p.terms).not.toBe("");
    }
  });

  it("matches a saved URL to its preset and reads anything else as custom", () => {
    expect(presetForUrl("https://tile.openstreetmap.org/{z}/{x}/{y}.png")?.id).toBe("osm");
    expect(presetForUrl("https://tiles.example.com/{z}/{x}/{y}.png")).toBeNull();
  });

  it("uses the dark URL only in dark theme and only when set", () => {
    const map = { tileUrl: "light", tileUrlDark: "dark" };
    expect(tileUrlForTheme(map, "dark")).toBe("dark");
    expect(tileUrlForTheme(map, "light")).toBe("light");
    expect(tileUrlForTheme({ tileUrl: "light", tileUrlDark: "" }, "dark")).toBe("light");
    expect(tileUrlForTheme({ tileUrl: "light" }, "dark")).toBe("light");
    expect(tileUrlForTheme(undefined, "dark")).toBe("");
  });
});
