import { useMemo } from "react";
import { FacetPicker } from "../../components/FacetPicker";
import { ORIGIN_OPTIONS, PUBLISHED_OPTIONS } from "../../lib/collectionParams";
import {
  MEDIA_TYPE_OPTIONS,
  QUALITY_THRESHOLDS,
} from "./options";
import { type useAssetListFilters } from "./useAssetListFilters";
import { type useAssetSearchBox } from "./useAssetSearchBox";

type Filters = ReturnType<typeof useAssetListFilters>;
type SearchBox = ReturnType<typeof useAssetSearchBox>;

const inputClass =
  "w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500";

const LIFECYCLE_STATES = ["ACTIVE", "MISSING", "ARCHIVED", "TRASHED", "HIDDEN"];

const PICK_OPTIONS = [
  { value: "pick", label: "Picked" },
  { value: "reject", label: "Rejected" },
] as const;

// FilterField is one filter's editor control, shared by the chip editor
// popover (FilterChipEditor) and the phone filter sheet (each listed inline).
export function FilterField({
  idPrefix,
  editorKey,
  filters,
  search,
  onTypeChange,
  onClose,
  locationLabel = "Place",
  durationErrorId,
}: {
  idPrefix: string;
  editorKey: string;
  filters: Filters;
  search: SearchBox;
  onTypeChange: (value: string) => void;
  onClose?: (returnFocus: boolean) => void;
  locationLabel?: string;
  durationErrorId?: string;
}) {
  const fieldId = (suffix: string) => `${idPrefix}chip-${editorKey}-${suffix}`;
  const {
    cameraMakeValues, cameraModelValues, graphStatusValues, unlinkedOnly,
    lifecycleStateValues, storageLocationIdValues, mediaType, pickValues, originValues, publishedValues, deviceValues, minRating, labelValues,
    fpsValues, hdrValues, colorProfileValues, minQuality, minAltitude, maxAltitude, tag, tagCounts,
    locationValues, personValues, minLength, maxLength, invalidMin, invalidMax, invalidRange,
    facetsData, updateFilters,
  } = filters;
  const { searchInput, commitSearch, onSearchChange } = search;
  const lifecycleFacetOptions = facetsData?.lifecycleState;
  const lifecycleOptions = useMemo(() => {
    const facetOptions = lifecycleFacetOptions ?? [];
    const counts = new Map(facetOptions.map((o) => [o.value, o.count]));
    return [
      ...LIFECYCLE_STATES.map((state) => ({
        value: state,
        label: state,
        count: counts.get(state),
      })),
      ...facetOptions.filter((o) => !LIFECYCLE_STATES.includes(o.value)),
    ];
  }, [lifecycleFacetOptions]);
  const flagFacetOptions = facetsData?.flag;
  const pickOptions = useMemo(() => {
    const counts = new Map((flagFacetOptions ?? []).map((o) => [o.value, o.count]));
    return PICK_OPTIONS.map((o) => ({
      value: o.value,
      label: o.label,
      count: counts.get(o.value),
    }));
  }, [flagFacetOptions]);
  const originFacetOptions = facetsData?.origin;
  const originOptions = useMemo(() => {
    const counts = new Map((originFacetOptions ?? []).map((o) => [o.value, o.count]));
    return ORIGIN_OPTIONS.map((o) => ({ value: o.value, label: o.label, count: counts.get(o.value) }));
  }, [originFacetOptions]);
  const closeOnEmpty = (value: string) => {
    if (!value) onClose?.(false);
  };

  if (editorKey === "pick") {
    return (
      <FacetPicker
        id={fieldId("pick")}
        label="Pick/reject flag"
        searchPlaceholder="Search pick/reject flags…"
        options={pickOptions}
        selected={pickValues}
        onChange={(next) => updateFilters({ pick: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        showZeroCounts
        inline
      />
    );
  } else if (editorKey === "published") {
    return (
      <FacetPicker
        id={fieldId("published")}
        label="Publish state"
        searchPlaceholder="Search publish states…"
        options={[...PUBLISHED_OPTIONS]}
        selected={publishedValues}
        onChange={(next) => updateFilters({ published: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "origin") {
    return (
      <FacetPicker
        id={fieldId("origin")}
        label="Origin"
        searchPlaceholder="Search origins…"
        options={originOptions}
        selected={originValues}
        onChange={(next) => updateFilters({ origin: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        showZeroCounts
        inline
      />
    );
  } else if (editorKey === "device") {
    return (
      <FacetPicker
        id={fieldId("device")}
        label="Device"
        searchPlaceholder="Search devices…"
        options={facetsData?.device ?? []}
        selected={deviceValues}
        onChange={(next) => updateFilters({ device: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "minRating") {
    const ratingOptions = facetsData?.rating ?? [];
    const hasRatingCounts = ratingOptions.length > 0;
    const ratingCount = (n: number) => ratingOptions.find((o) => o.value === String(n))?.count;
    return (
      <>
        <label htmlFor={fieldId("rating")} className="block text-neutral-400 mb-1">Rating</label>
        <select
          id={fieldId("rating")}
          value={minRating || ""}
          onChange={(e) => {
            updateFilters({ minRating: e.target.value });
            closeOnEmpty(e.target.value);
          }}
          className={inputClass}
        >
          <option value="">Any rating</option>
          {[5, 4, 3, 2, 1].map((n) => {
            const count = ratingCount(n);
            if (hasRatingCounts && (!count || count <= 0) && minRating !== n) return null;
            const stars = `${"★".repeat(n)}${n < 5 ? " or more" : ""}`;
            return (
              <option key={n} value={n}>
                {count !== undefined ? `${stars} · ${count.toLocaleString()}` : stars}
              </option>
            );
          })}
        </select>
      </>
    );
  } else if (editorKey === "label") {
    return (
      <FacetPicker
        id={fieldId("label")}
        label="Colour label"
        searchPlaceholder="Search labels…"
        options={facetsData?.label ?? []}
        selected={labelValues}
        onChange={(next) => updateFilters({ label: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "minQuality") {
    const thresholds =
      minQuality !== undefined && !QUALITY_THRESHOLDS.includes(minQuality)
        ? [...QUALITY_THRESHOLDS, minQuality].sort((a, b) => a - b)
        : QUALITY_THRESHOLDS;
    return (
      <>
        <label htmlFor={fieldId("quality")} className="block text-neutral-400 mb-1">Minimum quality</label>
        <select
          id={fieldId("quality")}
          value={minQuality ?? ""}
          onChange={(e) => {
            updateFilters({ minQuality: e.target.value });
            closeOnEmpty(e.target.value);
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
    return (
      <FacetPicker
        id={fieldId("camera-make")}
        label="Camera make"
        searchPlaceholder="Search camera makes…"
        options={facetsData?.cameraMake ?? []}
        selected={cameraMakeValues}
        onChange={(next) => updateFilters({ cameraMake: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "cameraModel") {
    return (
      <FacetPicker
        id={fieldId("camera-model")}
        label="Camera model"
        searchPlaceholder="Search camera models…"
        options={facetsData?.cameraModel ?? []}
        selected={cameraModelValues}
        onChange={(next) => updateFilters({ cameraModel: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "fps") {
    return (
      <FacetPicker
        id={fieldId("fps")}
        label="Frame rate"
        searchPlaceholder="Search frame rates…"
        options={facetsData?.fps ?? []}
        selected={fpsValues}
        onChange={(next) => updateFilters({ fps: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "hdr") {
    return (
      <FacetPicker
        id={fieldId("hdr")}
        label="Dynamic range"
        searchPlaceholder="Search dynamic range…"
        options={facetsData?.hdr ?? []}
        selected={hdrValues}
        onChange={(next) => updateFilters({ hdr: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "colorProfile") {
    return (
      <FacetPicker
        id={fieldId("color-profile")}
        label="Colour profile"
        searchPlaceholder="Search colour profiles…"
        options={facetsData?.colorProfile ?? []}
        selected={colorProfileValues}
        onChange={(next) => updateFilters({ colorProfile: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "altitude") {
    return (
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
    return (
      <FacetPicker
        id={fieldId("storage-location")}
        label="Storage location"
        searchPlaceholder="Search storage locations…"
        options={facetsData?.storageLocation ?? []}
        selected={storageLocationIdValues.map(String)}
        onChange={(next) => updateFilters({ storageLocationId: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "lifecycleState") {
    return (
      <FacetPicker
        id={fieldId("lifecycle")}
        label="Lifecycle state"
        searchPlaceholder="Search lifecycle states…"
        options={lifecycleOptions}
        selected={lifecycleStateValues}
        onChange={(next) => updateFilters({ lifecycleState: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        showZeroCounts
        inline
      />
    );
  } else if (editorKey === "graphStatus") {
    return (
      <FacetPicker
        id={fieldId("graph-status")}
        label="Graph status"
        searchPlaceholder="Search graph statuses…"
        options={facetsData?.graphStatus ?? []}
        selected={unlinkedOnly ? ["UNLINKED"] : graphStatusValues}
        disabled={unlinkedOnly}
        onChange={(next) => updateFilters({ graphStatus: next, unlinkedOnly: null })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "mediaType") {
    return (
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
                  onClose?.(false);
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
    return (
      <FacetPicker
        id={fieldId("person")}
        label="Person"
        searchPlaceholder="Search people…"
        options={facetsData?.person ?? []}
        selected={personValues}
        onChange={(next) => updateFilters({ person: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "location") {
    return (
      <FacetPicker
        id={fieldId("location")}
        label={locationLabel}
        searchPlaceholder="Search places…"
        options={facetsData?.location ?? []}
        selected={locationValues}
        onChange={(next) => updateFilters({ location: next })}
        onClose={onClose}
        autoFocus={Boolean(onClose)}
        inline
      />
    );
  } else if (editorKey === "minDuration" || editorKey === "maxDuration") {
    const isMin = editorKey === "minDuration";
    const invalid = invalidRange || (isMin ? invalidMin : invalidMax);
    return (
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
          aria-describedby={invalid && durationErrorId ? durationErrorId : undefined}
          className={inputClass}
        />
      </>
    );
  } else if (editorKey === "tag") {
    const rows = tag && !tagCounts.some((row) => row.tag === tag) ? [{ tag, count: 0 }, ...tagCounts] : tagCounts;
    return (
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
                  if (active) onClose?.(false);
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
    return (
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
  }
  return <p className="text-neutral-400">No editor for this filter.</p>;
}
