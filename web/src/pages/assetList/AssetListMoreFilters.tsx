import { type useAssetListFilters } from "./useAssetListFilters";
import {
  COLOR_PROFILE_OPTIONS,
  FPS_OPTIONS,
  HDR_OPTIONS,
  LABEL_OPTIONS,
  QUALITY_THRESHOLDS,
} from "./options";

type Filters = ReturnType<typeof useAssetListFilters>;

export function AssetListMoreFilters({
  idPrefix,
  myUserID,
  filters,
}: {
  idPrefix: string;
  myUserID: number;
  filters: Filters;
}) {
  const {
    tagCounts, tag, updateFilters, cameraMake, cameraModel, cameraMakes, cameraModels,
    graphStatus, unlinkedOnly, lifecycleState, storageLocationId, locations, minRating, label,
    fpsOption, hdr, colorProfile, smartAvailable, minQuality, minAltitude, maxAltitude,
    hasMetadataConflicts, editedNotExported, undescribed, effectiveMyUploads,
  } = filters;
  return (
    <>
      {(tagCounts.length > 0 || tag) && (
        <div className="flex flex-wrap gap-2" aria-label="Tag filters">
          {(tag && !tagCounts.some((row) => row.tag === tag) ? [{ tag, count: 0 }, ...tagCounts] : tagCounts).map((row) => {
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
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4 items-end">
        {/* Camera Make */}
        <div>
          <label htmlFor={`${idPrefix}camera-make-filter`} className="block text-neutral-400 mb-1">Camera Make</label>
          <select
            id={`${idPrefix}camera-make-filter`}
            value={cameraMake}
            onChange={(e) => updateFilters({ cameraMake: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All Makes</option>
            {cameraMakes.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </div>

        {/* Camera Model */}
        <div>
          <label htmlFor={`${idPrefix}camera-model-filter`} className="block text-neutral-400 mb-1">Camera Model</label>
          <select
            id={`${idPrefix}camera-model-filter`}
            value={cameraModel}
            onChange={(e) => updateFilters({ cameraModel: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All Cameras</option>
            {cameraModels.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </div>

        {/* Graph Status */}
        <div>
          <label htmlFor={`${idPrefix}graph-status-filter`} className="block text-neutral-400 mb-1">Graph Status</label>
          <select
            id={`${idPrefix}graph-status-filter`}
            value={unlinkedOnly ? "UNLINKED" : graphStatus}
            disabled={unlinkedOnly}
            onChange={(e) => updateFilters({ graphStatus: e.target.value, unlinkedOnly: null })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500 disabled:opacity-50"
          >
            <option value="">All Statuses</option>
            <option value="UNLINKED">UNLINKED</option>
            <option value="LINKED">LINKED</option>
            <option value="NEEDS_REVIEW">NEEDS_REVIEW</option>
            <option value="ROOT">ROOT</option>
          </select>
        </div>

        {/* Lifecycle State */}
        <div>
          <label htmlFor={`${idPrefix}lifecycle-state-filter`} className="block text-neutral-400 mb-1">Lifecycle State</label>
          <select
            id={`${idPrefix}lifecycle-state-filter`}
            value={lifecycleState}
            onChange={(e) => updateFilters({ lifecycleState: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All except Trashed &amp; Archived</option>
            <option value="ACTIVE">ACTIVE</option>
            <option value="MISSING">MISSING</option>
            <option value="ARCHIVED">ARCHIVED</option>
            <option value="TRASHED">TRASHED</option>
            <option value="HIDDEN">HIDDEN</option>
          </select>
        </div>

        {/* Storage Location */}
        <div>
          <label htmlFor={`${idPrefix}storage-location-filter`} className="block text-neutral-400 mb-1">Storage Location</label>
          <select
            id={`${idPrefix}storage-location-filter`}
            value={storageLocationId ?? ""}
            onChange={(e) => updateFilters({ storageLocationId: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">All Locations</option>
            {locations.map((loc) => (
              <option key={loc.id} value={loc.id}>
                {loc.name} ({loc.tier})
              </option>
            ))}
          </select>
        </div>

        {/* The file's own star rating and colour label (XMP). */}
        <div>
          <label htmlFor={`${idPrefix}rating-filter`} className="block text-neutral-400 mb-1">Rating</label>
          <select
            id={`${idPrefix}rating-filter`}
            value={minRating || ""}
            onChange={(e) => updateFilters({ minRating: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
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
        <div>
          <label htmlFor={`${idPrefix}label-filter`} className="block text-neutral-400 mb-1">Colour label</label>
          <select
            id={`${idPrefix}label-filter`}
            value={label}
            onChange={(e) => updateFilters({ label: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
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

        {/* The video's own frame rate and dynamic range (ffprobe). */}
        <div>
          <label htmlFor={`${idPrefix}fps-filter`} className="block text-neutral-400 mb-1">Frame rate</label>
          <select
            id={`${idPrefix}fps-filter`}
            value={fpsOption}
            onChange={(e) => updateFilters({ fps: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any frame rate</option>
            {fpsOption && !FPS_OPTIONS.includes(fpsOption) && <option value={fpsOption}>{fpsOption} fps</option>}
            {FPS_OPTIONS.map((o) => (
              <option key={o} value={o}>
                {o} fps
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor={`${idPrefix}hdr-filter`} className="block text-neutral-400 mb-1">Dynamic range</label>
          <select
            id={`${idPrefix}hdr-filter`}
            value={hdr ?? ""}
            onChange={(e) => updateFilters({ hdr: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any dynamic range</option>
            {HDR_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor={`${idPrefix}color-profile-filter`} className="block text-neutral-400 mb-1">Colour profile</label>
          <select
            id={`${idPrefix}color-profile-filter`}
            value={colorProfile ?? ""}
            onChange={(e) => updateFilters({ colorProfile: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
          >
            <option value="">Any colour profile</option>
            {COLOR_PROFILE_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>

        {smartAvailable && (
          <div>
            <label htmlFor={`${idPrefix}quality-filter`} className="block text-neutral-400 mb-1">Minimum quality</label>
            <select
              id={`${idPrefix}quality-filter`}
              value={minQuality ?? ""}
              onChange={(e) => updateFilters({ minQuality: e.target.value })}
              className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500"
            >
              <option value="">None</option>
              {(minQuality !== undefined && !QUALITY_THRESHOLDS.includes(minQuality)
                ? [...QUALITY_THRESHOLDS, minQuality].sort((a, b) => a - b)
                : QUALITY_THRESHOLDS
              ).map((score) => (
                <option key={score} value={score}>{score} / 100</option>
              ))}
            </select>
          </div>
        )}

        <div>
          <label htmlFor={`${idPrefix}min-altitude-filter`} className="block text-neutral-400 mb-1">Min altitude (m)</label>
          <input
            id={`${idPrefix}min-altitude-filter`}
            type="number"
            step="any"
            placeholder="Any"
            value={minAltitude ?? ""}
            onChange={(e) => updateFilters({ minAltitude: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
          />
        </div>

        <div>
          <label htmlFor={`${idPrefix}max-altitude-filter`} className="block text-neutral-400 mb-1">Max altitude (m)</label>
          <input
            id={`${idPrefix}max-altitude-filter`}
            type="number"
            step="any"
            placeholder="Any"
            value={maxAltitude ?? ""}
            onChange={(e) => updateFilters({ maxAltitude: e.target.value })}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 placeholder-neutral-500 focus:outline-none focus:border-neutral-500"
          />
        </div>

        <label className="flex items-center gap-2 pb-2 font-medium text-neutral-300 select-none cursor-pointer">
          <input
            type="checkbox"
            checked={hasMetadataConflicts}
            onChange={(e) => updateFilters({ hasMetadataConflicts: e.target.checked ? "true" : null })}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          Has metadata conflicts
        </label>

        <label className="flex items-center gap-2 pb-2 font-medium text-neutral-300 select-none cursor-pointer">
          <input
            type="checkbox"
            checked={editedNotExported}
            onChange={(e) => updateFilters({ editedNotExported: e.target.checked ? "true" : null })}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          Edited, not exported
        </label>

        {/* Unlinked Only Checkbox */}
        <div className="flex items-center pb-2 space-x-2">
          <input
            type="checkbox"
            id={`${idPrefix}unlinked-only-checkbox`}
            checked={unlinkedOnly}
            onChange={(e) =>
              updateFilters({
                unlinkedOnly: e.target.checked ? "true" : null,
                graphStatus: null,
              })
            }
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          <label htmlFor={`${idPrefix}unlinked-only-checkbox`} className="text-neutral-300 font-medium select-none cursor-pointer">
            Unlinked Only
          </label>
        </div>

        {/* Undescribed Only Checkbox: assets with no description from
            any source (user or assistant). */}
        <div className="flex items-center pb-2 space-x-2">
          <input
            type="checkbox"
            id={`${idPrefix}undescribed-checkbox`}
            checked={undescribed}
            onChange={(e) => updateFilters({ undescribed: e.target.checked ? "true" : null })}
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
          />
          <label htmlFor={`${idPrefix}undescribed-checkbox`} className="text-neutral-300 font-medium select-none cursor-pointer">
            Undescribed Only
          </label>
        </div>

        {/* My Uploads Checkbox. Disabled when the request has no
            resolved attribution user id (machine/anonymous
            principal, or a deployment that hasn't wired attribution)
            -- the filter would be a no-op in that case. */}
        <div className="flex items-center pb-2 space-x-2">
          <input
            type="checkbox"
            id={`${idPrefix}my-uploads-checkbox`}
            checked={effectiveMyUploads}
            disabled={myUserID === 0}
            onChange={(e) =>
              updateFilters({
                myUploads: e.target.checked ? "true" : null,
              })
            }
            className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0 disabled:opacity-40"
          />
          <label
            htmlFor={`${idPrefix}my-uploads-checkbox`}
            className={`font-medium select-none cursor-pointer ${myUserID === 0 ? "text-neutral-500" : "text-neutral-300"}`}
            title={myUserID === 0 ? "Attribution isn't wired for this request" : undefined}
          >
            My Uploads
          </label>
        </div>
      </div>
    </>
  );
}
