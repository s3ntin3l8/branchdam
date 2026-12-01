import { useId, useState } from "react";
import { INPUT_CLASS } from "../form/inputStyles";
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
  // choseCustom keeps the text input open after picking "Custom" while the
  // typed name is still a curated one. A value change that did not come
  // from this control (save, revert, another tab) closes it again.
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
  const describedBy = [ids?.docId, detailId].filter(Boolean).join(" ");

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
        className={INPUT_CLASS}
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
          aria-describedby={detailId}
          value={value}
          disabled={disabled}
          placeholder="e.g. nllb-clip-base-siglip__v1"
          onChange={(e) => emit(e.target.value)}
          className={INPUT_CLASS}
        />
      )}
      <p id={detailId} className="text-xs text-neutral-400">
        {detail} {REINDEX}
      </p>
    </div>
  );
}
