import { describe, expect, it } from "vitest";
import { catalogAppName, toolDisplayName, toolDisplayNames } from "./catalogEdits";

describe("toolDisplayName", () => {
  it.each([
    ["AIEnhanceAdjustmentLayer", "AI Enhance"],
    ["AIStructureEffect", "Structure AI"],
    ["DenoiseAIRaw", "Denoise AI"],
    ["LandscapeEnhancerAdjustmentLayer", "Landscape"],
    ["WaterAIEffect", "Water AI"],
    ["DetailsEnhancerAdjustmentLayer", "Details"],
    ["ExtendedColorAdjustmentLayer", "Color"],
    ["FaceEnhancer_vn0_EffectNew", "Face AI"],
    ["DeblurAI", "Deblur AI"],
    ["ColorEnhancerAdjustmentLayer", "Enhance color"],
    ["ComplexBleachAdjustmentLayer", "Bleach bypass"],
    ["DenoiseLaplacianEffect", "Noiseless"],
  ])("maps %s from the table", (raw, name) => {
    expect(toolDisplayName(raw)).toBe(name);
  });

  it("hides the defaults", () => {
    expect(toolDisplayName("DefaultEffects")).toBeUndefined();
    expect(toolDisplayName("DefaultEffectsRAW")).toBeUndefined();
  });

  it.each([
    ["SkyEnhancerAdjustmentLayer", "Sky Enhancer"],
    ["SunraysEffect", "Sunrays"],
    ["MagicLight_vn2_EffectNew", "Magic Light"],
    ["PortraitBokehAIEffectNew", "Portrait Bokeh AI"],
    ["Glow_vn1", "Glow"],
    ["VignetteAdjustmentLayerEffect", "Vignette"],
    ["HDRMerge", "HDR Merge"],
  ])("applies the fallback rule to %s", (raw, name) => {
    expect(toolDisplayName(raw)).toBe(name);
  });

  it("keeps the raw name when nothing is left", () => {
    expect(toolDisplayName("Effect")).toBe("Effect");
  });
});

describe("toolDisplayNames", () => {
  it("drops defaults and repeats and keeps the order", () => {
    expect(
      toolDisplayNames(["DefaultEffectsRAW", "AIEnhanceAdjustmentLayer", "AIStructureEffect", "AIEnhanceAdjustmentLayer", "DenoiseAIRaw"]),
    ).toEqual(["AI Enhance", "Structure AI", "Denoise AI"]);
    expect(toolDisplayNames(["DefaultEffects"])).toEqual([]);
  });
});

describe("catalogAppName", () => {
  it("names Luminar Neo and falls back to the key as words", () => {
    expect(catalogAppName("luminar-neo")).toBe("Luminar Neo");
    expect(catalogAppName("some-app")).toBe("Some app");
  });
});
