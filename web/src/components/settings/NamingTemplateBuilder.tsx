import { useId, useLayoutEffect, useRef, useState } from "react";
import type { DragEvent } from "react";
import type { NamingTemplatePreview } from "../../api/types";
import { INPUT_CLASS } from "../form/inputStyles";

const separators = [
  { value: "/", label: "New folder" },
  { value: "-", label: "Hyphen" },
  { value: "_", label: "Underscore" },
];

const buttonClass = "rounded border border-neutral-700 px-2.5 py-1.5 text-xs text-neutral-200 hover:bg-neutral-800 disabled:opacity-50";
const focusClass = "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand";

interface Chip {
  id: number;
  value: string;
}

type DragSource = { chipId: number } | { value: string };

function parseTemplate(value: string): Chip[] {
  return value.split(/(\{[^{}]*\}|[/_-])/).filter(Boolean).map((part, i) => ({ id: -i - 1, value: part }));
}

function dropIndex(event: DragEvent<HTMLElement>, index: number) {
  const box = event.currentTarget.getBoundingClientRect();
  return event.clientX < box.left + box.width / 2 ? index : index + 1;
}

export function NamingTemplateBuilder({ value, onChange, preview, checking, failed, retry }: {
  value: string;
  onChange: (value: string) => void;
  preview?: NamingTemplatePreview;
  checking: boolean;
  failed: boolean;
  retry: () => void;
}) {
  const [asText, setAsText] = useState(false);
  const [chips, setChips] = useState(() => parseTemplate(value));
  const [freeText, setFreeText] = useState("");
  const [announcement, setAnnouncement] = useState("");
  const [drag, setDrag] = useState<DragSource | null>(null);
  const [insertion, setInsertion] = useState<number | null>(null);
  const [lastTokens, setLastTokens] = useState(preview?.tokens);
  const nextId = useRef(0);
  const layout = useRef<HTMLDivElement>(null);
  const focusChip = useRef<number | null | undefined>(undefined);
  const helpId = useId();

  // An external value (including raw text or Revert to config) is parsed
  // losslessly. Locally moved chips keep their identity and keyboard focus.
  if (chips.map((chip) => chip.value).join("") !== value) {
    setChips(parseTemplate(value));
  }

  // Each response carries the same catalog, even when the template is invalid.
  if (preview?.tokens && preview.tokens !== lastTokens) {
    setLastTokens(preview.tokens);
  }

  useLayoutEffect(() => {
    if (focusChip.current === undefined) return;
    const target = layout.current?.querySelector<HTMLElement>(`[data-chip-id="${focusChip.current}"]`) ?? layout.current;
    target?.focus();
    focusChip.current = undefined;
  }, [chips]);

  const palette = [
    ...(lastTokens ?? []).map((token) => ({ ...token, value: `{${token.name}}` })),
    ...separators,
  ];
  const labels = new Map(palette.map((item) => [item.value, item.label]));

  function update(next: Chip[]) {
    setChips(next);
    onChange(next.map((chip) => chip.value).join(""));
  }

  function add(text: string, index = chips.length) {
    const next = [...chips];
    next.splice(index, 0, { id: nextId.current++, value: text });
    update(next);
    setAnnouncement(`Added ${labels.get(text) ?? text} at position ${index + 1}.`);
  }

  function move(from: number, to: number, restoreFocus = false) {
    if (to < 0 || to >= chips.length || from === to) return;
    const next = [...chips];
    const [chip] = next.splice(from, 1);
    next.splice(to, 0, chip);
    if (restoreFocus) focusChip.current = chip.id;
    update(next);
    setAnnouncement(`Moved ${labels.get(chip.value) ?? chip.value} to position ${to + 1} of ${chips.length}.`);
  }

  function remove(index: number) {
    const next = chips.filter((_, i) => i !== index);
    focusChip.current = (next[index] ?? next[index - 1])?.id ?? null;
    update(next);
    setAnnouncement(`Removed ${labels.get(chips[index].value) ?? chips[index].value} from position ${index + 1}.`);
  }

  function startDrag(event: DragEvent<HTMLElement>, source: DragSource, text: string) {
    event.dataTransfer.setData("text/plain", text);
    event.dataTransfer.effectAllowed = "chipId" in source ? "move" : "copy";
    setDrag(source);
  }

  function endDrag() {
    setDrag(null);
    setInsertion(null);
  }

  function dragOver(event: DragEvent<HTMLElement>, index: number) {
    if (!drag) return;
    event.preventDefault();
    event.stopPropagation();
    event.dataTransfer.dropEffect = "chipId" in drag ? "move" : "copy";
    setInsertion(index);
  }

  function drop(event: DragEvent<HTMLElement>, index: number) {
    if (!drag) return;
    event.preventDefault();
    event.stopPropagation();
    if ("chipId" in drag) {
      const from = chips.findIndex((chip) => chip.id === drag.chipId);
      if (from >= 0) move(from, index > from ? index - 1 : index);
    } else {
      add(drag.value, index);
    }
    endDrag();
  }

  function addFreeText() {
    if (!freeText) return;
    add(freeText);
    setFreeText("");
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-sm font-medium text-neutral-200">{asText ? "Template text" : "Path layout"}</p>
        <button type="button" aria-pressed={asText} className={`${buttonClass} ${focusClass}`} onClick={() => setAsText(!asText)}>
          Edit as text
        </button>
      </div>
      {asText ? (
        <textarea
          aria-label="Naming Template"
          className={`${INPUT_CLASS} field-sizing-content min-h-16 font-mono text-sm`}
          spellCheck={false}
          value={value}
          onChange={(event) => onChange(event.target.value)}
        />
      ) : (
        <>
          <p id={helpId} className="text-xs text-neutral-400">
            Drag chips into position. With a chip focused, use Left or Right to move it and Delete to remove it.
          </p>
          <div
            role="group"
            aria-label="Path layout"
            aria-describedby={helpId}
            tabIndex={-1}
            ref={layout}
            onDragOver={(event) => dragOver(event, chips.length)}
            onDragLeave={(event) => {
              if (!(event.relatedTarget instanceof Node) || !event.currentTarget.contains(event.relatedTarget)) setInsertion(null);
            }}
            onDrop={(event) => drop(event, chips.length)}
            className={`flex min-h-14 flex-wrap items-center gap-1.5 rounded-md border border-neutral-700 bg-neutral-950/60 p-2.5 ${focusClass}`}
          >
            {chips.length === 0 && <p className="text-xs text-neutral-400">Using the default template. Add a chip to start a custom layout.</p>}
            {chips.map((chip, index) => {
              const label = labels.get(chip.value) ?? chip.value;
              const position = `${index + 1} of ${chips.length}`;
              return (
                <div
                  key={chip.id}
                  onDragOver={(event) => dragOver(event, dropIndex(event, index))}
                  onDrop={(event) => drop(event, dropIndex(event, index))}
                  className={`relative flex max-w-full items-center rounded border border-neutral-700 bg-neutral-900 text-neutral-200
                    ${insertion === index ? "before:absolute before:-left-1 before:inset-y-0 before:w-0.5 before:bg-brand" : ""}`}
                >
                  <span
                    role="group"
                    tabIndex={0}
                    aria-label={`${label}, position ${position}`}
                    aria-describedby={helpId}
                    data-chip-id={chip.id}
                    draggable
                    onDragStart={(event) => startDrag(event, { chipId: chip.id }, chip.value)}
                    onDragEnd={endDrag}
                    onKeyDown={(event) => {
                      if (event.key === "Delete" || event.key === "Backspace") {
                        event.preventDefault();
                        remove(index);
                      }
                      if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
                        event.preventDefault();
                        move(index, index + (event.key === "ArrowLeft" ? -1 : 1), true);
                      }
                    }}
                    className={`min-w-0 cursor-grab whitespace-pre-wrap break-all rounded px-2 py-1.5 font-mono text-xs active:cursor-grabbing ${focusClass}`}
                  >
                    {chip.value}
                  </span>
                  <button
                    type="button"
                    aria-label={`Remove ${label}, position ${position}`}
                    className={`shrink-0 rounded px-2 py-1 text-sm text-neutral-400 hover:bg-neutral-800 hover:text-neutral-100 ${focusClass}`}
                    onClick={() => remove(index)}
                  >
                    ×
                  </button>
                </div>
              );
            })}
            {insertion === chips.length && <span aria-hidden="true" className="h-7 w-0.5 bg-brand" />}
          </div>
          <p className="text-xs font-medium text-neutral-300">Add to layout</p>
          <div className="flex flex-wrap gap-1.5">
            {palette.map((item) => (
              <button
                key={item.value}
                type="button"
                aria-label={`Add ${item.label}`}
                className={`${buttonClass} ${focusClass} cursor-grab active:cursor-grabbing`}
                title={"example" in item ? `${item.value} → ${item.example}` : item.label}
                draggable
                onDragStart={(event) => startDrag(event, { value: item.value }, item.value)}
                onDragEnd={endDrag}
                onClick={() => add(item.value)}
              >
                <span className={"example" in item ? undefined : "font-mono"}>{"example" in item ? item.label : item.value}</span>
                {item.value === "/" && <span className="ml-1.5 text-neutral-400">New folder</span>}
              </button>
            ))}
          </div>
          <div className="flex max-w-sm gap-2">
            <input
              type="text"
              aria-label="Free text"
              placeholder="Free text"
              className={`${INPUT_CLASS} min-w-0 py-1.5 text-sm`}
              spellCheck={false}
              value={freeText}
              onChange={(event) => setFreeText(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter") addFreeText();
              }}
            />
            <button type="button" className={`${buttonClass} ${focusClass} shrink-0`} disabled={!freeText} onClick={addFreeText}>
              Add text
            </button>
          </div>
        </>
      )}
      <p className="sr-only" role="status">{announcement}</p>
      <section aria-label="Path preview" aria-busy={checking} className="border-t border-neutral-800 pt-3">
        <h4 className="mb-1.5 text-sm font-medium text-neutral-200">Path preview</h4>
        {failed ? (
          <div className="flex flex-wrap items-center gap-2">
            <p role="alert" className="text-xs text-red-400">Couldn’t load the preview.</p>
            <button type="button" className={`${buttonClass} ${focusClass}`} onClick={retry}>Retry</button>
          </div>
        ) : checking ? (
          <p className="text-xs text-neutral-400">Checking template…</p>
        ) : preview && preview.errors.length > 0 ? (
          <ul role="alert" className="list-disc space-y-1 pl-4 text-xs text-red-400">
            {preview.errors.map((error) => <li key={error}>{error}</li>)}
          </ul>
        ) : preview && (
          <>
            <p className="mb-1.5 text-xs text-neutral-400">{preview.example ? "Sample asset" : "Recent assets"}</p>
            <ul data-testid="naming-template-paths" className="divide-y divide-neutral-800 rounded border border-neutral-800 bg-neutral-950/60 px-3 font-mono text-xs text-neutral-300">
              {preview.paths.map((path, index) => <li key={index} className="break-all py-1.5">{path}</li>)}
            </ul>
            {preview.framePath && (
              <>
                <p className="mb-1.5 mt-3 text-xs text-neutral-400">Example timelapse frame</p>
                <p data-testid="naming-template-frame-path" className="break-all rounded border border-neutral-800 bg-neutral-950/60 px-3 py-1.5 font-mono text-xs text-neutral-300">
                  {preview.framePath}
                </p>
              </>
            )}
          </>
        )}
      </section>
    </div>
  );
}
