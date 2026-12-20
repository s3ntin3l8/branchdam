import { useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import type { SettingsField } from "../../api/types";
import { useConfig } from "../../hooks/queries";
import { useEffectiveTheme } from "../../hooks/useEffectiveTheme";
import { useMapRenderer } from "../../hooks/useMapRenderer";
import { MAPBOX_DEFAULT_STYLE, MAPBOX_STYLE_PRESETS } from "../../lib/mapbox";
import { CUSTOM_PRESET_ID, MAP_TILE_PRESETS, presetForUrl, tileUrlForTheme } from "../../lib/mapTilePresets";
import { ACTION_BUTTON_SIZE_CLASS, INPUT_CLASS, SELECT_CLASS } from "../form/inputStyles";
import { FieldIdsContext } from "../form/fieldContext";
import { ToggleField } from "../form/ToggleField";
import LocationMap from "../LocationMap";

export const DEFAULT_VECTOR_STYLE_URL = "https://tiles.openfreemap.org/styles/liberty";

interface VectorPreset {
  id: string;
  label: string;
  url: string;
  // A short tag shown beside the name.
  tag: string;
}

// OpenFreeMap styles: vector tiles, no token.
export const VECTOR_STYLE_PRESETS: readonly VectorPreset[] = [
  { id: "liberty", label: "Liberty", url: "https://tiles.openfreemap.org/styles/liberty", tag: "3D" },
  { id: "bright", label: "Bright", url: "https://tiles.openfreemap.org/styles/bright", tag: "3D" },
  { id: "positron", label: "Positron", url: "https://tiles.openfreemap.org/styles/positron", tag: "Minimal" },
];

type Provider = "raster" | "vector" | "mapbox";

const PROVIDERS: ReadonlyArray<{ id: Provider; name: string; blurb: string }> = [
  { id: "raster", name: "Leaflet", blurb: "Classic 2D, any raster tiles" },
  { id: "vector", name: "MapLibre GL", blurb: "OpenFreeMap vector tiles, 3D buildings, no token" },
  { id: "mapbox", name: "Mapbox GL", blurb: "Vector tiles, 3D buildings & terrain, needs a token" },
];

// Mapbox's public tokens are pk.…; a secret sk.… token would reach every browser.
const MAPBOX_STYLE_RE = /^mapbox:\/\/styles\/[A-Za-z0-9_-]+\/[A-Za-z0-9_-]+$/;
const MAPBOX_ADVANCED_KEYS = ["map.tileUrl", "map.tileUrlDark", "map.attribution"] as const;

// The fields the Advanced section lists, in order.
const ADVANCED_KEYS = ["map.tileUrl", "map.tileUrlDark", "map.styleUrl", "map.terrainUrl", "map.attribution"] as const;
const CUSTOM_RASTER_KEYS = ["map.tileUrl", "map.tileUrlDark", "map.attribution"] as const;

// Where the preview map sits: a fixed point, so the picture only changes with the settings.
const PREVIEW_LAT = 52.52;
const PREVIEW_LON = 13.405;

export interface MapSaveCallbacks {
  onSuccess: () => void;
  onError: (message: string) => void;
}

type Status = { kind: "saved" } | { kind: "error"; message: string } | null;

function StatusText({ status }: { status: Status }) {
  if (!status) return null;
  if (status.kind === "error") {
    return (
      <p role="alert" className="mt-1 text-xs text-red-400">
        {status.message}
      </p>
    );
  }
  return (
    <p role="status" className="mt-1 text-xs text-emerald-400">
      Saved
    </p>
  );
}

// The Map group of the Appearance settings: a provider choice, a style per
// provider, the 3D switch and a live preview. Every control saves on change;
// the raw fields stay editable under Advanced. The stored keys are unchanged
// (plus `map.threeD`).
export function MapSettings({
  fields,
  saving,
  onSave,
  renderField,
}: {
  // The settings fields of the Map group.
  fields: SettingsField[];
  saving: boolean;
  // Saves several keys in one request.
  onSave: (set: Record<string, unknown>, cb: MapSaveCallbacks) => void;
  // Renders one raw field with its existing editor (Save and "Revert to config").
  renderField: (field: SettingsField) => ReactNode;
}) {
  const ids = useId();
  const value = (key: string): unknown => fields.find((f) => f.key === key)?.value;
  const str = (key: string) => String(value(key) ?? "");
  const field = (key: string) => fields.find((f) => f.key === key);

  const renderer = str("map.renderer");
  const provider: Provider = renderer === "vector" || renderer === "mapbox" ? renderer : "raster";
  const enabled = value("map.enabled") === true;
  const threeD = value("map.threeD") !== false;
  const tileUrl = str("map.tileUrl");
  const styleUrl = str("map.styleUrl");
  const mapboxToken = str("map.mapboxToken");
  const savedMapboxStyle = str("map.mapboxStyleUrl");
  const mapboxStyle = savedMapboxStyle || MAPBOX_DEFAULT_STYLE;

  // Unsaved edits of the Mapbox token and style URL; null shows the saved value.
  const [tokenDraft, setTokenDraft] = useState<string | null>(null);
  const [styleDraft, setStyleDraft] = useState<string | null>(null);
  const [tokenStatus, setTokenStatus] = useState<Status>(null);
  const tokenText = tokenDraft ?? mapboxToken;
  const mapboxStyleText = styleDraft ?? mapboxStyle;
  const mapboxPreset = MAPBOX_STYLE_PRESETS.find((p) => p.url === mapboxStyleText) ?? null;

  // The saved URL at which Custom was picked. Custom stays selected only while
  // the URL is unchanged, so a preset URL saved through the raw field reads
  // as that preset.
  const [rasterCustomAt, setRasterCustomAt] = useState<string | null>(null);
  const [vectorCustomAt, setVectorCustomAt] = useState<string | null>(null);

  const rasterPreset = rasterCustomAt === tileUrl ? null : presetForUrl(tileUrl);
  const vectorPreset = vectorCustomAt === styleUrl ? null : (VECTOR_STYLE_PRESETS.find((p) => p.url === styleUrl) ?? null);

  const [enabledStatus, setEnabledStatus] = useState<Status>(null);
  const [providerStatus, setProviderStatus] = useState<Status>(null);
  const [styleStatus, setStyleStatus] = useState<Status>(null);
  const [threeDStatus, setThreeDStatus] = useState<Status>(null);

  const save = (set: Record<string, unknown>, setStatus: (s: Status) => void, onDone?: () => void) => {
    setStatus(null);
    onSave(set, {
      onSuccess: () => {
        onDone?.();
        setStatus({ kind: "saved" });
      },
      onError: (message) => setStatus({ kind: "error", message }),
    });
  };

  const chooseProvider = (next: Provider) => {
    if (next === provider) return;
    const set: Record<string, unknown> = { "map.renderer": next };
    // MapLibre needs a style; fill the default when none is saved.
    if (next === "vector" && styleUrl === "") set["map.styleUrl"] = DEFAULT_VECTOR_STYLE_URL;
    if (next === "mapbox" && str("map.mapboxStyleUrl") === "") set["map.mapboxStyleUrl"] = MAPBOX_DEFAULT_STYLE;
    save(set, setProviderStatus);
  };

  // Provider cards: a radio group with roving focus. The arrow keys move
  // focus between the cards; Space, Enter or a click picks one (each pick is a save).
  const cardRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const onCardKeyDown = (e: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const last = PROVIDERS.length - 1;
    let to = -1;
    if (e.key === "ArrowRight" || e.key === "ArrowDown") to = index === last ? 0 : index + 1;
    else if (e.key === "ArrowLeft" || e.key === "ArrowUp") to = index === 0 ? last : index - 1;
    else if (e.key === "Home") to = 0;
    else if (e.key === "End") to = last;
    if (to < 0) return;
    e.preventDefault();
    cardRefs.current[to]?.focus();
  };
  // The card in the tab order: the saved one.
  const tabbable = PROVIDERS.findIndex((p) => p.id === provider);

  const chooseRasterStyle = (id: string) => {
    setStyleStatus(null);
    if (id === CUSTOM_PRESET_ID) {
      setRasterCustomAt(tileUrl);
      return;
    }
    const preset = MAP_TILE_PRESETS.find((p) => p.id === id);
    if (!preset) return;
    save({ "map.tileUrl": preset.url, "map.attribution": preset.attribution }, setStyleStatus, () =>
      setRasterCustomAt(null),
    );
  };

  const chooseVectorStyle = (id: string) => {
    setStyleStatus(null);
    if (id === CUSTOM_PRESET_ID) {
      setVectorCustomAt(styleUrl);
      return;
    }
    const preset = VECTOR_STYLE_PRESETS.find((p) => p.id === id);
    if (!preset) return;
    save({ "map.styleUrl": preset.url }, setStyleStatus, () => setVectorCustomAt(null));
  };

  const chooseMapboxStyle = (url: string) => {
    setStyleStatus(null);
    // Custom keeps the text as it is and lets the user type their own style URL.
    if (url === CUSTOM_PRESET_ID) {
      if (mapboxPreset) setStyleDraft("mapbox://styles/");
      return;
    }
    save({ "map.mapboxStyleUrl": url }, setStyleStatus, () => setStyleDraft(null));
  };
  const saveMapboxStyle = () => save({ "map.mapboxStyleUrl": mapboxStyleText.trim() }, setStyleStatus, () => setStyleDraft(null));
  const saveMapboxToken = () => save({ "map.mapboxToken": tokenText.trim() }, setTokenStatus, () => setTokenDraft(null));

  // A field shown inline is left out of Advanced, so no field has two editors.
  const inlineKeys: readonly string[] =
    provider === "raster" ? (rasterPreset ? [] : CUSTOM_RASTER_KEYS) : vectorPreset ? [] : ["map.styleUrl"];
  const advancedFields = (provider === "mapbox" ? MAPBOX_ADVANCED_KEYS : ADVANCED_KEYS).filter((k) => !inlineKeys.includes(k))
    .map((k) => field(k))
    .filter((f): f is SettingsField => !!f);
  const inlineFields = (keys: readonly string[]) =>
    keys.map((k) => field(k)).filter((f): f is SettingsField => !!f);

  return (
    <div data-testid="map-settings" className="space-y-5">
      <div className="flex items-center justify-between gap-3">
        <div>
          <span id={`${ids}-enabled`} className="text-sm font-medium text-neutral-200">
            Enable Map View
          </span>
          <p className="text-xs text-neutral-400">Show the Map page and the maps on asset details.</p>
        </div>
        <ToggleFieldLabelled
          labelId={`${ids}-enabled`}
          checked={enabled}
          disabled={saving}
          onChange={(v) => save({ "map.enabled": v }, setEnabledStatus)}
        />
      </div>
      <StatusText status={enabledStatus} />

      <div>
        <span id={`${ids}-provider`} className="text-sm font-medium text-neutral-200">
          Map provider
        </span>
        <div
          role="radiogroup"
          aria-labelledby={`${ids}-provider`}
          className="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-3"
        >
          {PROVIDERS.map((p, i) => {
            const checked = p.id === provider;
            return (
              <button
                key={p.id}
                ref={(el) => {
                  cardRefs.current[i] = el;
                }}
                type="button"
                role="radio"
                aria-checked={checked}
                tabIndex={i === tabbable ? 0 : -1}
                disabled={saving}
                onClick={() => chooseProvider(p.id)}
                onKeyDown={(e) => onCardKeyDown(e, i)}
                className={`rounded-lg border p-3 text-left transition-colors disabled:opacity-50 ${
                  checked
                    ? "border-indigo-500 bg-indigo-950/30"
                    : "border-neutral-800 bg-neutral-950 hover:border-neutral-600"
                }`}
              >
                <span className="block text-sm font-semibold text-neutral-100">{p.name}</span>
                <span className="mt-1 block text-xs text-neutral-400">{p.blurb}</span>
              </button>
            );
          })}
        </div>
        <StatusText status={providerStatus} />
      </div>

      {provider === "mapbox" ? (
        <div className="space-y-4">
          <div>
            <label htmlFor={`${ids}-token`} className="block text-sm font-medium text-neutral-200">
              Mapbox access token
            </label>
            <div className="mt-1 flex gap-2">
              <input
                id={`${ids}-token`}
                type="text"
                value={tokenText}
                disabled={saving}
                autoComplete="off"
                spellCheck={false}
                placeholder="pk.…"
                onChange={(e) => setTokenDraft(e.target.value)}
                className={`${INPUT_CLASS} flex-1`}
              />
              <button
                type="button"
                disabled={saving || tokenText.trim() === mapboxToken}
                onClick={saveMapboxToken}
                className={`${ACTION_BUTTON_SIZE_CLASS} border-transparent bg-indigo-600 font-medium text-white hover:bg-indigo-500 disabled:opacity-50`}
              >
                Save token
              </button>
            </div>
            <p className="mt-1 text-xs text-neutral-400">
              Public token (pk.…) from mapbox.com → Access tokens. Limit it to this site&apos;s URL in your Mapbox account.
            </p>
            {mapboxToken === "" && (
              <p role="status" className="mt-1 text-xs text-amber-300">
                Add a Mapbox token to use Mapbox GL
              </p>
            )}
            <StatusText status={tokenStatus} />
          </div>
          <div>
            <label htmlFor={`${ids}-style`} className="block text-sm font-medium text-neutral-200">
              Map style
            </label>
            <select
              id={`${ids}-style`}
              value={mapboxPreset?.url ?? CUSTOM_PRESET_ID}
              disabled={saving}
              onChange={(e) => chooseMapboxStyle(e.target.value)}
              className={`${SELECT_CLASS} mt-1`}
            >
              {MAPBOX_STYLE_PRESETS.map((p) => (
                <option key={p.url} value={p.url}>
                  {p.label}
                  {p.tag ? ` (${p.tag})` : ""}
                </option>
              ))}
              <option value={CUSTOM_PRESET_ID}>Custom</option>
            </select>
            <div className="mt-2 flex gap-2">
              <input
                type="text"
                aria-label="Mapbox style URL"
                value={mapboxStyleText}
                disabled={saving}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => setStyleDraft(e.target.value)}
                className={`${INPUT_CLASS} flex-1`}
              />
              <button
                type="button"
                disabled={saving || mapboxStyleText.trim() === savedMapboxStyle || !MAPBOX_STYLE_RE.test(mapboxStyleText.trim())}
                onClick={saveMapboxStyle}
                className={`${ACTION_BUTTON_SIZE_CLASS} border-transparent bg-indigo-600 font-medium text-white hover:bg-indigo-500 disabled:opacity-50`}
              >
                Save style
              </button>
            </div>
            <p className="mt-1 text-xs text-neutral-400">
              A style as mapbox://styles/USER/ID. Mapbox bills per map load beyond its free monthly allowance.
            </p>
            <StatusText status={styleStatus} />
          </div>
        </div>
      ) : provider === "raster" ? (
        <div>
          <label htmlFor={`${ids}-style`} className="block text-sm font-medium text-neutral-200">
            Map style
          </label>
          <select
            id={`${ids}-style`}
            value={rasterPreset?.id ?? CUSTOM_PRESET_ID}
            disabled={saving}
            onChange={(e) => chooseRasterStyle(e.target.value)}
            className={`${SELECT_CLASS} mt-1`}
          >
            {MAP_TILE_PRESETS.map((p) => (
              <option key={p.id} value={p.id}>
                {p.label}
              </option>
            ))}
            <option value={CUSTOM_PRESET_ID}>Custom</option>
          </select>
          {rasterPreset ? (
            <dl className="mt-2 space-y-1 text-xs text-neutral-400">
              <div>
                <dt className="inline font-medium text-neutral-300">Attribution: </dt>
                <dd className="inline" data-testid="map-preset-attribution">
                  {rasterPreset.attribution}
                </dd>
              </div>
              <div>
                <dt className="inline font-medium text-neutral-300">Usage terms: </dt>
                <dd className="inline">{rasterPreset.terms}</dd>
              </div>
            </dl>
          ) : (
            <div className="mt-2">
              <p className="text-xs text-neutral-400">Custom: enter your own HTTPS tile URL template and attribution.</p>
              {inlineFields(CUSTOM_RASTER_KEYS).map((f) => (
                <div key={f.key}>{renderField(f)}</div>
              ))}
            </div>
          )}
          <StatusText status={styleStatus} />
        </div>
      ) : (
        <div>
          <label htmlFor={`${ids}-style`} className="block text-sm font-medium text-neutral-200">
            Map style
          </label>
          <select
            id={`${ids}-style`}
            value={vectorPreset?.id ?? CUSTOM_PRESET_ID}
            disabled={saving}
            onChange={(e) => chooseVectorStyle(e.target.value)}
            className={`${SELECT_CLASS} mt-1`}
          >
            {VECTOR_STYLE_PRESETS.map((p) => (
              <option key={p.id} value={p.id}>
                {p.label} ({p.tag})
              </option>
            ))}
            <option value={CUSTOM_PRESET_ID}>Custom style URL</option>
          </select>
          {!vectorPreset && (
            <div className="mt-2">
              {inlineFields(["map.styleUrl"]).map((f) => (
                <div key={f.key}>{renderField(f)}</div>
              ))}
            </div>
          )}
          <p className="mt-2 text-xs text-neutral-400">
            Browsers without WebGL fall back to the raster tiles (Tile URL under Advanced or the Leaflet provider).
          </p>
          <StatusText status={styleStatus} />
        </div>
      )}

      {provider !== "raster" && (
        <div className="flex items-center justify-between gap-3">
          <div>
            <span id={`${ids}-threed`} className="text-sm font-medium text-neutral-200">
              3D buildings &amp; terrain
            </span>
            <p className="text-xs text-neutral-400">
              Shows the &quot;3D&quot; button on the vector maps. Off keeps them flat.
            </p>
          </div>
          <ToggleFieldLabelled
            labelId={`${ids}-threed`}
            checked={threeD}
            disabled={saving}
            onChange={(v) => save({ "map.threeD": v }, setThreeDStatus)}
          />
        </div>
      )}
      {provider !== "raster" && <StatusText status={threeDStatus} />}

      <details data-testid="map-advanced" className="rounded border border-neutral-800">
        <summary className="cursor-pointer px-3 py-2 text-sm font-medium text-neutral-300">Advanced</summary>
        <div className="px-3 pb-2">
          {advancedFields.map((f) => (
            <div key={f.key}>{renderField(f)}</div>
          ))}
        </div>
      </details>

      <MapPreview />
    </div>
  );
}

// ToggleField takes its accessible name from FieldIdsContext (a FieldRow
// publishes it); here the label is a sibling element, so the ids come from it.
function ToggleFieldLabelled({
  labelId,
  checked,
  disabled,
  onChange,
}: {
  labelId: string;
  checked: boolean;
  disabled: boolean;
  onChange: (v: boolean) => void;
}) {
  return (
    <FieldIdsContext.Provider value={{ controlId: `${labelId}-switch`, labelId }}>
      <ToggleField checked={checked} disabled={disabled} onChange={onChange} />
    </FieldIdsContext.Provider>
  );
}

// A small live map of the saved provider and style (not of unsaved edits).
function MapPreview() {
  const { data: config } = useConfig();
  const theme = useEffectiveTheme();
  const { vectorStyleUrl, vectorTerrainUrl, vectorThreeD } = useMapRenderer();
  const map = config?.map;
  const tileUrl = tileUrlForTheme(map, theme);
  if (!map || !tileUrl) return null;
  return (
    <div>
      <span className="text-sm font-medium text-neutral-200">Preview</span>
      <LocationMap
        key={`${vectorStyleUrl ?? "raster"}|${tileUrl}|${map.renderer === "mapbox" ? map.mapboxToken : ""}`}
        tileUrl={tileUrl}
        attribution={map.attribution}
        vectorStyleUrl={vectorStyleUrl}
        vectorTerrainUrl={vectorTerrainUrl}
        vectorThreeD={vectorThreeD}
        showTilt
        lat={PREVIEW_LAT}
        lon={PREVIEW_LON}
        label="Map preview"
        className="mt-2 h-56 w-full rounded-lg border border-neutral-800"
      />
    </div>
  );
}
