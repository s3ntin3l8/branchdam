// How the asset detail names a desktop photo catalog and the tools it
// recorded for an edit (catalog_annotations.app, edit_tools_json).

const APP_NAMES: Record<string, string> = {
  "luminar-neo": "Luminar Neo",
  "xmp-sidecar": "XMP sidecar",
};

// catalogAppName is the display name of a catalog application. An app with
// no entry shows its key as words ("some-app" becomes "Some app").
export function catalogAppName(app: string): string {
  const known = APP_NAMES[app];
  if (known) return known;
  const words = app.replace(/[-_]+/g, " ").trim();
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : app;
}

// Luminar's own names for its tools.
const TOOL_NAMES: Record<string, string> = {
  AIEnhanceAdjustmentLayer: "AI Enhance",
  AIStructureEffect: "Structure AI",
  DenoiseAIRaw: "Denoise AI",
  LandscapeEnhancerAdjustmentLayer: "Landscape",
  WaterAIEffect: "Water AI",
  DetailsEnhancerAdjustmentLayer: "Details",
  ExtendedColorAdjustmentLayer: "Color",
  FaceEnhancer_vn0_EffectNew: "Face AI",
  DeblurAI: "Deblur AI",
  ColorEnhancerAdjustmentLayer: "Enhance color",
  ComplexBleachAdjustmentLayer: "Bleach bypass",
  DenoiseLaplacianEffect: "Noiseless",
};

// Every edited photo carries these; they say nothing about what was done.
const DEFAULT_TOOLS = new Set(["DefaultEffects", "DefaultEffectsRAW"]);

const TRAILING = /(AdjustmentLayer|EffectNew|Effect|_vn\d+)$/;

// toolDisplayName is the readable name of one raw tool name, or undefined
// for a default that is hidden. A name outside the table loses its trailing
// AdjustmentLayer, EffectNew, Effect and _vn<N> parts and any other _vn<N>,
// then is split at its CamelCase boundaries ("SkyEnhancerAdjustmentLayer"
// becomes "Sky Enhancer").
export function toolDisplayName(raw: string): string | undefined {
  if (DEFAULT_TOOLS.has(raw)) return undefined;
  const known = TOOL_NAMES[raw];
  if (known) return known;
  let name = raw.replace(/_vn\d+/g, "");
  for (let next = name.replace(TRAILING, ""); next !== name; next = name.replace(TRAILING, "")) name = next;
  const words = name
    .replace(/_+/g, " ")
    .replace(/([a-z\d])([A-Z])/g, "$1 $2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1 $2")
    .replace(/\s+/g, " ")
    .trim();
  return words || raw;
}

// toolDisplayNames maps raw tool names to readable ones, dropping the hidden
// defaults and repeats and keeping the catalog's order.
export function toolDisplayNames(raw: readonly string[]): string[] {
  const names: string[] = [];
  for (const tool of raw) {
    const name = toolDisplayName(tool);
    if (name && !names.includes(name)) names.push(name);
  }
  return names;
}
