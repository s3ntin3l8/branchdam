import { useState, type FormEvent } from "react";
import { useAssetFields, useSetAssetField } from "../hooks/queries";
import { ASSET_FIELD_LABELS, ASSET_PICK_VALUES, type AssetField, type AssetFieldName, type AssetFieldSource } from "../api/types";

const FIELD_TITLES: Record<AssetFieldName, string> = {
  rating: "Rating",
  pick: "Pick / reject",
  label: "Label",
  title: "Title",
  caption: "Caption",
  creator: "Creator",
  copyright: "Copyright",
};

const inputClass = "w-full rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-sm text-neutral-200";
const buttonClass =
  "rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-50";

// Where the shown value came from: the person, an assistant, or the file.
function FieldSourceBadge({ source }: { source: AssetFieldSource }) {
  switch (source) {
    case "user":
      return (
        <span className="text-[10px] text-indigo-400" title="Set by a person; outranks the file's value">
          edited
        </span>
      );
    case "catalog":
      return (
        <span className="text-[10px] text-neutral-400" title="Set in a desktop photo catalog; a value you set outranks it">
          Catalog
        </span>
      );
    case "assistant":
      return (
        <span className="rounded border border-violet-800 bg-violet-950 px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide text-violet-200">
          AI
        </span>
      );
    default:
      return (
        <span className="text-[10px] text-neutral-400" title="Read from the file's own metadata">
          from file
        </span>
      );
  }
}

function displayValue(field: AssetFieldName, value: string): string {
  if (field === "rating") {
    const n = Number(value);
    if (Number.isInteger(n) && n >= 0 && n <= 5) return n === 0 ? "No stars" : `${"★".repeat(n)} (${n})`;
    if (n === -1) return "Rejected";
  }
  if (field === "pick") return ASSET_PICK_VALUES.find((v) => v.value === value)?.label ?? value;
  return value;
}

// The pick field is a three-way switch: one click stores the person's choice,
// with no edit form. With no value from any source it rests on None.
function PickEditor({ assetId, field }: { assetId: number; field: AssetField }) {
  const setField = useSetAssetField(assetId);
  const fileValue = field.sources.find((s) => s.source !== "user");
  const userValue = field.sources.find((s) => s.source === "user");
  const current = field.effective?.value ?? "none";
  const title = FIELD_TITLES.pick;

  return (
    <div className="space-y-1">
      <dt>
        <span className="text-xs text-neutral-400">{title}</span>
      </dt>
      <dd>
        <div className="flex flex-wrap items-center gap-2 text-sm text-neutral-200">
          <div role="group" aria-label={title} className="inline-flex overflow-hidden rounded border border-neutral-700">
            {ASSET_PICK_VALUES.map((option) => (
              <button
                key={option.value}
                type="button"
                aria-pressed={current === option.value}
                disabled={setField.isPending}
                onClick={() => {
                  // With no value anywhere, None only looks selected: storing it
                  // would silently outrank a later catalog or file flag.
                  if (userValue?.value === option.value || (!field.effective && option.value === "none")) return;
                  setField.mutate({ field: "pick", value: option.value });
                }}
                className={`px-2 py-1 text-xs disabled:opacity-50 ${
                  current === option.value ? "bg-indigo-600 text-white" : "bg-neutral-800 text-neutral-200 hover:bg-neutral-700"
                }`}
              >
                {option.label}
              </button>
            ))}
          </div>
          {field.effective && <FieldSourceBadge source={field.effective.source} />}
          {userValue && (
            <button
              type="button"
              disabled={setField.isPending}
              onClick={() => setField.mutate({ field: "pick", value: "" })}
              aria-label={fileValue ? "Revert pick / reject" : "Clear pick / reject"}
              title={fileValue ? `Without your choice: ${displayValue("pick", fileValue.value)}` : undefined}
              className="text-xs text-indigo-400 hover:underline disabled:opacity-50"
            >
              {fileValue ? "Revert" : "Clear"}
            </button>
          )}
        </div>
        {setField.isError && <p className="mt-1 text-xs text-red-400">Could not save that value.</p>}
      </dd>
    </div>
  );
}

function FieldEditor({ assetId, field }: { assetId: number; field: AssetField }) {
  const setField = useSetAssetField(assetId);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState("");
  const id = `asset-field-${field.field}`;
  const fileValue = field.sources.find((s) => s.source === "embedded");
  const userValue = field.sources.find((s) => s.source === "user");

  const startEditing = () => {
    // Seed from the user override, the only value this editor writes: an
    // unedited Save then sends "" (a no-op clear) instead of pinning the
    // file's value, which may not even pass the user-value validation
    // (a -1 "rejected" rating, a label outside the fixed set).
    setDraft(userValue?.value ?? "");
    setEditing(true);
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    setField.mutate({ field: field.field, value: draft }, { onSuccess: () => setEditing(false) });
  };

  // Text fields start empty when nothing is overridden; the value in
  // force shows as the placeholder instead of being pre-filled.
  const placeholder = userValue ? undefined : field.effective?.value;
  let control;
  if (field.field === "rating") {
    control = (
      <select id={id} value={draft} onChange={(e) => setDraft(e.target.value)} className={inputClass}>
        <option value="">Use the file's value</option>
        {[0, 1, 2, 3, 4, 5].map((n) => (
          <option key={n} value={String(n)}>
            {n === 0 ? "No stars (0)" : `${"★".repeat(n)} (${n})`}
          </option>
        ))}
      </select>
    );
  } else if (field.field === "label") {
    control = (
      <select id={id} value={draft} onChange={(e) => setDraft(e.target.value)} className={inputClass}>
        <option value="">Use the file's value</option>
        {ASSET_FIELD_LABELS.map((l) => (
          <option key={l} value={l}>
            {l}
          </option>
        ))}
      </select>
    );
  } else if (field.field === "caption") {
    control = (
      <textarea id={id} value={draft} placeholder={placeholder} maxLength={2000} rows={3} onChange={(e) => setDraft(e.target.value)} className={inputClass} />
    );
  } else {
    control = <input id={id} value={draft} placeholder={placeholder} maxLength={2000} onChange={(e) => setDraft(e.target.value)} className={inputClass} />;
  }

  return (
    <div className="space-y-1">
      <dt>
        {editing ? (
          <label htmlFor={id} className="text-xs text-neutral-400">
            {FIELD_TITLES[field.field]}
          </label>
        ) : (
          <span className="text-xs text-neutral-400">{FIELD_TITLES[field.field]}</span>
        )}
      </dt>
      <dd>
        {editing ? (
          <form onSubmit={submit} className="space-y-1">
            {control}
            <div className="flex gap-2">
              <button type="submit" disabled={setField.isPending} className={buttonClass}>
                Save
              </button>
              <button type="button" onClick={() => setEditing(false)} className={buttonClass}>
                Cancel
              </button>
            </div>
          </form>
        ) : (
          <div className="flex flex-wrap items-center gap-2 text-sm text-neutral-200">
            {field.effective ? (
              <>
                <span className="whitespace-pre-wrap break-words">{displayValue(field.field, field.effective.value)}</span>
                <FieldSourceBadge source={field.effective.source} />
              </>
            ) : (
              <span className="text-neutral-400">Not set</span>
            )}
            <button
              type="button"
              onClick={startEditing}
              aria-label={`Edit ${FIELD_TITLES[field.field].toLowerCase()}`}
              className="text-xs text-indigo-400 hover:underline"
            >
              Edit
            </button>
            {userValue && (
              <button
                type="button"
                disabled={setField.isPending}
                onClick={() => setField.mutate({ field: field.field, value: "" })}
                aria-label={
                  fileValue
                    ? `Revert to file value: ${FIELD_TITLES[field.field].toLowerCase()}`
                    : `Clear ${FIELD_TITLES[field.field].toLowerCase()}`
                }
                title={fileValue ? `The file says: ${displayValue(field.field, fileValue.value)}` : undefined}
                className="text-xs text-indigo-400 hover:underline disabled:opacity-50"
              >
                {fileValue ? "Revert to file value" : "Clear"}
              </button>
            )}
          </div>
        )}
        {setField.isError && <p className="mt-1 text-xs text-red-400">Could not save that value.</p>}
      </dd>
    </div>
  );
}

// AssetFieldsPanel shows and edits rating, pick/reject, label, title, caption,
// creator and copyright. A value a person sets outranks the file's, and survives a
// rescan; reverting clears it so the file's value applies again.
export default function AssetFieldsPanel({ assetId }: { assetId: number }) {
  const { data, isLoading, isError } = useAssetFields(assetId);
  return (
    <section aria-labelledby="asset-fields-heading">
      <h2 id="asset-fields-heading" className="mb-2 text-sm font-medium text-neutral-400">
        Details
      </h2>
      {isLoading ? (
        <p className="text-sm text-neutral-500">Loading details…</p>
      ) : isError ? (
        <p className="text-sm text-red-400">Failed to load the details.</p>
      ) : (
        <dl className="grid gap-3 sm:grid-cols-2">
          {(data?.fields ?? []).map((field) =>
            field.field === "pick" ? (
              <PickEditor key={field.field} assetId={assetId} field={field} />
            ) : (
              <FieldEditor key={field.field} assetId={assetId} field={field} />
            ),
          )}
        </dl>
      )}
    </section>
  );
}
