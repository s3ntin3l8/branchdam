import { lazy, Suspense, useState, type FormEvent } from "react";
import { Link } from "react-router";
import {
  useAssetLocation,
  useAssetLocationSuggestion,
  useAssetTrack,
  useConfig,
  useConfirmLocationSuggestion,
  useDeleteAssetLocation,
  usePutAssetLocation,
  useRejectLocationSuggestion,
} from "../hooks/queries";
import { useEffectiveTheme } from "../hooks/useEffectiveTheme";
import { tileUrlForTheme } from "../lib/mapTilePresets";
import { useMapRenderer } from "../hooks/useMapRenderer";
import Thumbnail from "./Thumbnail";
import { captureTimeTitle, formatCaptureTime } from "../lib/captureTime";
import { formatRelativeCapture, suggestionContextPoints } from "../lib/locationSuggestion";
import type { AssetLocation, AssetTrackGeoJSON, LocationSuggestion } from "../api/types";
import { thumbnailVersion } from "../lib/thumbnailVersion";

const TrackMap = lazy(() => import("./TrackMap"));
const LocationMap = lazy(() => import("./LocationMap"));

const MAP_CLASS = "isolate h-48 rounded-lg border border-neutral-800";
const COMPACT_MAP_CLASS = "isolate h-56 sm:h-72 rounded-lg border border-neutral-800";
// Pickers get more room: the point is found by panning and zooming, so a thin strip is tedious.
const PICK_MAP_CLASS = "isolate h-72 sm:h-96 max-h-[60vh] rounded-lg border border-neutral-800";

function parseCoord(input: string, min: number, max: number): number | null {
  if (input.trim() === "") return null;
  const n = Number(input);
  return Number.isFinite(n) && n >= min && n <= max ? n : null;
}

function AssetFlightTrack({
  track,
  currentTimeMs,
  onSeek,
}: {
  track: AssetTrackGeoJSON;
  currentTimeMs?: number;
  onSeek?: (ms: number) => void;
}) {
  // Only need map configuration once the asset has a track.
  const { data: config } = useConfig();
  const map = config?.map;
  const effectiveTheme = useEffectiveTheme();
  const tileUrl = tileUrlForTheme(map, effectiveTheme);
  const { vectorStyleUrl, vectorTerrainUrl, vectorThreeD } = useMapRenderer();
  const { distanceM, maxAltRel, maxAltAbs } = track.features[0].properties;

  return (
    <div className="mt-3 space-y-2">
      {map?.enabled && tileUrl && (
        <Suspense fallback={null}>
          <TrackMap
            tileUrl={tileUrl}
            attribution={map.attribution}
            vectorStyleUrl={vectorStyleUrl}
            vectorTerrainUrl={vectorTerrainUrl}
            vectorThreeD={vectorThreeD}
            track={track}
            label="Flight path map"
            className={MAP_CLASS}
            currentTimeMs={currentTimeMs}
            onSeek={onSeek}
          />
        </Suspense>
      )}
      <p className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-neutral-300">
        <span>Flight distance {distanceM.toFixed(0)} m</span>
        {maxAltRel != null ? (
          <span>Max altitude {maxAltRel.toFixed(1)} m above takeoff</span>
        ) : maxAltAbs != null ? (
          <span>Max altitude {maxAltAbs.toFixed(1)} m above sea level</span>
        ) : null}
      </p>
    </div>
  );
}

// City-states (Hong Kong, Singapore) geocode to the same name for city and
// country; show it once.
function sameName(a?: string | null, b?: string | null): boolean {
  return !!a && !!b && a.trim().toLowerCase() === b.trim().toLowerCase();
}

// Whole metres in the user's locale, with a true minus sign below sea level.
function formatMetres(m: number): string {
  const rounded = Math.round(m);
  const text = Math.abs(rounded).toLocaleString(undefined, { maximumFractionDigits: 0 });
  return `${rounded < 0 ? "\u2212" : ""}${text} m`;
}

// The single-point height a photo or clip states; drone videos show their
// track-derived figures instead.
function altitudeText(location: AssetLocation): string | null {
  const { altitudeM, relativeAltitudeM } = location;
  const parts: string[] = [];
  if (altitudeM != null) parts.push(`Altitude ${formatMetres(altitudeM)}`);
  if (relativeAltitudeM != null) {
    parts.push(
      altitudeM != null
        ? `${formatMetres(relativeAltitudeM)} above take-off`
        : `Altitude ${formatMetres(relativeAltitudeM)} above take-off`,
    );
  }
  return parts.length > 0 ? parts.join(" \u00b7 ") : null;
}

function AssetRef({ id }: { id: number }) {
  return (
    <Link to={`/assets/${id}`} className="text-brand hover:underline">
      asset #{id}
    </Link>
  );
}

function LocationSourceText({ location }: { location: AssetLocation }) {
  const [before, after] = location.estimatedFromNodeIds ?? [];
  switch (location.source) {
    case "exif":
      return <span>GPS from EXIF</span>;
    case "dji_srt":
      return <span>GPS from DJI flight log</span>;
    case "lineage":
      return location.sourceNodeId != null ? (
        <span>
          Inherited from <AssetRef id={location.sourceNodeId} />
        </span>
      ) : (
        <span>Inherited</span>
      );
    case "user":
      if (!location.estimated) return <span>Set manually</span>;
      if (before == null) return <span>From a clip shot nearby in time</span>;
      return after != null ? (
        <span>
          Between <AssetRef id={before} /> and <AssetRef id={after} />
        </span>
      ) : (
        <span>
          Same place as <AssetRef id={before} />
        </span>
      );
  }
}

// LocationSourceLabel says where the point comes from, and marks one that is
// only an estimate so it is not mistaken for a real position.
function LocationSourceLabel({ location }: { location: AssetLocation }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      {location.estimated && (
        <span
          className="rounded border border-amber-800/80 bg-amber-950/60 px-2 py-0.5 text-amber-300"
          title="Estimated from clips shot nearby in time and confirmed, not measured by GPS or placed by hand. Use Set location to place it exactly."
        >
          Estimated
        </span>
      )}
      <LocationSourceText location={location} />
    </span>
  );
}

function formatDelta(seconds: number): string {
  return seconds < 60 ? `${seconds} s` : `${Math.round(seconds / 60)} min`;
}

// A pending location suggestion for an asset without a location: the
// proposed point on the map, and the decision to take.
function LocationSuggestionReview({
  suggestion,
  mapOn,
  tileUrl,
  attribution,
  vectorStyleUrl,
  vectorTerrainUrl,
  vectorThreeD,
}: {
  suggestion: LocationSuggestion;
  mapOn: boolean;
  tileUrl: string;
  attribution?: string;
  vectorStyleUrl?: string;
  vectorTerrainUrl?: string;
  vectorThreeD?: boolean;
}) {
  const confirm = useConfirmLocationSuggestion();
  const reject = useRejectLocationSuggestion();
  const [adjusting, setAdjusting] = useState(false);
  const [pin, setPin] = useState<[number, number]>([suggestion.lat, suggestion.lon]);
  // Set once a decision succeeded: the buttons stay off while the invalidated
  // queries refetch, so a second click cannot send a conflicting decision.
  const [decided, setDecided] = useState(false);
  const busy = confirm.isPending || reject.isPending || decided;
  const error = confirm.error ?? reject.error;
  const contextPoints = suggestionContextPoints(suggestion);
  const moved = pin[0] !== suggestion.lat || pin[1] !== suggestion.lon;
  const buttonClass =
    "rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-50";

  return (
    <div className="space-y-2">
      {suggestion.mode === "interpolated" && suggestion.basisAfterNode ? (
        <div className="space-y-1 text-sm text-neutral-300">
          <p>Estimated between</p>
          <ul className="space-y-0.5 text-xs">
            {(
              [
                { node: suggestion.basisNode, side: "before" },
                { node: suggestion.basisAfterNode, side: "after" },
              ] as const
            ).map(({ node, side }) => (
              <li key={side} className="flex items-center gap-2">
                <Thumbnail
                  assetId={node.id}
                  thumbState={node.thumbState}
                  version={thumbnailVersion(node)}
                  alt=""
                  className="h-10 w-10 shrink-0 rounded object-cover"
                />
                <span>
                  <Link
                    to={`/assets/${node.id}`}
                    className="text-neutral-100 underline decoration-neutral-500 underline-offset-2 hover:decoration-neutral-200"
                  >
                    {node.fileName}
                  </Link>
                  <span className="text-neutral-500">
                    {" "}
                    &middot;{" "}
                    {node.capturedAtUnix ? (
                      <>
                        <span title={captureTimeTitle(node.captureUtcOffsetMin)}>
                          {formatCaptureTime(node.capturedAtUnix, node.captureUtcOffsetMin)}
                        </span>
                        {" \u00b7 "}
                      </>
                    ) : null}
                    {formatRelativeCapture(suggestion.node.capturedAtUnix, node.capturedAtUnix, side)}
                  </span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      ) : (
        <p className="text-sm text-neutral-300">
          Suggested from{" "}
          <Link to={`/assets/${suggestion.basisNodeId}`} className="text-neutral-100 underline decoration-neutral-500 underline-offset-2 hover:decoration-neutral-200">
            {suggestion.basisNode.fileName}
          </Link>
          {suggestion.captureDeltaSeconds != null && <>, shot {formatDelta(suggestion.captureDeltaSeconds)} apart</>}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-3 text-xs text-neutral-400">
        {suggestion.city && <span>{suggestion.city}{suggestion.country && !sameName(suggestion.country, suggestion.city) ? `, ${suggestion.country}` : ""}</span>}
        <span className="font-mono text-neutral-300">
          {(adjusting ? pin[0] : suggestion.lat).toFixed(4)}, {(adjusting ? pin[1] : suggestion.lon).toFixed(4)}
        </span>
      </div>
      {mapOn && (
        <div className="space-y-1">
          <Suspense fallback={null}>
            <LocationMap
              key={adjusting ? "adjust" : "view"}
              tileUrl={tileUrl}
              attribution={attribution}
              vectorStyleUrl={vectorStyleUrl}
              vectorTerrainUrl={vectorTerrainUrl}
              vectorThreeD={vectorThreeD}
              lat={adjusting ? pin[0] : suggestion.lat}
              lon={adjusting ? pin[1] : suggestion.lon}
              editable={adjusting}
              onPick={(lat, lon) => setPin([lat, lon])}
              variant="suggested"
              contextPoints={contextPoints}
              label="Suggested location map"
              className={MAP_CLASS}
            />
          </Suspense>
          {adjusting && (
            <p className="text-xs text-neutral-400">Click the map or drag the pin to move the suggestion.</p>
          )}
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {adjusting ? (
          <>
            <button
              type="button"
              disabled={busy}
              onClick={() => confirm.mutate({ id: suggestion.id, moved: { lat: pin[0], lon: pin[1] } }, { onSuccess: () => setDecided(true) })}
              className={buttonClass}
            >
              {confirm.isPending ? "Saving…" : "Confirm here"}
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                setAdjusting(false);
                setPin([suggestion.lat, suggestion.lon]);
              }}
              className="rounded border border-neutral-800 px-2.5 py-1 text-xs text-neutral-400 hover:text-neutral-200 disabled:opacity-50"
            >
              Cancel
            </button>
            {!moved && <span className="text-xs text-neutral-500">Pin is at the suggested point.</span>}
          </>
        ) : (
          <>
            <button type="button" disabled={busy} onClick={() => confirm.mutate({ id: suggestion.id }, { onSuccess: () => setDecided(true) })} className={buttonClass}>
              {confirm.isPending ? "Saving…" : "Confirm"}
            </button>
            {mapOn && (
              <button type="button" disabled={busy} onClick={() => setAdjusting(true)} className={buttonClass}>
                Adjust
              </button>
            )}
            <button type="button" disabled={busy} onClick={() => reject.mutate(suggestion.id, { onSuccess: () => setDecided(true) })} className={buttonClass}>
              {reject.isPending ? "Rejecting…" : "Reject"}
            </button>
          </>
        )}
      </div>
      {error && (
        <p role="alert" className="text-xs text-red-400">
          {error instanceof Error ? error.message : "Could not decide the suggestion."}
        </p>
      )}
    </div>
  );
}

interface AssetLocationPanelProps {
  assetId: number;
  currentTimeMs?: number;
  onSeek?: (ms: number) => void;
}

export default function AssetLocationPanel({
  assetId,
  currentTimeMs,
  onSeek,
}: AssetLocationPanelProps) {
  const { data, isLoading, isError } = useAssetLocation(assetId);
  // Both endpoints require an accessible asset. A null location still allows a track.
  const { data: track, isLoading: trackLoading } = useAssetTrack(data && !isError ? assetId : null);
  const { data: config } = useConfig();
  // The pending suggestion matters only while the asset has no location.
  const { data: suggestion } = useAssetLocationSuggestion(data && !data.location ? assetId : null);
  const putLocation = usePutAssetLocation(assetId);
  const deleteLocation = useDeleteAssetLocation(assetId);

  const [formOpen, setFormOpen] = useState(false);
  const [latInput, setLatInput] = useState("");
  const [lonInput, setLonInput] = useState("");
  const [validationError, setValidationError] = useState<string | null>(null);
  const [mapShown, setMapShown] = useState(false);

  const mapCfg = config?.map;
  const effectiveTheme = useEffectiveTheme();
  const themedTileUrl = tileUrlForTheme(mapCfg, effectiveTheme);
  const { vectorStyleUrl, vectorTerrainUrl, vectorThreeD } = useMapRenderer();
  const mapOn = !!(mapCfg?.enabled && themedTileUrl);
  const pinLat = parseCoord(latInput, -90, 90);
  const pinLon = parseCoord(lonInput, -180, 180);
  const hasPin = pinLat != null && pinLon != null;

  const loc = data?.location ?? null;
  const hasTrack = !!track?.features.length;
  // A suggestion for an asset that has been located since is stale.
  const showSuggestion = !!suggestion && suggestion.state === "NEEDS_REVIEW" && !suggestion.located && !loc;

  const openForm = () => {
    setLatInput(loc ? String(loc.lat) : "");
    setLonInput(loc ? String(loc.lon) : "");
    setValidationError(null);
    putLocation.reset();
    setFormOpen(true);
  };

  const pick = (lat: number, lon: number) => {
    setLatInput(lat.toFixed(5));
    setLonInput(lon.toFixed(5));
    setValidationError(null);
  };

  // Clicking the compact map of an unlocated asset starts an edit with that pin.
  const pickFromPreview = (lat: number, lon: number) => {
    openForm();
    pick(lat, lon);
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setValidationError(null);
    const lat = latInput.trim() === "" ? NaN : Number(latInput);
    const lon = lonInput.trim() === "" ? NaN : Number(lonInput);
    if (!Number.isFinite(lat) || !Number.isFinite(lon)) {
      setValidationError("Enter valid numeric coordinates.");
      return;
    }
    if (lat < -90 || lat > 90) {
      setValidationError("Latitude must be between -90 and 90.");
      return;
    }
    if (lon < -180 || lon > 180) {
      setValidationError("Longitude must be between -180 and 180.");
      return;
    }
    putLocation.mutate(
      { lat, lon },
      {
        onSuccess: () => {
          setFormOpen(false);
        },
      },
    );
  };

  return (
    <section>
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-medium text-neutral-400">Location</h2>
        <div className="flex flex-wrap items-center gap-2">
          {!formOpen && (
            <button
              type="button"
              onClick={openForm}
              className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-200 hover:bg-neutral-700"
            >
              Set location
            </button>
          )}
          {loc?.source === "user" && (
            <button
              type="button"
              onClick={() => deleteLocation.mutate()}
              disabled={deleteLocation.isPending}
              className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
            >
              {deleteLocation.isPending ? "Clearing…" : loc.estimated ? "Clear estimated location" : "Clear manual location"}
            </button>
          )}
        </div>
      </div>

      {isLoading ? (
        <p className="text-sm text-neutral-500">Loading location…</p>
      ) : isError ? (
        <p className="text-sm text-red-400">Failed to load location.</p>
      ) : !loc && showSuggestion && !formOpen ? (
        <LocationSuggestionReview
          key={suggestion.id}
          suggestion={suggestion}
          mapOn={mapOn}
          tileUrl={themedTileUrl}
          attribution={mapCfg?.attribution}
          vectorStyleUrl={vectorStyleUrl}
          vectorTerrainUrl={vectorTerrainUrl}
          vectorThreeD={vectorThreeD}
        />
      ) : !loc ? (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            <p className="text-sm text-neutral-500">No location.</p>
            {mapOn && !formOpen && (
              <button
                type="button"
                onClick={() => setMapShown((v) => !v)}
                aria-expanded={mapShown}
                className="text-xs text-brand hover:underline"
              >
                {mapShown ? "Hide map" : "Show map"}
              </button>
            )}
          </div>
          {mapOn && mapShown && !formOpen && (
            <div className="space-y-1">
              <Suspense fallback={null}>
                <LocationMap
                  tileUrl={themedTileUrl}
                  attribution={mapCfg!.attribution}
                  vectorStyleUrl={vectorStyleUrl}
                  vectorTerrainUrl={vectorTerrainUrl}
                  vectorThreeD={vectorThreeD}
                  editable
                  onPick={pickFromPreview}
                  label="Location map"
                  className={COMPACT_MAP_CLASS}
                />
              </Suspense>
              <p className="text-xs text-neutral-400">Click the map to set a location</p>
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            {loc.city && (
              <Link
                to={`/assets?location=${encodeURIComponent(loc.city)}`}
                className="rounded-full border border-neutral-700 bg-neutral-900 px-2.5 py-0.5 text-xs text-neutral-200 hover:border-neutral-500"
              >
                {loc.city}
              </Link>
            )}
            {loc.admin1 && <span className="text-xs text-neutral-400">{loc.admin1}</span>}
            {loc.country && !sameName(loc.country, loc.city) && (
              <Link
                to={`/assets?location=${encodeURIComponent(loc.country)}`}
                className="rounded-full border border-neutral-700 bg-neutral-900 px-2.5 py-0.5 text-xs text-neutral-200 hover:border-neutral-500"
              >
                {loc.country}
              </Link>
            )}
            {loc.places
              .filter((place) => !sameName(place.name, loc.city) && !sameName(place.name, loc.country))
              .map((place) => (
              <Link
                key={place.id}
                to={`/assets?location=${encodeURIComponent(place.name)}`}
                className="rounded-full border border-emerald-800/60 bg-emerald-950/60 px-2.5 py-0.5 text-xs text-emerald-300 hover:border-emerald-600"
              >
                {place.name}
              </Link>
            ))}
          </div>
          {!hasTrack && altitudeText(loc) && (
            <p className="text-xs text-neutral-300" data-testid="asset-altitude">
              {altitudeText(loc)}
            </p>
          )}
          <div className="flex flex-wrap items-center gap-3 text-xs text-neutral-400">
            <span className="font-mono text-neutral-300">
              {loc.lat.toFixed(4)}, {loc.lon.toFixed(4)}
            </span>
            <span>
              <LocationSourceLabel location={loc} />
            </span>
          </div>
          {mapOn && !trackLoading && !hasTrack && !formOpen && (
            <Suspense fallback={null}>
              <LocationMap
                tileUrl={themedTileUrl}
                attribution={mapCfg!.attribution}
                vectorStyleUrl={vectorStyleUrl}
                vectorTerrainUrl={vectorTerrainUrl}
                vectorThreeD={vectorThreeD}
                lat={loc.lat}
                lon={loc.lon}
                label="Location map"
                className={MAP_CLASS}
              />
            </Suspense>
          )}
        </div>
      )}

      {hasTrack && track ? (
        <AssetFlightTrack track={track} currentTimeMs={currentTimeMs} onSeek={onSeek} />
      ) : null}

      {deleteLocation.isError && (
        <p role="alert" className="mt-2 text-xs text-red-400">
          {deleteLocation.error instanceof Error ? deleteLocation.error.message : "Could not clear manual location."}
        </p>
      )}

      {formOpen && (
        <form onSubmit={handleSubmit} className="mt-3 flex flex-wrap items-end gap-2 rounded border border-neutral-800 bg-neutral-900/60 p-3">
          {mapOn && (
            <div className="w-full space-y-1">
              <Suspense fallback={null}>
                <LocationMap
                  tileUrl={themedTileUrl}
                  attribution={mapCfg!.attribution}
                  vectorStyleUrl={vectorStyleUrl}
                  vectorTerrainUrl={vectorTerrainUrl}
                  vectorThreeD={vectorThreeD}
                  lat={hasPin ? pinLat : null}
                  lon={hasPin ? pinLon : null}
                  editable
                  onPick={pick}
                  label="Pick location map"
                  className={PICK_MAP_CLASS}
                />
              </Suspense>
              <p className="text-xs text-neutral-400">
                Click the map to place the pin, then drag it to adjust.
                {" "}Or enter coordinates:
              </p>
            </div>
          )}
          <div>
            <label htmlFor="asset-location-lat" className="mb-1 block text-xs text-neutral-400">
              Latitude
            </label>
            <input
              id="asset-location-lat"
              type="number"
              step="any"
              value={latInput}
              onChange={(e) => setLatInput(e.target.value)}
              placeholder="-90..90"
              className="w-32 rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-sm text-neutral-200"
            />
          </div>
          <div>
            <label htmlFor="asset-location-lon" className="mb-1 block text-xs text-neutral-400">
              Longitude
            </label>
            <input
              id="asset-location-lon"
              type="number"
              step="any"
              value={lonInput}
              onChange={(e) => setLonInput(e.target.value)}
              placeholder="-180..180"
              className="w-32 rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-sm text-neutral-200"
            />
          </div>
          <button
            type="submit"
            disabled={putLocation.isPending}
            className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
          >
            {putLocation.isPending ? "Saving…" : "Save location"}
          </button>
          <button
            type="button"
            onClick={() => {
              setFormOpen(false);
              setValidationError(null);
            }}
            className="rounded border border-neutral-800 px-2.5 py-1 text-xs text-neutral-400 hover:text-neutral-200"
          >
            Cancel
          </button>
          {(validationError || putLocation.isError) && (
            <p role="alert" className="w-full text-xs text-red-400">
              {validationError ??
                (putLocation.error instanceof Error ? putLocation.error.message : "Could not save location.")}
            </p>
          )}
        </form>
      )}
    </section>
  );
}
