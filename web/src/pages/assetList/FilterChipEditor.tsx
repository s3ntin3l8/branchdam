import { useEffect, useRef } from "react";
import { usePeople } from "../../hooks/queries";
import LocationSelect from "../../components/LocationSelect";
import type { FilterKey } from "./filterDefs";
import {
  COLOR_PROFILE_OPTIONS,
  FPS_OPTIONS,
  HDR_OPTIONS,
  LABEL_OPTIONS,
  MEDIA_TYPE_OPTIONS,
  ORIENTATION_OPTIONS,
  QUALITY_THRESHOLDS,
} from "./options";
import { DATE_PRESETS, localDayFromInstant, presetRange, type DateFilterMode } from "./dateRange";
import { type useAssetListFilters } from "./useAssetListFilters";

type Filters = ReturnType<typeof useAssetListFilters>;

const SELECT_CLASS =
  "w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:border-neutral-500 focus:outline-none";

export function FilterChipEditor({
  idPrefix,
  filterKey,
  filters,
  onSelectMediaType,
  onClose,
}: {
  idPrefix: string;
  filterKey: FilterKey;
  filters: Filters;
  onSelectMediaType: (value: string) => void;
  onClose: () => void;
}) {
  const { data: peopleData } = usePeople();
  const bodyRef = useRef<HTMLDivElement>(null);
  const {
    q, smart, mediaType, minLength, maxLength, capturedFrom, capturedTo, addedFromDay, addedToDay,
    addedFromRaw, addedToRaw, location, person, tagCounts, tag, cameraMake, cameraMakes, cameraModel,
    cameraModels, graphStatus, unlinkedOnly, lifecycleState, storageLocationId, locations, minRating,
    label, fpsOption, hdr, colorProfile, orientation, minQuality, minAltitude, maxAltitude,
    updateFilters,
  } = filters;

  useEffect(() => {
    const firstFocusable = bodyRef.current?.querySelector<HTMLElement>(
      "select, input, button:not([disabled])",
    );
    firstFocusable?.focus();
  }, [filterKey]);

  const editorId = `${idPrefix}chip-editor-${filterKey}`;

  const renderControls = () => {
    switch (filterKey) {
      case "q":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Search</label>
            <input
              id={editorId}
              type="search"
              value={q}
              onChange={(e) => updateFilters({ q: e.target.value })}
              placeholder="Search by filename, keyword, tag, place…"
              className={SELECT_CLASS}
            />
          </div>
        );

      case "smart":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Describe it</label>
            <input
              id={editorId}
              type="search"
              value={smart}
              onChange={(e) => updateFilters({ smart: e.target.value })}
              placeholder="Describe what it shows…"
              className={SELECT_CLASS}
            />
          </div>
        );

      case "mediaType":
        return (
          <div>
            <div className="mb-1 text-neutral-400">Type</div>
            <div className="flex flex-wrap gap-1">
              {MEDIA_TYPE_OPTIONS.map(({ value, label: optionLabel }) => {
                const active = (mediaType ?? "") === value;
                return (
                  <button
                    key={optionLabel}
                    type="button"
                    aria-pressed={active}
                    onClick={() => onSelectMediaType(value)}
                    className={`rounded px-2 py-1 ${
                      active
                        ? "bg-indigo-950 text-indigo-300"
                        : "border border-neutral-700 bg-neutral-800 text-neutral-300 hover:bg-neutral-700"
                    }`}
                  >
                    {optionLabel}
                  </button>
                );
              })}
            </div>
          </div>
        );

      case "minDuration":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Min length</label>
            <input
              id={editorId}
              type="text"
              placeholder="e.g. 30s"
              value={minLength}
              onChange={(e) => updateFilters({ minDuration: e.target.value })}
              className={SELECT_CLASS}
            />
          </div>
        );

      case "maxDuration":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Max length</label>
            <input
              id={editorId}
              type="text"
              placeholder="e.g. 1:30"
              value={maxLength}
              onChange={(e) => updateFilters({ maxDuration: e.target.value })}
              className={SELECT_CLASS}
            />
          </div>
        );

      case "captured":
      case "added": {
        const mode: DateFilterMode = filterKey;
        const addedFromValue = addedFromDay || (addedFromRaw ? localDayFromInstant(addedFromRaw) : "");
        const addedToValue = addedToDay || (addedToRaw ? localDayFromInstant(addedToRaw) : "");
        const activeFrom = mode === "added" ? addedFromValue : capturedFrom;
        const activeTo = mode === "added" ? addedToValue : capturedTo;
        const setRange = (from: string, to: string) => {
          if (mode === "added") {
            updateFilters({ capturedFrom: null, capturedTo: null, addedFrom: from || null, addedTo: to || null });
          } else {
            updateFilters({ addedFrom: null, addedTo: null, capturedFrom: from || null, capturedTo: to || null });
          }
        };
        const switchMode = (next: DateFilterMode) => {
          if (next === mode) return;
          if (next === "added") {
            updateFilters({ capturedFrom: null, capturedTo: null, addedFrom: activeFrom || null, addedTo: activeTo || null });
          } else {
            updateFilters({ addedFrom: null, addedTo: null, capturedFrom: activeFrom || null, capturedTo: activeTo || null });
          }
        };
        return (
          <div className="space-y-2.5">
            <div role="group" aria-label="Date field" className="inline-flex rounded border border-neutral-700 bg-neutral-800 p-0.5">
              {(
                [
                  ["captured", "Captured"],
                  ["added", "Added"],
                ] as const
              ).map(([value, text]) => (
                <button
                  key={value}
                  type="button"
                  aria-pressed={mode === value}
                  onClick={() => switchMode(value)}
                  className={`rounded px-2.5 py-1 ${
                    mode === value ? "bg-indigo-950 text-indigo-300" : "text-neutral-300 hover:bg-neutral-700"
                  }`}
                >
                  {text}
                </button>
              ))}
            </div>
            <div className="grid grid-cols-2 gap-1">
              {DATE_PRESETS.map(({ id, label: presetLabel }) => (
                <button
                  key={id}
                  type="button"
                  onClick={() => {
                    const { from, to } = presetRange(id);
                    setRange(from, to);
                  }}
                  className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-left text-neutral-200 hover:bg-neutral-700"
                >
                  {presetLabel}
                </button>
              ))}
            </div>
            <div className="flex gap-2">
              <div className="min-w-0 flex-1">
                <label htmlFor={`${editorId}-from`} className="mb-1 block text-neutral-400">From</label>
                <input
                  id={`${editorId}-from`}
                  type="date"
                  value={activeFrom}
                  max={activeTo || undefined}
                  onChange={(e) => setRange(e.target.value, activeTo)}
                  className={SELECT_CLASS}
                />
              </div>
              <div className="min-w-0 flex-1">
                <label htmlFor={`${editorId}-to`} className="mb-1 block text-neutral-400">To</label>
                <input
                  id={`${editorId}-to`}
                  type="date"
                  value={activeTo}
                  min={activeFrom || undefined}
                  onChange={(e) => setRange(activeFrom, e.target.value)}
                  className={SELECT_CLASS}
                />
              </div>
            </div>
          </div>
        );
      }

      case "location":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Location</label>
            <LocationSelect
              id={editorId}
              value={location}
              onChange={(value) => updateFilters({ location: value })}
            />
          </div>
        );

      case "person":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Person</label>
            <select
              id={editorId}
              value={person}
              onChange={(e) => updateFilters({ person: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">All people</option>
              {person && !(peopleData?.people ?? []).some((p) => p.name === person) && (
                <option value={person}>{person}</option>
              )}
              {(peopleData?.people ?? []).map((p) => (
                <option key={p.name} value={p.name}>
                  {p.name} ({p.count})
                </option>
              ))}
            </select>
          </div>
        );

      case "orientation":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Orientation</label>
            <select
              id={editorId}
              value={orientation ?? ""}
              onChange={(e) => updateFilters({ orientation: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">Any orientation</option>
              {ORIENTATION_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </div>
        );

      case "tag": {
        const rows =
          tag && !tagCounts.some((row) => row.tag === tag)
            ? [{ tag, count: 0 }, ...tagCounts]
            : tagCounts;
        return (
          <div className="space-y-1.5">
            <div className="text-neutral-400">Pick/reject flag</div>
            {rows.length === 0 ? (
              <p className="text-neutral-400">No flags yet</p>
            ) : (
              <div className="flex flex-wrap gap-2" aria-label="Tag filters">
                {rows.map((row) => {
                  const active = row.tag === tag;
                  return (
                    <button
                      key={row.tag}
                      type="button"
                      aria-pressed={active}
                      onClick={() => updateFilters({ tag: active ? null : row.tag })}
                      className={
                        active
                          ? "rounded-full border border-emerald-700 bg-emerald-950 px-2.5 py-1 text-xs text-emerald-300"
                          : "rounded-full border border-neutral-700 bg-neutral-900 px-2.5 py-1 text-xs text-neutral-300 hover:border-neutral-500"
                      }
                    >
                      {row.tag}
                      {row.count > 0 ? ` ${row.count}` : ""}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        );
      }

      case "minRating":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Rating</label>
            <select
              id={editorId}
              value={minRating || ""}
              onChange={(e) => updateFilters({ minRating: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">Any rating</option>
              {[5, 4, 3, 2, 1].map((n) => (
                <option key={n} value={n}>
                  {"★".repeat(n)}
                  {n < 5 ? " or more" : ""}
                </option>
              ))}
            </select>
          </div>
        );

      case "label":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Colour label</label>
            <select
              id={editorId}
              value={label}
              onChange={(e) => updateFilters({ label: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">Any label</option>
              {label && !LABEL_OPTIONS.some((l) => l.toLowerCase() === label.toLowerCase()) && (
                <option value={label}>{label}</option>
              )}
              {LABEL_OPTIONS.map((l) => (
                <option key={l} value={l}>
                  {l}
                </option>
              ))}
            </select>
          </div>
        );

      case "minQuality":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Minimum quality</label>
            <select
              id={editorId}
              value={minQuality ?? ""}
              onChange={(e) => updateFilters({ minQuality: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">None</option>
              {(minQuality !== undefined && !QUALITY_THRESHOLDS.includes(minQuality)
                ? [...QUALITY_THRESHOLDS, minQuality].sort((a, b) => a - b)
                : QUALITY_THRESHOLDS
              ).map((score) => (
                <option key={score} value={score}>
                  {score} / 100
                </option>
              ))}
            </select>
          </div>
        );

      case "cameraMake":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Camera make</label>
            <select
              id={editorId}
              value={cameraMake}
              onChange={(e) => updateFilters({ cameraMake: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">All makes</option>
              {cameraMake && !cameraMakes.includes(cameraMake) && (
                <option value={cameraMake}>{cameraMake}</option>
              )}
              {cameraMakes.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>
          </div>
        );

      case "cameraModel":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Camera model</label>
            <select
              id={editorId}
              value={cameraModel}
              onChange={(e) => updateFilters({ cameraModel: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">All cameras</option>
              {cameraModel && !cameraModels.includes(cameraModel) && (
                <option value={cameraModel}>{cameraModel}</option>
              )}
              {cameraModels.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>
          </div>
        );

      case "fps":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Frame rate</label>
            <select
              id={editorId}
              value={fpsOption}
              onChange={(e) => updateFilters({ fps: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">Any frame rate</option>
              {fpsOption && !FPS_OPTIONS.includes(fpsOption) && (
                <option value={fpsOption}>{fpsOption} fps</option>
              )}
              {FPS_OPTIONS.map((o) => (
                <option key={o} value={o}>
                  {o} fps
                </option>
              ))}
            </select>
          </div>
        );

      case "hdr":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Dynamic range</label>
            <select
              id={editorId}
              value={hdr ?? ""}
              onChange={(e) => updateFilters({ hdr: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">Any dynamic range</option>
              {HDR_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </div>
        );

      case "colorProfile":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Colour profile</label>
            <select
              id={editorId}
              value={colorProfile ?? ""}
              onChange={(e) => updateFilters({ colorProfile: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">Any colour profile</option>
              {COLOR_PROFILE_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </div>
        );

      case "altitude":
        return (
          <div className="flex gap-2">
            <div className="min-w-0 flex-1">
              <label htmlFor={`${editorId}-min`} className="mb-1 block text-neutral-400">Min altitude (m)</label>
              <input
                id={`${editorId}-min`}
                type="number"
                step="any"
                placeholder="Any"
                value={minAltitude ?? ""}
                onChange={(e) => updateFilters({ minAltitude: e.target.value })}
                className={SELECT_CLASS}
              />
            </div>
            <div className="min-w-0 flex-1">
              <label htmlFor={`${editorId}-max`} className="mb-1 block text-neutral-400">Max altitude (m)</label>
              <input
                id={`${editorId}-max`}
                type="number"
                step="any"
                placeholder="Any"
                value={maxAltitude ?? ""}
                onChange={(e) => updateFilters({ maxAltitude: e.target.value })}
                className={SELECT_CLASS}
              />
            </div>
          </div>
        );

      case "storageLocationId":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Storage location</label>
            <select
              id={editorId}
              value={storageLocationId ?? ""}
              onChange={(e) => updateFilters({ storageLocationId: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">All locations</option>
              {locations.map((loc) => (
                <option key={loc.id} value={loc.id}>
                  {loc.name} ({loc.tier})
                </option>
              ))}
            </select>
          </div>
        );

      case "lifecycleState":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Lifecycle state</label>
            <select
              id={editorId}
              value={lifecycleState}
              onChange={(e) => updateFilters({ lifecycleState: e.target.value })}
              className={SELECT_CLASS}
            >
              <option value="">All except Trashed &amp; Archived</option>
              <option value="ACTIVE">ACTIVE</option>
              <option value="MISSING">MISSING</option>
              <option value="ARCHIVED">ARCHIVED</option>
              <option value="TRASHED">TRASHED</option>
              <option value="HIDDEN">HIDDEN</option>
            </select>
          </div>
        );

      case "graphStatus":
        return (
          <div>
            <label htmlFor={editorId} className="mb-1 block text-neutral-400">Graph status</label>
            <select
              id={editorId}
              value={unlinkedOnly ? "UNLINKED" : graphStatus}
              disabled={unlinkedOnly}
              onChange={(e) => updateFilters({ graphStatus: e.target.value, unlinkedOnly: null })}
              className={`${SELECT_CLASS} disabled:opacity-50`}
            >
              <option value="">All statuses</option>
              <option value="UNLINKED">UNLINKED</option>
              <option value="LINKED">LINKED</option>
              <option value="NEEDS_REVIEW">NEEDS_REVIEW</option>
              <option value="ROOT">ROOT</option>
            </select>
          </div>
        );

      default:
        return null;
    }
  };

  return (
    <div
      ref={bodyRef}
      role="dialog"
      aria-label={`Edit ${filterKey} filter`}
      className="absolute left-0 top-full z-50 mt-1.5 w-72 rounded-lg border border-neutral-700 bg-neutral-900 p-3 shadow-xl"
    >
      {renderControls()}
      <div className="mt-2.5 flex justify-end">
        <button
          type="button"
          onClick={onClose}
          className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700"
        >
          Done
        </button>
      </div>
    </div>
  );
}
