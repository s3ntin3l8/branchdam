import { Link, useSearchParams } from "react-router";
import { ApiError } from "../api/client";
import type { PublishPreviewSet } from "../api/types";
import Pagination from "../components/Pagination";
import Thumbnail from "../components/Thumbnail";
import { usePublishPreviewAssets } from "../hooks/queries/publish";
import { useMe } from "../hooks/queries/users";
import { errorMessage } from "../lib/errorMessage";
import { formatBytes } from "../lib/formatBytes";
import { thumbnailVersion } from "../lib/thumbnailVersion";

const PAGE_SIZE = 50;
const LINK = "text-indigo-300 underline";
const TITLES: Record<PublishPreviewSet, string> = {
  published: "Files that would be published",
  removed: "Files that would be removed",
  rejected: "Files that would be hidden because they are rejected",
};

function isPreviewSet(value: string): value is PublishPreviewSet {
  return Object.hasOwn(TITLES, value);
}

// PublishPreviewPage lists the files behind one count of the activation
// preview (docs/curation.md 7.2). Only admins may read it.
export default function PublishPreviewPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const me = useMe();
  const rawSet = searchParams.get("set") ?? "";
  const set = isPreviewSet(rawSet) ? rawSet : undefined;
  const token = searchParams.get("token") ?? "";
  const page = Math.max(1, Math.trunc(Number(searchParams.get("page"))) || 1);
  const photosRule = searchParams.get("photosRule") === "true";
  const isAdmin = Boolean(me.data?.isAdmin);
  const list = usePublishPreviewAssets(
    {
      set: set ?? "published",
      token,
      photosRule,
      limit: PAGE_SIZE,
      offset: (page - 1) * PAGE_SIZE,
    },
    { enabled: isAdmin && set !== undefined && token !== "" },
  );
  const back = (
    <Link to="/settings/connections" state={{ photosRule }} className={LINK}>
      Back to publishing
    </Link>
  );

  if (!set || !token || (me.data && !isAdmin)) {
    return (
      <div className="space-y-2 p-6 text-sm text-neutral-300">
        <p role="alert">{set && token ? "Only an admin can see this list." : "This preview link is incomplete."}</p>
        {back}
      </div>
    );
  }

  const changed = list.error instanceof ApiError && list.error.status === 409;
  const total = list.data?.total ?? 0;

  return (
    <div className="space-y-4 p-6">
      <div>
        <h1 className="text-xl font-semibold text-neutral-100">{TITLES[set]}</h1>
        <p className="mt-1 text-xs text-neutral-400">{back}</p>
      </div>
      {list.isError ? (
        <p role="alert" className="text-sm text-amber-300">
          {changed
            ? `This preview is out of date: ${errorMessage(list.error)}.`
            : `Could not load the files: ${errorMessage(list.error)}`}
        </p>
      ) : !list.data ? (
        <p className="text-sm text-neutral-500">Loading files…</p>
      ) : (
        <>
          <p className="text-sm text-neutral-300">
            {total.toLocaleString()} {total === 1 ? "file" : "files"}
          </p>
          <ul className="divide-y divide-neutral-800 rounded-lg border border-neutral-800 bg-neutral-900">
            {list.data.assets.map((a) => (
              <li key={a.id} className="flex items-center gap-3 p-2 text-sm">
                <Thumbnail assetId={a.id} thumbState={a.thumbState} alt="" version={thumbnailVersion(a)} />
                <div className="min-w-0">
                  <Link to={`/assets/${a.id}`} className={LINK}>
                    {a.fileName}
                  </Link>
                  <p className="break-all text-xs text-neutral-500">
                    {a.filePath} · {formatBytes(a.sizeBytes)}
                  </p>
                </div>
              </li>
            ))}
          </ul>
          <Pagination
            page={page}
            pageCount={Math.ceil(total / PAGE_SIZE)}
            onPage={(n) => {
              const next = new URLSearchParams(searchParams);
              next.set("page", String(n));
              setSearchParams(next);
            }}
          />
        </>
      )}
    </div>
  );
}
