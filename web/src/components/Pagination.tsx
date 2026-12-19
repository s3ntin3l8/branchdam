// Pagination renders Previous, numbered page buttons and Next. The numbers
// are windowed: the first and last page and two on each side of the
// current one, with an ellipsis over each gap (1 … 4 5 [6] 7 8 … 103).
// It renders nothing for a single page.

const SIBLINGS = 2;

type PageItem = number | "gap-start" | "gap-end";

function pageWindow(page: number, pageCount: number): PageItem[] {
  const lo = Math.max(2, page - SIBLINGS);
  const hi = Math.min(pageCount - 1, page + SIBLINGS);
  const items: PageItem[] = [1];
  if (lo > 2) items.push("gap-start");
  for (let n = lo; n <= hi; n++) items.push(n);
  if (hi < pageCount - 1) items.push("gap-end");
  if (pageCount > 1) items.push(pageCount);
  return items;
}

const BTN =
  "rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800";

export default function Pagination({
  page,
  pageCount,
  onPage,
  disabled = false,
}: {
  page: number;
  pageCount: number;
  onPage: (n: number) => void;
  disabled?: boolean;
}) {
  if (pageCount <= 1) return null;
  return (
    <div className="flex items-center gap-3">
      <span className="text-neutral-500">
        Page {page} of {pageCount}
      </span>
      <nav aria-label="Pagination" className="flex items-center gap-1">
        <button
          type="button"
          aria-label="Previous page"
          disabled={disabled || page <= 1}
          onClick={() => onPage(page - 1)}
          className={BTN}
        >
          Previous
        </button>
        {pageWindow(page, pageCount).map((item) =>
          typeof item === "string" ? (
            <span key={item} aria-hidden="true" className="px-1 text-neutral-500">
              …
            </span>
          ) : (
            <button
              key={item}
              type="button"
              aria-label={`Page ${item}`}
              aria-current={item === page ? "page" : undefined}
              disabled={disabled}
              onClick={() => onPage(item)}
              className={`${BTN} ${item === page ? "border-sky-500 text-sky-300" : ""}`}
            >
              {item}
            </button>
          ),
        )}
        <button
          type="button"
          aria-label="Next page"
          disabled={disabled || page >= pageCount}
          onClick={() => onPage(page + 1)}
          className={BTN}
        >
          Next
        </button>
      </nav>
    </div>
  );
}
