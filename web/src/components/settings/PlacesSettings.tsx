import { useState, type FormEvent } from "react";
import ConfirmDialog from "../ConfirmDialog";
import {
  useCreatePlace,
  useDeletePlace,
  useLocationFacets,
  usePlaces,
  useUpdatePlace,
} from "../../hooks/queries";
import type { Place, PlaceInput } from "../../api/types";

const MIN_RADIUS_M = 10;
const MAX_RADIUS_M = 50_000;

function validatePlaceInput(
  nameRaw: string,
  latRaw: string,
  lonRaw: string,
  radiusRaw: string,
): { value: PlaceInput } | { error: string } {
  const name = nameRaw.trim();
  if (!name) return { error: "Place name is required." };
  const lat = latRaw.trim() === "" ? NaN : Number(latRaw);
  const lon = lonRaw.trim() === "" ? NaN : Number(lonRaw);
  const radiusM = radiusRaw.trim() === "" ? NaN : Number(radiusRaw);
  if (!Number.isFinite(lat) || lat < -90 || lat > 90) {
    return { error: "Latitude must be between -90 and 90." };
  }
  if (!Number.isFinite(lon) || lon < -180 || lon > 180) {
    return { error: "Longitude must be between -180 and 180." };
  }
  if (!Number.isFinite(radiusM) || radiusM < MIN_RADIUS_M || radiusM > MAX_RADIUS_M) {
    return { error: `Radius must be between ${MIN_RADIUS_M} and ${MAX_RADIUS_M} metres.` };
  }
  return { value: { name, lat, lon, radiusM } };
}

interface PlaceFormProps {
  idPrefix: string;
  initial?: Place;
  submitLabel: string;
  pendingLabel: string;
  isPending: boolean;
  serverError: unknown;
  onSubmit: (input: PlaceInput) => void;
  onCancel?: () => void;
}

function PlaceForm({
  idPrefix,
  initial,
  submitLabel,
  pendingLabel,
  isPending,
  serverError,
  onSubmit,
  onCancel,
}: PlaceFormProps) {
  const [name, setName] = useState(initial?.name ?? "");
  const [lat, setLat] = useState(initial ? String(initial.lat) : "");
  const [lon, setLon] = useState(initial ? String(initial.lon) : "");
  const [radiusM, setRadiusM] = useState(initial ? String(initial.radiusM) : "500");
  const [validationError, setValidationError] = useState<string | null>(null);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setValidationError(null);
    const result = validatePlaceInput(name, lat, lon, radiusM);
    if ("error" in result) {
      setValidationError(result.error);
      return;
    }
    onSubmit(result.value);
  };

  const errorMessage =
    validationError ??
    (serverError ? (serverError instanceof Error ? serverError.message : String(serverError)) : null);

  return (
    <form onSubmit={handleSubmit} noValidate className="space-y-3">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
        <div>
          <label htmlFor={`${idPrefix}-name`} className="mb-1 block text-xs text-neutral-400">
            Name
          </label>
          <input
            id={`${idPrefix}-name`}
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="e.g. Home"
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-sm text-neutral-200"
          />
        </div>
        <div>
          <label htmlFor={`${idPrefix}-lat`} className="mb-1 block text-xs text-neutral-400">
            Latitude
          </label>
          <input
            id={`${idPrefix}-lat`}
            type="number"
            step="any"
            value={lat}
            onChange={(e) => setLat(e.target.value)}
            placeholder="-90..90"
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-sm text-neutral-200"
          />
        </div>
        <div>
          <label htmlFor={`${idPrefix}-lon`} className="mb-1 block text-xs text-neutral-400">
            Longitude
          </label>
          <input
            id={`${idPrefix}-lon`}
            type="number"
            step="any"
            value={lon}
            onChange={(e) => setLon(e.target.value)}
            placeholder="-180..180"
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-sm text-neutral-200"
          />
        </div>
        <div>
          <label htmlFor={`${idPrefix}-radius`} className="mb-1 block text-xs text-neutral-400">
            Radius (m)
          </label>
          <input
            id={`${idPrefix}-radius`}
            type="number"
            step="1"
            min={MIN_RADIUS_M}
            max={MAX_RADIUS_M}
            value={radiusM}
            onChange={(e) => setRadiusM(e.target.value)}
            className="w-full rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-sm text-neutral-200"
          />
        </div>
      </div>

      {errorMessage && (
        <p role="alert" className="text-xs text-red-400">
          {errorMessage}
        </p>
      )}

      <div className="flex items-center gap-2">
        <button
          type="submit"
          disabled={isPending}
          className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          {isPending ? pendingLabel : submitLabel}
        </button>
        {onCancel && (
          <button
            type="button"
            onClick={onCancel}
            className="rounded border border-neutral-800 px-3 py-1.5 text-xs text-neutral-400 hover:text-neutral-200"
          >
            Cancel
          </button>
        )}
      </div>
    </form>
  );
}

export function PlacesSettings() {
  const { data: placesData, isLoading, isError } = usePlaces();
  const {
    data: facetsData,
    isLoading: facetsLoading,
    isError: facetsError,
  } = useLocationFacets();
  const createPlace = useCreatePlace();
  const updatePlace = useUpdatePlace();
  const deletePlace = useDeletePlace();

  const [createOpen, setCreateOpen] = useState(false);
  const [editingId, setEditingId] = useState<number | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Place | null>(null);

  const countByPlaceId = new Map<number, number>();
  for (const p of facetsData?.places ?? []) {
    countByPlaceId.set(p.id, p.count);
  }

  const places = placesData?.places ?? [];

  return (
    <div className="space-y-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <div className="flex items-center justify-between gap-2">
        <p className="text-sm text-neutral-400">
          Named geofences matched against asset GPS coordinates.
        </p>
        {!createOpen && (
          <button
            type="button"
            onClick={() => {
              createPlace.reset();
              setCreateOpen(true);
            }}
            className="shrink-0 rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs font-medium text-neutral-200 hover:bg-neutral-700"
          >
            Add place
          </button>
        )}
      </div>

      {createOpen && (
        <div className="rounded border border-neutral-800 bg-neutral-950/40 p-3">
          <PlaceForm
            idPrefix="create-place"
            submitLabel="Create place"
            pendingLabel="Creating…"
            isPending={createPlace.isPending}
            serverError={createPlace.isError ? createPlace.error : null}
            onSubmit={(body) => {
              createPlace.mutate(body, {
                onSuccess: () => setCreateOpen(false),
              });
            }}
            onCancel={() => {
              createPlace.reset();
              setCreateOpen(false);
            }}
          />
        </div>
      )}

      {isLoading ? (
        <p className="text-sm text-neutral-500">Loading places…</p>
      ) : isError ? (
        <p className="text-sm text-red-400">Failed to load places.</p>
      ) : places.length === 0 ? (
        <p className="text-sm text-neutral-500">No named places yet.</p>
      ) : (
        <ul className="divide-y divide-neutral-800" aria-label="Named places">
          {places.map((place) => {
            const assetCount =
              facetsLoading || facetsError ? null : (countByPlaceId.get(place.id) ?? 0);
            const isEditing = editingId === place.id;
            return (
              <li key={place.id} className="py-3 first:pt-0 last:pb-0">
                {isEditing ? (
                  <PlaceForm
                    idPrefix={`edit-place-${place.id}`}
                    initial={place}
                    submitLabel="Save place"
                    pendingLabel="Saving…"
                    isPending={updatePlace.isPending}
                    serverError={updatePlace.isError ? updatePlace.error : null}
                    onSubmit={(body) => {
                      updatePlace.mutate(
                        { id: place.id, body },
                        { onSuccess: () => setEditingId(null) },
                      );
                    }}
                    onCancel={() => {
                      updatePlace.reset();
                      setEditingId(null);
                    }}
                  />
                ) : (
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="space-y-0.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-medium text-neutral-200">{place.name}</span>
                        <span className="text-xs text-neutral-400">
                          {assetCount === null
                            ? "—"
                            : `${assetCount} asset${assetCount === 1 ? "" : "s"}`}
                        </span>
                      </div>
                      <p className="font-mono text-xs text-neutral-500">
                        {place.lat.toFixed(4)}, {place.lon.toFixed(4)} · {place.radiusM} m
                      </p>
                    </div>
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        onClick={() => {
                          updatePlace.reset();
                          setEditingId(place.id);
                        }}
                        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-200 hover:bg-neutral-700"
                      >
                        Edit
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          deletePlace.reset();
                          setDeleteTarget(place);
                        }}
                        className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-red-400 hover:bg-neutral-700"
                      >
                        Delete
                      </button>
                    </div>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}

      {deleteTarget && (
        <ConfirmDialog
          titleId="delete-place-title"
          title="Delete Place"
          body={
            <p>
              Delete <strong className="text-neutral-200">{deleteTarget.name}</strong>? Assets will no longer be
              matched to this named place.
            </p>
          }
          confirmLabel="Delete"
          pendingLabel="Deleting…"
          isPending={deletePlace.isPending}
          error={deletePlace.isError ? deletePlace.error : undefined}
          errorLabel="Delete failed"
          onConfirm={() => {
            deletePlace.mutate(deleteTarget.id, {
              onSuccess: () => setDeleteTarget(null),
            });
          }}
          onCancel={() => {
            deletePlace.reset();
            setDeleteTarget(null);
          }}
        />
      )}
    </div>
  );
}
