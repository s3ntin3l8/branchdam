import { describe, expect, it, vi } from "vitest";
import { addExtrudedBuildings, BUILDINGS_LAYER } from "./vectorBuildings";

function mapWith(layers: Array<Record<string, unknown>>) {
  return { getStyle: () => ({ layers }), addLayer: vi.fn() } as never as Parameters<typeof addExtrudedBuildings>[0] & {
    addLayer: ReturnType<typeof vi.fn>;
  };
}

describe("addExtrudedBuildings", () => {
  it("extrudes the building layer of a Mapbox Streets style from its height property", () => {
    const m = mapWith([
      { id: "land", type: "background" },
      { id: "building", type: "fill", source: "composite", "source-layer": "building" },
      { id: "labels", type: "symbol", source: "composite" },
    ]);
    addExtrudedBuildings(m);
    expect(m.addLayer).toHaveBeenCalledTimes(1);
    const [layer, before] = m.addLayer.mock.calls[0]!;
    expect(layer.id).toBe(BUILDINGS_LAYER);
    expect(layer.source).toBe("composite");
    expect(layer["source-layer"]).toBe("building");
    expect(layer.paint["fill-extrusion-height"]).toEqual(["coalesce", ["get", "render_height"], ["get", "height"], 0]);
    expect(layer.paint["fill-extrusion-base"]).toEqual(["coalesce", ["get", "render_min_height"], ["get", "min_height"], 0]);
    expect(before).toBe("labels");
  });

  it("leaves a style with extrusions, and one without a building layer, alone", () => {
    const withExtrusion = mapWith([
      { id: "b", type: "fill", source: "s", "source-layer": "building" },
      { id: "b3d", type: "fill-extrusion", source: "s" },
    ]);
    addExtrudedBuildings(withExtrusion);
    expect(withExtrusion.addLayer).not.toHaveBeenCalled();
    // Mapbox Standard draws its own buildings and exposes no building layer.
    const standard = mapWith([]);
    addExtrudedBuildings(standard);
    expect(standard.addLayer).not.toHaveBeenCalled();
  });
});
