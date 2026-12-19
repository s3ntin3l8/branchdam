import { useId, useState } from "react";
import { SELECT_CLASS } from "../form/inputStyles";
import { CUSTOM_PRESET_ID, MAP_TILE_PRESETS, presetForUrl, type MapTilePreset } from "../../lib/mapTilePresets";

type Status = { kind: "saved" } | { kind: "error"; message: string } | null;

// Fills `map.tileUrl` and `map.attribution` from a built-in provider. The
// free-text Tile URL field below it stays the source of truth: a URL that
// matches no preset reads as Custom.
export function MapPresetPicker({
  tileUrl,
  saving,
  onSelect,
}: {
  // The saved map.tileUrl.
  tileUrl: string;
  saving: boolean;
  onSelect: (preset: MapTilePreset, cb: { onSuccess: () => void; onError: (message: string) => void }) => void;
}) {
  const selectId = useId();
  // The saved tileUrl at which Custom was picked. Custom stays selected only
  // while the URL is unchanged, so a preset URL saved through the Tile URL
  // field (or Revert to config) reads as that preset.
  const [customAt, setCustomAt] = useState<string | null>(null);
  const [status, setStatus] = useState<Status>(null);

  const matched = presetForUrl(tileUrl);
  const preset = customAt === tileUrl ? null : matched;
  const selectedId = preset?.id ?? CUSTOM_PRESET_ID;

  const handleChange = (id: string) => {
    setStatus(null);
    if (id === CUSTOM_PRESET_ID) {
      setCustomAt(tileUrl);
      return;
    }
    const next = MAP_TILE_PRESETS.find((p) => p.id === id);
    if (!next) return;
    onSelect(next, {
      onSuccess: () => {
        setCustomAt(null);
        setStatus({ kind: "saved" });
      },
      onError: (message) => setStatus({ kind: "error", message }),
    });
  };

  return (
    <div data-testid="map-preset-picker" className="mb-3 border-b border-neutral-800 pb-3">
      <label htmlFor={selectId} className="block text-sm font-medium text-neutral-200">
        Map style
      </label>
      <p className="mb-2 text-xs text-neutral-400">
        Pick a provider to fill the Tile URL and attribution below. Presets are saved at once.
      </p>
      <select
        id={selectId}
        value={selectedId}
        disabled={saving}
        onChange={(e) => handleChange(e.target.value)}
        className={SELECT_CLASS}
      >
        {MAP_TILE_PRESETS.map((p) => (
          <option key={p.id} value={p.id}>
            {p.label}
          </option>
        ))}
        <option value={CUSTOM_PRESET_ID}>Custom (free text)</option>
      </select>
      {preset ? (
        <dl className="mt-2 space-y-1 text-xs text-neutral-400">
          <div>
            <dt className="inline font-medium text-neutral-300">Attribution: </dt>
            <dd className="inline" data-testid="map-preset-attribution">
              {preset.attribution}
            </dd>
          </div>
          <div>
            <dt className="inline font-medium text-neutral-300">Usage terms: </dt>
            <dd className="inline">{preset.terms}</dd>
          </div>
        </dl>
      ) : (
        <p className="mt-2 text-xs text-neutral-400">
          Custom: enter your own HTTPS tile URL template and attribution in the fields below.
        </p>
      )}
      {status?.kind === "saved" && (
        <p role="status" className="mt-1 text-xs text-emerald-400">
          Saved
        </p>
      )}
      {status?.kind === "error" && (
        <p role="alert" className="mt-1 text-xs text-red-400">
          {status.message}
        </p>
      )}
    </div>
  );
}
