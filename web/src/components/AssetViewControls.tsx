import {
  clampRowHeight,
  MAX_ROW_HEIGHT,
  MIN_ROW_HEIGHT,
  ROW_HEIGHT_STEP,
  type AssetView,
} from "../lib/assetView";

interface AssetViewControlsProps {
  view: AssetView;
  onViewChange: (view: AssetView) => void;
  rowHeight: number;
  onRowHeightChange: (height: number) => void;
}

const stepButton =
  "rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 focus-visible:outline focus-visible:outline-indigo-400";

// AssetViewControls is the asset list's table/grid toggle and the grid's
// tile size.
export default function AssetViewControls({ view, onViewChange, rowHeight, onRowHeightChange }: AssetViewControlsProps) {
  return (
    <>
      <fieldset>
        <legend className="mb-1 text-neutral-400">View</legend>
        <div className="inline-flex rounded border border-neutral-700 bg-neutral-800 p-0.5">
          {(
            [
              ["table", "Table"],
              ["grid", "Grid"],
            ] as const
          ).map(([value, label]) => (
            <label
              key={value}
              className={`cursor-pointer rounded px-2 py-1 has-[:focus-visible]:outline has-[:focus-visible]:outline-indigo-400 ${
                view === value ? "bg-indigo-950 text-indigo-300" : "text-neutral-300 hover:bg-neutral-700"
              }`}
            >
              <input
                type="radio"
                name="asset-view"
                value={value}
                checked={view === value}
                onChange={() => onViewChange(value)}
                className="sr-only"
              />
              {label}
            </label>
          ))}
        </div>
      </fieldset>
      {view === "grid" && (
        <div>
          <label htmlFor="asset-row-height" className="mb-1 block text-neutral-400">
            Row height
          </label>
          <div className="flex items-center gap-1">
            <button
              type="button"
              aria-label="Smaller rows"
              disabled={rowHeight <= MIN_ROW_HEIGHT}
              onClick={() => onRowHeightChange(clampRowHeight(rowHeight - ROW_HEIGHT_STEP))}
              className={stepButton}
            >
              −
            </button>
            <input
              id="asset-row-height"
              type="range"
              min={MIN_ROW_HEIGHT}
              max={MAX_ROW_HEIGHT}
              step={ROW_HEIGHT_STEP}
              value={rowHeight}
              aria-valuetext={`${rowHeight} px rows`}
              onChange={(e) => onRowHeightChange(clampRowHeight(Number(e.target.value)))}
              className="w-24 accent-indigo-500"
            />
            <button
              type="button"
              aria-label="Larger rows"
              disabled={rowHeight >= MAX_ROW_HEIGHT}
              onClick={() => onRowHeightChange(clampRowHeight(rowHeight + ROW_HEIGHT_STEP))}
              className={stepButton}
            >
              +
            </button>
          </div>
        </div>
      )}
    </>
  );
}
