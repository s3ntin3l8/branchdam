import { describe, expect, it } from "vitest";
import type { SettingsField } from "../../api/types";
import { CATEGORIES } from "./settingsPages";
import { focusSettingsField, searchSettings } from "./settingsSearch";

const field = (key: string, label: string, group: string): SettingsField =>
  ({ key, label, group, doc: "" }) as unknown as SettingsField;

describe("searchSettings", () => {
  it("lists fields without a focusable row but omits their fieldKey", () => {
    const fields = [
      field("cameraNames", "Camera Names", "Cameras"),
      field("map.enabled", "Enable Map", "Map"),
    ];
    const res = searchSettings("camera names", CATEGORIES, fields).filter((r) =>
      r.id.startsWith("field:"),
    );
    expect(res).toHaveLength(1);
    expect(res[0].fieldKey).toBeUndefined();
    const map = searchSettings("enable map", CATEGORIES, fields).filter((r) =>
      r.id.startsWith("field:"),
    );
    expect(map[0]?.fieldKey).toBeUndefined();
  });
});

describe("searchSettings under the mapbox renderer", () => {
  it("omits fieldKey for style and terrain URLs, which the Mapbox branch does not render", () => {
    const mk = (renderer: string) => [
      { ...field("map.renderer", "Renderer", "Map"), value: renderer },
      field("map.styleUrl", "Vector style URL", "Map"),
      field("map.terrainUrl", "Terrain tile URL", "Map"),
      field("map.tileUrl", "Tile URL", "Map"),
    ];
    const keys = (q: string, renderer: string) =>
      searchSettings(q, CATEGORIES, mk(renderer)).map((r) => r.fieldKey);
    expect(keys("terrain", "mapbox")).toEqual([undefined]);
    expect(keys("vector style", "mapbox")).toEqual([undefined]);
    expect(keys("tile url", "mapbox")).toContain("map.tileUrl");
    expect(keys("terrain", "vector")).toEqual(["map.terrainUrl"]);
  });
});

describe("focusSettingsField", () => {
  it("opens an enclosing details before focusing", () => {
    const root = document.createElement("div");
    root.innerHTML = `<details><summary>Advanced</summary><div data-testid="field-row-map.attribution"><input /></div></details>`;
    document.body.appendChild(root);
    expect(focusSettingsField(root, "map.attribution")).toBe(true);
    expect(root.querySelector("details")!.open).toBe(true);
    expect(document.activeElement).toBe(root.querySelector("input"));
    root.remove();
  });
});
