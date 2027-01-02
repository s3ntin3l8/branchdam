// The asset list's in-row values for rating, colour label and tags. Each
// shows plain values, or an editor when the caller may write the asset.
import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { useSetListedAssetField, useListedAssetTags } from "../hooks/queries";
import { ASSET_FIELD_LABELS, type Asset } from "../api/types";

export const TAG_SUGGESTIONS_ID = "asset-tag-suggestions";

interface EditorProps {
  asset: Asset;
  canEdit: boolean;
  onError: (message: string) => void;
}

const STARS = [1, 2, 3, 4, 5];

export function RatingCell({ asset, canEdit, onError }: EditorProps) {
  const setField = useSetListedAssetField(asset, onError);
  const rating = asset.rating === undefined ? undefined : Number(asset.rating);
  // XMP:Rating -1 is "rejected"; any other odd value shows as written.
  const odd = rating !== undefined && !(Number.isInteger(rating) && rating >= 0 && rating <= 5);
  const stars = rating === undefined || odd ? 0 : rating;
  const oddText = odd ? (rating === -1 ? "Rejected" : asset.rating) : null;

  if (!canEdit) {
    if (rating === undefined) return "—";
    if (oddText) return oddText;
    return (
      <span role="img" aria-label={`${stars} of 5 stars`} className="whitespace-nowrap text-amber-300">
        {"★".repeat(stars)}
        <span className="text-neutral-500">{"☆".repeat(5 - stars)}</span>
      </span>
    );
  }
  return (
    <div role="group" aria-label={`Rating for ${asset.fileName}`} className="flex items-center whitespace-nowrap">
      {STARS.map((n) => (
        <button
          key={n}
          type="button"
          aria-pressed={n === stars}
          aria-label={`Rate ${asset.fileName} ${n} ${n === 1 ? "star" : "stars"}`}
          // Clicking the current star clears the rating. 0 rather than an
          // empty value, which would bring back the file's own rating.
          onClick={() => setField.mutate({ field: "rating", value: n === stars ? "0" : String(n) })}
          className={`px-0.5 text-sm ${n <= stars ? "text-amber-300" : "text-neutral-500 hover:text-neutral-300"}`}
        >
          {n <= stars ? "★" : "☆"}
        </button>
      ))}
      {oddText && <span className="ml-1 text-neutral-400">{oddText}</span>}
    </div>
  );
}

const LABEL_SWATCHES: Record<string, string> = {
  red: "bg-red-500",
  yellow: "bg-yellow-400",
  green: "bg-emerald-500",
  blue: "bg-sky-500",
  purple: "bg-violet-500",
};

function Swatch({ label }: { label: string }) {
  return (
    <span
      aria-hidden="true"
      className={`inline-block h-2.5 w-2.5 shrink-0 rounded-full ${LABEL_SWATCHES[label.toLowerCase()] ?? "border border-neutral-500"}`}
    />
  );
}

export function LabelCell({ asset, canEdit, onError }: EditorProps) {
  const setField = useSetListedAssetField(asset, onError);
  const label = asset.label ?? "";
  // A file can carry a label outside the fixed set; keep it selectable.
  const known = ASSET_FIELD_LABELS.find((l) => l.toLowerCase() === label.toLowerCase());
  const current = known ?? label;
  // A closed select fires change on every arrow key, so a keyboard choice
  // waits for Enter or blur; a pointer choice is written at once.
  const [draft, setDraft] = useState<string | null>(null);
  const byKeyboard = useRef(false);
  const write = (value: string) => setField.mutate({ field: "label", value });
  const commit = () => {
    if (draft !== null && draft !== current) write(draft);
    setDraft(null);
  };

  if (!canEdit) {
    if (!label) return "—";
    return (
      <span className="inline-flex items-center gap-1.5">
        <Swatch label={label} />
        {label}
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1.5">
      <Swatch label={draft ?? label} />
      <select
        aria-label={`Label for ${asset.fileName}`}
        value={draft ?? current}
        onChange={(e) => {
          if (byKeyboard.current) return setDraft(e.target.value);
          // A pointer pick replaces a draft, or blur would write it over.
          setDraft(null);
          write(e.target.value);
        }}
        onKeyDown={(e) => {
          byKeyboard.current = true;
          if (e.key === "Enter") commit();
          if (e.key === "Escape") setDraft(null);
        }}
        onPointerDown={() => (byKeyboard.current = false)}
        onBlur={() => {
          byKeyboard.current = false;
          commit();
        }}
        className="rounded border border-neutral-700 bg-neutral-800 px-1 py-0.5 text-xs text-neutral-200"
      >
        {/* Clearing drops the person's value only; the file's own label, if
            any, then applies again. */}
        <option value="">{label ? "Clear" : "None"}</option>
        {label && !known && <option value={label}>{label}</option>}
        {ASSET_FIELD_LABELS.map((l) => (
          <option key={l} value={l}>
            {l}
          </option>
        ))}
      </select>
    </span>
  );
}

const chipClass = "inline-flex items-center gap-1 rounded-full border border-neutral-700 bg-neutral-900 px-2 py-0.5 text-neutral-200";

export function TagsCell({ asset, canEdit, onError }: EditorProps) {
  const { add, remove } = useListedAssetTags(asset, onError);
  const [adding, setAdding] = useState(false);
  const [draft, setDraft] = useState("");
  const addRef = useRef<HTMLButtonElement>(null);
  const focusTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const tags = asset.tags ?? [];

  useEffect(() => {
    return () => {
      if (focusTimerRef.current) clearTimeout(focusTimerRef.current);
    };
  }, []);

  if (!canEdit && tags.length === 0) return "—";

  const close = (refocus: boolean) => {
    setAdding(false);
    setDraft("");
    // The + button is back only after the render that drops the input.
    if (refocus) {
      if (focusTimerRef.current) clearTimeout(focusTimerRef.current);
      focusTimerRef.current = setTimeout(() => {
        focusTimerRef.current = null;
        addRef.current?.focus();
      }, 0);
    }
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const tag = draft.trim();
    if (tag) add.mutate(tag);
    close(true);
  };
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === "Escape") close(true);
  };

  return (
    <div className="flex max-w-[20rem] flex-wrap items-center gap-1">
      {tags.map((tag) => (
        <span key={tag} className={chipClass}>
          {tag}
          {canEdit && (
            <button
              type="button"
              aria-label={`Remove tag ${tag} from ${asset.fileName}`}
              onClick={() => {
                remove.mutate(tag);
                // The chip and its button go at once; keep the keyboard here.
                addRef.current?.focus();
              }}
              className="text-neutral-500 hover:text-neutral-200"
            >
              ✕
            </button>
          )}
        </span>
      ))}
      {canEdit &&
        (adding ? (
          <form onSubmit={submit}>
            <input
              autoFocus
              aria-label={`New tag for ${asset.fileName}`}
              list={TAG_SUGGESTIONS_ID}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={onKeyDown}
              onBlur={() => {
                if (!draft.trim()) close(false);
              }}
              className="w-32 rounded border border-neutral-700 bg-neutral-800 px-1.5 py-0.5 text-xs text-neutral-200"
            />
          </form>
        ) : (
          <button
            ref={addRef}
            type="button"
            aria-label={`Add tag to ${asset.fileName}`}
            onClick={() => setAdding(true)}
            className="rounded-full border border-neutral-700 px-2 py-0.5 text-neutral-400 hover:text-neutral-200"
          >
            +
          </button>
        ))}
    </div>
  );
}
