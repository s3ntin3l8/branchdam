import { useCallback, useRef, useState } from "react";
import { useParams, useSearchParams, Link } from "react-router";
import {
  useAsset,
  useAssetLineage,
  useAssetSyncStatus,
  useRetrySync,
  useSimilarAssets,
  useSmartSearchStatus,
} from "../hooks/queries";
import AssetGraphCanvas from "../components/AssetGraphCanvas";
import AssetCaptureTime from "../components/AssetCaptureTime";
import AssetCatalogEdits from "../components/AssetCatalogEdits";
import AssetMediaPreview from "../components/AssetMediaPreview";
import FrameSetPreview from "../components/FrameSetPreview";
import ListStepper from "../components/ListStepper";
import Thumbnail from "../components/Thumbnail";
import AssetEnrichmentStatus from "../components/AssetEnrichmentStatus";
import AssetPeoplePanel from "../components/AssetPeoplePanel";
import AssetCompanionsPanel from "../components/AssetCompanionsPanel";
import AssetFinalsPanel from "../components/AssetFinalsPanel";
import AssetProcessingPanel from "../components/AssetProcessingPanel";
import AssetPublishPanel from "../components/AssetPublishPanel";
import AssetFieldsPanel from "../components/AssetFieldsPanel";
import AssetLocationPanel from "../components/AssetLocationPanel";
import AssetTagsPanel from "../components/AssetTagsPanel";
import AddToCollectionButton from "../components/AddToCollectionButton";
import { AssetQualityBadge } from "../components/AssetQuality";
import { formatBytes } from "../lib/formatBytes";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { storedAssetsPath } from "../lib/assetView";
import AssetInheritMetadataControl from "./assetDetail/InheritMetadataControl";
import AssetPruneControl from "./assetDetail/PruneControl";
import AssetDeleteControl from "./assetDetail/DeleteControl";
import AssetMetadataInspector from "./assetDetail/MetadataInspector";
import { errorMessage } from "../lib/errorMessage";

function Field({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="grid grid-cols-3 gap-2 py-1 text-sm">
      <dt className="text-neutral-500">{label}</dt>
      <dd className="col-span-2 break-all font-mono text-neutral-200">{value ?? "—"}</dd>
    </div>
  );
}

function DetailMessage({
  title,
  tone = "neutral",
  children,
}: {
  title: string;
  tone?: "neutral" | "error";
  children: React.ReactNode;
}) {
  return (
    <div className="p-6">
      <h1 className={`mb-2 text-lg font-semibold ${tone === "error" ? "text-red-400" : "text-neutral-100"}`}>{title}</h1>
      <div className="mb-4 text-sm text-neutral-400">{children}</div>
      <Link to={storedAssetsPath()} className="text-sm text-brand hover:underline">
        Back to assets
      </Link>
    </div>
  );
}

// The route reuses this page across /assets/:id changes, so every control's
// local state (an open inherit preview, a planned purge, a trash dialog, the
// metadata filter) would otherwise carry over to the next asset and its
// confirm would act on that asset under the previous one's plan. Keying the
// page by the id remounts it per asset (which also stops a playing video).
export default function AssetDetailPage() {
  const { id } = useParams<{ id: string }>();
  return (
    <div>
      <ListStepper assetId={assetIdFrom(id)} />
      <AssetDetailPageForAsset key={id} id={id} />
    </div>
  );
}

// Only a positive integer is an asset id; anything else (a node UUID, a
// typo) stays undefined so no query fires for /assets/NaN.
function assetIdFrom(id: string | undefined): number | undefined {
  const parsed = id ? Number(id) : NaN;
  return Number.isInteger(parsed) && parsed > 0 ? parsed : undefined;
}

function AssetDetailPageForAsset({ id }: { id: string | undefined }) {
  const assetId = assetIdFrom(id);
  const [searchParams, setSearchParams] = useSearchParams();

  // The lineage route takes `Depth int`: a fractional ?depth=2.5 would
  // be a 400, so like the id it must be a whole number in range.
  const rawDepth = Number(searchParams.get("depth"));
  const depth = Number.isInteger(rawDepth) && rawDepth >= 1 && rawDepth <= 5 ? rawDepth : 2;
  const rawStartMs = searchParams.get("startMs");
  const startMs = rawStartMs && /^\d+$/.test(rawStartMs) ? Number(rawStartMs) : NaN;
  const initialStartMs = Number.isSafeInteger(startMs) ? startMs : 0;

  const [playbackState, setPlaybackState] = useState<{ assetId: number | undefined; ms: number }>({
    assetId,
    ms: initialStartMs,
  });
  const seekRef = useRef<((ms: number) => void) | null>(null);
  const currentTimeMs = playbackState.assetId === assetId ? playbackState.ms : initialStartMs;

  const handleTimeUpdate = useCallback(
    (ms: number) => setPlaybackState({ assetId, ms }),
    [assetId],
  );
  const handleRegisterSeek = useCallback((seek: ((ms: number) => void) | null) => {
    seekRef.current = seek;
  }, []);
  const handleSeek = useCallback(
    (ms: number) => {
      seekRef.current?.(ms);
      setPlaybackState({ assetId, ms });
    },
    [assetId],
  );

  const { data: asset, isLoading, isError, error, refetch, isFetching } = useAsset(assetId);
  const { data: lineage, isLoading: isLineageLoading } = useAssetLineage(assetId, depth);
  const { data: sync, isLoading: isSyncLoading } = useAssetSyncStatus(assetId);
  const { data: similar, isLoading: isSimilarLoading, isError: isSimilarError } = useSimilarAssets(assetId);
  const { data: smartStatus } = useSmartSearchStatus({ enabled: Boolean(similar?.assets.length) });
  const retrySync = useRetrySync();

  if (assetId === undefined) {
    return (
      <DetailMessage title="Invalid asset id">
        Asset pages are addressed by numeric id (for example <code>/assets/42</code>).
      </DetailMessage>
    );
  }
  if (isLoading) return <div className="p-6 text-neutral-400">Loading…</div>;
  if (isError || !asset) {
    // Only a 404 means the asset doesn't exist. Anything else (a 5xx, a
    // dropped connection, a 403) says nothing about the asset, so it gets
    // its own message and a retry rather than a misleading "not found".
    // Duck-typed on .status (as App.tsx does) rather than instanceof
    // ApiError, so a mocked api module needn't re-export the class.
    if ((error as { status?: unknown } | null)?.status === 404) {
      return <DetailMessage title="Asset not found">There is no asset with id {assetId}.</DetailMessage>;
    }
    return (
      <DetailMessage title="Couldn't load this asset" tone="error">
        <span className="block">{error instanceof Error ? error.message : "The server didn't return the asset."}</span>
        <button
          type="button"
          onClick={() => void refetch()}
          disabled={isFetching}
          className="mt-3 rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
        >
          {isFetching ? "Retrying…" : "Retry"}
        </button>
      </DetailMessage>
    );
  }

  const handleDepthChange = (newDepth: number) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.set("depth", String(newDepth));
      return next;
    });
  };

  return (
    <div className="space-y-6 p-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 items-start gap-4">
          <Thumbnail
            assetId={asset.id}
            thumbState={asset.thumbState}
            alt={asset.fileName}
            version={thumbnailVersion(asset)}
            className="h-24 w-24 shrink-0 rounded-lg object-cover"
          />
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="break-all text-xl font-semibold text-neutral-100">{asset.fileName}</h1>
              {asset.orphanedCompanion && (
                <span
                  className="rounded px-1.5 py-0.5 text-[10px] font-medium bg-amber-950 text-amber-300 border border-amber-800/60"
                  title="Companion file whose parent is missing, trashed or archived"
                >
                  Orphaned
                </span>
              )}
            </div>
            <p className="break-all text-sm text-neutral-400">{asset.filePath}</p>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {asset.lifecycleState !== "ARCHIVED" && asset.lifecycleState !== "TRASHED" && (
            <AddToCollectionButton resolveIds={async () => [asset.id]} />
          )}
          <AssetPruneControl asset={asset} />
          <AssetDeleteControl asset={asset} />
        </div>
      </div>

      {asset.duplicateCopies.length > 0 && (
        <section aria-labelledby="asset-copies-heading">
          <h2 id="asset-copies-heading" className="mb-2 text-sm font-medium text-neutral-400">Also stored at</h2>
          <ul className="divide-y divide-neutral-800 rounded border border-neutral-800 px-3 text-sm">
            {asset.duplicateCopies.map((copy) => (
              <li key={`${copy.storageLocation}:${copy.path}`} className="py-2">
                <p className="font-medium text-neutral-200">{copy.storageLocation}</p>
                <p className="break-all text-neutral-400">{copy.path}</p>
              </li>
            ))}
          </ul>
        </section>
      )}

      <AssetCompanionsPanel assetId={asset.id} lineage={lineage} />
      <AssetFinalsPanel assetId={asset.id} lineage={lineage} />
      <AssetEnrichmentStatus assetId={asset.id} />

      <AssetProcessingPanel assetId={asset.id} />

      <AssetCatalogEdits asset={asset} />

      <AssetPublishPanel key={asset.id} assetId={asset.id} publishState={asset.publishState} />

      <AssetFieldsPanel assetId={asset.id} />

      <AssetTagsPanel assetId={asset.id} />

      <AssetLocationPanel
        assetId={asset.id}
        currentTimeMs={currentTimeMs}
        onSeek={handleSeek}
      />
      <AssetPeoplePanel assetId={asset.id} />

      <section>
        <h2 className="mb-2 text-sm font-medium text-neutral-400">Media Preview</h2>
        {asset.frameSet ? (
          <FrameSetPreview
            asset={asset}
            lineage={lineage}
            startMs={Number.isSafeInteger(startMs) ? startMs : undefined}
            onTimeUpdate={handleTimeUpdate}
            onRegisterSeek={handleRegisterSeek}
          />
        ) : (
          <AssetMediaPreview
            asset={asset}
            lineage={lineage}
            startMs={Number.isSafeInteger(startMs) ? startMs : undefined}
            onTimeUpdate={handleTimeUpdate}
            onRegisterSeek={handleRegisterSeek}
          />
        )}
        <AssetCaptureTime asset={asset} />
      </section>

      <section>
        <h2 className="mb-2 text-sm font-medium text-neutral-400">Similar</h2>
        {isSimilarLoading ? (
          <p className="text-sm text-neutral-500">Loading similar assets…</p>
        ) : isSimilarError ? (
          <p className="text-sm text-neutral-500">Couldn't load similar assets.</p>
        ) : similar?.reason === "no_perceptual_hash" ? (
          <p className="text-sm text-neutral-500">This asset has no perceptual hash.</p>
        ) : similar && similar.assets.length > 0 ? (
          <ul className="grid grid-cols-2 gap-3 sm:grid-cols-4 lg:grid-cols-6">
            {similar.assets.map((item) => (
              <li key={item.id}>
                <Link
                  to={`/assets/${item.id}`}
                  className="block rounded border border-neutral-800 p-2 hover:border-neutral-600"
                >
                  <Thumbnail
                    assetId={item.id}
                    thumbState={item.thumbState}
                    version={thumbnailVersion(item)}
                    alt={item.fileName}
                    className="h-20 w-full rounded object-cover"
                  />
                  <span className="mt-1 block truncate text-xs text-neutral-200">{item.fileName}</span>
                  <span className="block text-xs text-neutral-500">distance {item.distance}</span>
                  {smartStatus?.enabled && (
                    <AssetQualityBadge assetId={item.id} className="mt-1" />
                  )}
                </Link>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-neutral-500">No similar assets.</p>
        )}
      </section>

      <section>
        <div className="mb-2 flex items-center justify-between">
          <h2 className="text-sm font-medium text-neutral-400">Metadata</h2>
          {/* MISSING and TRASHED files aren't at their recorded path, so
              there is nothing to write inherited tags into (Restore first). */}
          {asset.lifecycleState !== "ARCHIVED" &&
            asset.lifecycleState !== "MISSING" &&
            asset.lifecycleState !== "TRASHED" && <AssetInheritMetadataControl asset={asset} />}
        </div>
        <dl className="rounded border border-neutral-800 p-3">
          <Field label="Node UUID" value={asset.nodeUuid} />
          <Field
            label="Size"
            value={<span title={`${asset.sizeBytes.toLocaleString()} bytes`}>{formatBytes(asset.sizeBytes)}</span>}
          />
          <Field label="Indexing status" value={asset.indexingStatus} />
          <Field label="Graph status" value={asset.graphStatus} />
          <Field label="Lifecycle" value={asset.lifecycleState} />
          <Field label="Camera make" value={asset.cameraMake} />
          <Field label="Camera model" value={asset.cameraModel} />
          <Field label="Fast hash (xxHash64)" value={asset.fastHash} />
          <Field label="Full hash (BLAKE3-256)" value={asset.fullHash} />
        </dl>
      </section>

      <AssetMetadataInspector assetId={asset.id} conflicts={asset.metadataConflicts ?? []} />

      <section>
        <h2 className="mb-2 text-sm font-medium text-neutral-400">Sync status</h2>
        <div className="rounded border border-neutral-800 p-3">
          {isSyncLoading ? (
            <p className="text-sm text-neutral-500">Loading sync status…</p>
          ) : sync?.sync && sync.sync.length > 0 ? (
            <div className="space-y-3">
              {sync.sync.map((s) => (
                <div key={s.remote} className="flex items-start justify-between gap-4 text-sm">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium text-neutral-200">{s.remote}</span>
                      <span className="rounded bg-neutral-800 px-2 py-0.5 font-mono text-xs text-neutral-300">
                        {s.syncStatus}
                      </span>
                      {s.exhausted && (
                        <span className="rounded border border-red-800 bg-red-950 px-2 py-0.5 text-xs font-medium text-red-300">
                          Exhausted (max retries reached)
                        </span>
                      )}
                    </div>
                    {s.retryCount !== undefined && s.retryCount > 0 && (
                      <p className="mt-1 text-xs text-neutral-400">Retries: {s.retryCount}</p>
                    )}
                    {s.lastError && <p className="mt-1 break-all text-xs text-red-400">Error: {s.lastError}</p>}
                    {s.lastAttemptAt !== undefined && (
                      <p className="mt-1 text-xs text-neutral-500">
                        Last attempt: {new Date(s.lastAttemptAt * 1000).toLocaleString()}
                      </p>
                    )}
                  </div>
                  {(s.syncStatus === "PUSH_FAILED" || s.exhausted) && asset.lifecycleState !== "ARCHIVED" && (
                    <button
                      onClick={() => retrySync.mutate(asset.id)}
                      disabled={retrySync.isPending}
                      className="shrink-0 rounded border border-neutral-700 bg-neutral-900 px-3 py-1 text-xs text-neutral-200 transition hover:bg-neutral-800 disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      {retrySync.isPending ? "Retrying…" : "Retry"}
                    </button>
                  )}
                </div>
              ))}
            </div>
          ) : (
            <p className="text-sm text-neutral-500">No sync state yet.</p>
          )}
          {retrySync.isError && (
            <p className="mt-3 text-xs text-red-400">Failed to retry sync: {errorMessage(retrySync.error)}</p>
          )}
        </div>
      </section>

      <section>
        <div className="mb-2 flex items-center justify-between">
          <h2 className="text-sm font-medium text-neutral-400">Multi-hop Lineage Graph</h2>
          <div className="flex items-center gap-2 text-sm text-neutral-400">
            <label htmlFor="lineage-depth">Traversal depth</label>
            <select
              id="lineage-depth"
              value={depth}
              onChange={(e) => handleDepthChange(Number(e.target.value))}
              className="rounded border border-neutral-800 bg-neutral-900 px-2 py-1 text-sm text-neutral-100 focus:outline-none focus:ring-1 focus:ring-indigo-500"
            >
              <option value={1}>1 hop</option>
              <option value={2}>2 hops</option>
              <option value={3}>3 hops</option>
              <option value={4}>4 hops</option>
              <option value={5}>5 hops</option>
            </select>
          </div>
        </div>
        {isLineageLoading ? (
          <p className="text-sm text-neutral-500">Loading lineage graph…</p>
        ) : lineage ? (
          <AssetGraphCanvas assetId={asset.id} lineage={lineage} />
        ) : (
          <p className="text-sm text-neutral-500">No known lineage data.</p>
        )}
      </section>
    </div>
  );
}
