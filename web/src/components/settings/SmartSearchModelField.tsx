import { useId, useState } from "react";
import { INPUT_CLASS, SELECT_CLASS } from "../form/inputStyles";
import { useFieldIds } from "../form/fieldContext";

// The curated CLIP models for smartSearch.model. Mirrors
// internal/smartsearch/models.go by hand (no generated client, AGENTS.md);
// any other name the ML service knows is still accepted as "custom". RAM
// and download sizes were measured against the pinned
// immich-machine-learning image (docs/smart-search.md "Languages").
// eslint-disable-next-line react-refresh/only-export-components
export const SMART_SEARCH_MODELS = [
  {
    name: "ViT-B-32__openai",
    label: "ViT-B-32__openai: English only, fast, ~0.7 GB RAM (default)",
    detail: "Understands English queries only. About 0.7 GB of RAM in the ML service.",
  },
  {
    name: "XLM-Roberta-Large-Vit-B-16Plus",
    label: "XLM-Roberta-Large-Vit-B-16Plus: German + English, ~2 GB RAM (recommended multilingual)",
    detail:
      "Understands German, English and many more languages. About 2 GB of RAM in the ML service and a 5.7 GB download on first use.",
  },
] as const;

const CUSTOM = "__custom__";
const REINDEX = "Switching models re-indexes every asset; until then, assets not yet re-embedded do not match.";

function isCurated(value: string): boolean {
  return SMART_SEARCH_MODELS.some((m) => m.name === value);
}

// smartSearchModelError mirrors the server's validateFacesModel
// (internal/settings/registry_ai.go): a non-empty name of at most 64 bytes
// with no space, tab, newline, "/" or "\". It returns why a name would be
// rejected, or null, so Save is withheld instead of bouncing off a 400.
// eslint-disable-next-line react-refresh/only-export-components
export function smartSearchModelError(value: string): string | null {
  if (value === "") return "Enter a model name.";
  if (new TextEncoder().encode(value).length > 64) return "Model names are at most 64 characters.";
  if (/[/\\ \t\n]/.test(value)) return "Model names cannot contain whitespace or slashes.";
  return null;
}

interface SmartSearchModelFieldProps {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}

// SmartSearchModelField is smartSearch.model's control: a select of the
// curated models plus "Custom model name...", which reveals a text input for
// any other model the service knows.
export function SmartSearchModelField({ value, onChange, disabled }: SmartSearchModelFieldProps) {
  const ids = useFieldIds();
  const detailId = useId();
  const customId = useId();
  const errorId = useId();
  // choseCustom keeps the text input open after picking "Custom" or typing
  // in it, even while the name passes through a curated one (typing
  // "ViT-B-32__openai-onnx" must not lose focus at "ViT-B-32__openai").
  // Only a value change that did not come from this control (revert,
  // another tab) closes it; after a save, SettingsPage remounts this field
  // keyed by the saved value, so a curated save shows its option again.
  const [choseCustom, setChoseCustom] = useState(false);
  const [seen, setSeen] = useState(value);
  const [emitted, setEmitted] = useState<string | null>(null);
  if (value !== seen) {
    setSeen(value);
    if (value !== emitted) setChoseCustom(false);
  }
  const emit = (next: string) => {
    setEmitted(next);
    onChange(next);
  };

  const custom = choseCustom || !isCurated(value);
  const selected = SMART_SEARCH_MODELS.find((m) => m.name === value);
  const detail = custom
    ? "Any CLIP model name the ML service knows. Check the model card for its languages and RAM."
    : selected?.detail;
  const describedBy = [ids?.describedBy, detailId].filter(Boolean).join(" ");
  const error = custom ? smartSearchModelError(value) : null;

  return (
    <div className="space-y-2">
      <select
        id={ids?.controlId}
        aria-describedby={describedBy}
        value={custom ? CUSTOM : value}
        disabled={disabled}
        onChange={(e) => {
          if (e.target.value === CUSTOM) {
            // Keep the current name as the starting point: the field never
            // holds "", which the server rejects.
            setChoseCustom(true);
            return;
          }
          setChoseCustom(false);
          emit(e.target.value);
        }}
        className={SELECT_CLASS}
      >
        {SMART_SEARCH_MODELS.map((m) => (
          <option key={m.name} value={m.name}>
            {m.label}
          </option>
        ))}
        <option value={CUSTOM}>Custom model name…</option>
      </select>
      {custom && (
        <input
          id={customId}
          type="text"
          aria-label="Custom CLIP model name"
          aria-describedby={error ? `${detailId} ${errorId}` : detailId}
          aria-invalid={error ? true : undefined}
          value={value}
          disabled={disabled}
          placeholder="e.g. ViT-L-14__openai"
          onChange={(e) => {
            setChoseCustom(true);
            emit(e.target.value);
          }}
          className={INPUT_CLASS}
        />
      )}
      {error && (
        <p id={errorId} className="text-xs text-red-400">
          {error}
        </p>
      )}
      <p id={detailId} className="text-xs text-neutral-400">
        {detail} {REINDEX}
      </p>
    </div>
  );
}
