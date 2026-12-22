import { useEffect, useRef } from "react";
import LocationSelect from "../../components/LocationSelect";
import { usePeople } from "../../hooks/queries";
import { CHIP_EDITOR_LABELS } from "./filterItems";
import {
  COLOR_PROFILE_OPTIONS,
  FPS_OPTIONS,
  HDR_OPTIONS,
  LABEL_OPTIONS,
  MEDIA_TYPE_OPTIONS,
  QUALITY_THRESHOLDS,
} from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

const inputClass =
  "w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500";

// FilterChipEditor is the popover a chip or the + Filter menu opens for one
// filter. It uses the existing single-value controls; Esc closes it and
// returns focus to the chip, an outside click closes it, and the chip's own
// ✕ removes the filter.
export function FilterChipEditor({
  idPrefix,
  editorKey,
  anchorId,
  filters,
  search,
  onTypeChange,
  onClose,
}: {
  idPrefix: string;
  editorKey: string;
  anchorId: string;
  filters: Filters;
  search: SearchBox;
  onTypeChange: (value: string) => void;
  onClose: (returnFocus: boolean) => void;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const { data: peopleData } = usePeople();
  const label = CHIP_EDITOR_LABELS[editorKey] ?? editorKey;
  const fieldId = (suffix: string) => `${idPrefix}chip-${editorKey}-${suffix}`;

  useEffect(() => {
    dialogRef.current?.focus();
  }, []);

  useEffect(() => {
    const onPointer = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (!target) return;
      if (dialogRef.current?.contains(target)) return;
      const anchor = document.getElementById(anchorId);
      if (anchor?.contains(target)) return;
      onClose(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        // The sticky toolbar also closes on Escape; this one stops here.
        event.stopPropagation();
        onClose(true);
      }
    };
    document.addEventListener("mousedown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [anchorId, onClose]);

  const {
    cameraMake, cameraModel, cameraMakes, cameraModels, graphStatus, unlinkedOnly,
    lifecycleState, storageLocationId, locations, mediaType, minRating, label: colourLabel,
    fpsOption, hdr, colorProfile, minQuality, minAltitude, maxAltitude, tag, tagCounts,
    location, person, minLength, maxLength, invalidMin, invalidMax, invalidRange, updateFilters,
  } = filters;
  const { searchInput, commitSearch, onSearchChange } = search;

  let content: React.ReactNode;
  if (editorKey === "minRating") {
    content = (
      <>
        <label htmlFor={fieldId("rating")} className="block text-neutral-400 mb-1">Rating</label>
        <select
          id={fieldId("rating")}
          value={minRating || ""}
          onChange={(e) => {
            updateFilters({ minRating: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">Any rating</option>
          {[5, 4, 3, 2, 1].map((n) => (
            <option key={n} value={n}>
              {"★".repeat(n)}
              {n < 5 ? " or more" : ""}
            </option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "label") {
    content = (
      <>
        <label htmlFor={fieldId("label")} className="block text-neutral-400 mb-1">Colour label</label>
        <select
          id={fieldId("label")}
          value={colourLabel}
          onChange={(e) => {
            updateFilters({ label: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">Any label</option>
          {colourLabel && !LABEL_OPTIONS.some((l) => l.toLowerCase() === colourLabel.toLowerCase()) && (
            <option value={colourLabel}>{colourLabel}</option>
          )}
          {LABEL_OPTIONS.map((l) => (
            <option key={l} value={l}>{l}</option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "minQuality") {
    const thresholds =
      minQuality !== undefined && !QUALITY_THRESHOLDS.includes(minQuality)
        ? [...QUALITY_THRESHOLDS, minQuality].sort((a, b) => a - b)
        : QUALITY_THRESHOLDS;
    content = (
      <>
        <label htmlFor={fieldId("quality")} className="block text-neutral-400 mb-1">Minimum quality</label>
        <select
          id={fieldId("quality")}
          value={minQuality ?? ""}
          onChange={(e) => {
            updateFilters({ minQuality: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">None</option>
          {thresholds.map((score) => (
            <option key={score} value={score}>{score} / 100</option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "cameraMake") {
    content = (
      <>
        <label htmlFor={fieldId("camera-make")} className="block text-neutral-400 mb-1">Camera Make</label>
        <select
          id={fieldId("camera-make")}
          value={cameraMake}
          onChange={(e) => {
            updateFilters({ cameraMake: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">All Makes</option>
          {cameraMakes.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </>
    );
  } else if (editorKey === "cameraModel") {
    content = (
      <>
        <label htmlFor={fieldId("camera-model")} className="block text-neutral-400 mb-1">Camera Model</label>
        <select
          id={fieldId("camera-model")}
          value={cameraModel}
          onChange={(e) => {
            updateFilters({ cameraModel: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">All Cameras</option>
          {cameraModels.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </>
    );
  } else if (editorKey === "fps") {
    content = (
      <>
        <label htmlFor={fieldId("fps")} className="block text-neutral-400 mb-1">Frame rate</label>
        <select
          id={fieldId("fps")}
          value={fpsOption}
          onChange={(e) => {
            updateFilters({ fps: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">Any frame rate</option>
          {fpsOption && !FPS_OPTIONS.includes(fpsOption) && <option value={fpsOption}>{fpsOption} fps</option>}
          {FPS_OPTIONS.map((o) => (
            <option key={o} value={o}>{o} fps</option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "hdr") {
    content = (
      <>
        <label htmlFor={fieldId("hdr")} className="block text-neutral-400 mb-1">Dynamic range</label>
        <select
          id={fieldId("hdr")}
          value={hdr ?? ""}
          onChange={(e) => {
            updateFilters({ hdr: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">Any dynamic range</option>
          {HDR_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>{o.label}</option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "colorProfile") {
    content = (
      <>
        <label htmlFor={fieldId("color-profile")} className="block text-neutral-400 mb-1">Colour profile</label>
        <select
          id={fieldId("color-profile")}
          value={colorProfile ?? ""}
          onChange={(e) => {
            updateFilters({ colorProfile: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">Any colour profile</option>
          {COLOR_PROFILE_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>{o.label}</option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "altitude") {
    content = (
      <div className="flex gap-2">
        <div className="min-w-0 flex-1">
          <label htmlFor={fieldId("min-altitude")} className="block text-neutral-400 mb-1">Min altitude (m)</label>
          <input
            id={fieldId("min-altitude")}
            type="number"
            step="any"
            placeholder="Any"
            value={minAltitude ?? ""}
            onChange={(e) => updateFilters({ minAltitude: e.target.value })}
            className={inputClass}
          />
        </div>
        <div className="min-w-0 flex-1">
          <label htmlFor={fieldId("max-altitude")} className="block text-neutral-400 mb-1">Max altitude (m)</label>
          <input
            id={fieldId("max-altitude")}
            type="number"
            step="any"
            placeholder="Any"
            value={maxAltitude ?? ""}
            onChange={(e) => updateFilters({ maxAltitude: e.target.value })}
            className={inputClass}
          />
        </div>
      </div>
    );
  } else if (editorKey === "storageLocationId") {
    content = (
      <>
        <label htmlFor={fieldId("storage-location")} className="block text-neutral-400 mb-1">Storage Location</label>
        <select
          id={fieldId("storage-location")}
          value={storageLocationId ?? ""}
          onChange={(e) => {
            updateFilters({ storageLocationId: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">All Locations</option>
          {locations.map((loc) => (
            <option key={loc.id} value={loc.id}>{loc.name} ({loc.tier})</option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "lifecycleState") {
    content = (
      <>
        <label htmlFor={fieldId("lifecycle")} className="block text-neutral-400 mb-1">Lifecycle State</label>
        <select
          id={fieldId("lifecycle")}
          value={lifecycleState}
          onChange={(e) => {
            updateFilters({ lifecycleState: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">All except Trashed &amp; Archived</option>
          <option value="ACTIVE">ACTIVE</option>
          <option value="MISSING">MISSING</option>
          <option value="ARCHIVED">ARCHIVED</option>
          <option value="TRASHED">TRASHED</option>
          <option value="HIDDEN">HIDDEN</option>
        </select>
      </>
    );
  } else if (editorKey === "graphStatus") {
    content = (
      <>
        <label htmlFor={fieldId("graph-status")} className="block text-neutral-400 mb-1">Graph Status</label>
        <select
          id={fieldId("graph-status")}
          value={unlinkedOnly ? "UNLINKED" : graphStatus}
          disabled={unlinkedOnly}
          onChange={(e) => {
            updateFilters({ graphStatus: e.target.value, unlinkedOnly: null });
            if (!e.target.value) onClose(false);
          }}
          className={`${inputClass} disabled:opacity-50`}
        >
          <option value="">All Statuses</option>
          <option value="UNLINKED">UNLINKED</option>
          <option value="LINKED">LINKED</option>
          <option value="NEEDS_REVIEW">NEEDS_REVIEW</option>
          <option value="ROOT">ROOT</option>
        </select>
      </>
    );
  } else if (editorKey === "mediaType") {
    content = (
      <>
        <div id={fieldId("type-label")} className="mb-1 text-neutral-400">Type</div>
        <div role="group" aria-labelledby={fieldId("type-label")} className="flex flex-wrap rounded border border-neutral-700 bg-neutral-800 p-0.5">
          {MEDIA_TYPE_OPTIONS.map(({ value, label: typeLabel }) => {
            const active = (mediaType ?? "") === value;
            return (
              <button
                key={typeLabel}
                type="button"
                aria-pressed={active}
                onClick={() => {
                  onTypeChange(value);
                  onClose(false);
                }}
                className={`rounded px-2 py-1 focus-visible:outline focus-visible:outline-indigo-400 ${
                  active ? "bg-indigo-950 text-indigo-300" : "text-neutral-300 hover:bg-neutral-700"
                }`}
              >
                {typeLabel}
              </button>
            );
          })}
        </div>
      </>
    );
  } else if (editorKey === "person") {
    content = (
      <>
        <label htmlFor={fieldId("person")} className="block text-neutral-400 mb-1">Person</label>
        <select
          id={fieldId("person")}
          value={person}
          onChange={(e) => {
            updateFilters({ person: e.target.value });
            if (!e.target.value) onClose(false);
          }}
          className={inputClass}
        >
          <option value="">All people</option>
          {person && !(peopleData?.people ?? []).some((p) => p.name === person) && <option value={person}>{person}</option>}
          {(peopleData?.people ?? []).map((p) => (
            <option key={p.name} value={p.name}>{p.name} ({p.count})</option>
          ))}
        </select>
      </>
    );
  } else if (editorKey === "location") {
    content = (
      <>
        <label htmlFor={fieldId("location")} className="block text-neutral-400 mb-1">Location</label>
        <LocationSelect
          id={fieldId("location")}
          value={location}
          onChange={(value) => {
            updateFilters({ location: value });
            if (!value) onClose(false);
          }}
        />
      </>
    );
  } else if (editorKey === "minDuration" || editorKey === "maxDuration") {
    const isMin = editorKey === "minDuration";
    const invalid = invalidRange || (isMin ? invalidMin : invalidMax);
    content = (
      <>
        <label htmlFor={fieldId(editorKey)} className="block text-neutral-400 mb-1">
          {isMin ? "Min length" : "Max length"}
        </label>
        <input
          id={fieldId(editorKey)}
          type="text"
          placeholder={isMin ? "e.g. 30s" : "e.g. 1:30"}
          value={isMin ? minLength : maxLength}
          onChange={(e) => updateFilters({ [editorKey]: e.target.value })}
          aria-invalid={invalid || undefined}
          className={inputClass}
        />
      </>
    );
  } else if (editorKey === "tag") {
    const rows = tag && !tagCounts.some((row) => row.tag === tag) ? [{ tag, count: 0 }, ...tagCounts] : tagCounts;
    content = (
      <>
        <div className="mb-1 text-neutral-400">Tags</div>
        <div role="group" aria-label="Tag filters" className="flex flex-wrap gap-2">
          {rows.length === 0 ? (
            <p className="text-neutral-500">No tags yet.</p>
          ) : rows.map((row) => {
            const active = row.tag === tag;
            return (
              <button
                key={row.tag}
                type="button"
                aria-pressed={active}
                onClick={() => {
                  updateFilters({ tag: active ? null : row.tag });
                  if (active) onClose(false);
                }}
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
      </>
    );
  } else if (editorKey === "search" || editorKey === "smart") {
    content = (
      <>
        <label htmlFor={fieldId("search")} className="block text-neutral-400 mb-1">Search</label>
        <input
          id={fieldId("search")}
          type="search"
          value={searchInput}
          onChange={(e) => onSearchChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              commitSearch(searchInput);
            }
          }}
          className={inputClass}
        />
      </>
    );
  } else {
    content = <p className="text-neutral-400">No editor for this filter.</p>;
  }

  return (
    <div
      ref={dialogRef}
      role="dialog"
      aria-label={`${label} filter`}
      tabIndex={-1}
      className="absolute left-0 top-full z-50 mt-1 w-64 rounded border border-neutral-700 bg-neutral-900 p-3 text-xs shadow-lg focus:outline-none"
    >
      {content}
    </div>
  );
}
