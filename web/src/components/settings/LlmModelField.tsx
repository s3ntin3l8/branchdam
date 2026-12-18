import { useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../../api/client";
import { LLM_MODELS_QUERY_KEY } from "../../hooks/queries";
import { SelectField } from "../form/SelectField";
import { INPUT_CLASS } from "../form/inputStyles";
import { useFieldIds } from "../form/fieldContext";

const CUSTOM = "__custom__";

interface LlmModelFieldProps {
  value: string;
  onChange: (value: string) => void;
}

// LlmModelField is llm.model's control: a select of the ids the saved
// endpoint lists (GET /api/v1/llm/models), with "Other…" for a name it does
// not list. While the list is loading it is a disabled select; when the
// list is empty or unavailable (LLM off, endpoint down) it is the plain text
// input plus a hint, so editing the model never depends on the endpoint.
export function LlmModelField({ value, onChange }: LlmModelFieldProps) {
  const ids = useFieldIds();
  const hintId = useId();
  const [choseCustom, setChoseCustom] = useState(false);
  const { data, isPending, error } = useQuery({
    queryKey: LLM_MODELS_QUERY_KEY,
    queryFn: () => api.getLLMModels(),
    retry: false,
  });

  if (isPending) {
    return (
      <select id={ids?.controlId} aria-describedby={ids?.describedBy} disabled value="" className={INPUT_CLASS}>
        <option value="">Loading models…</option>
      </select>
    );
  }

  const models = data?.models ?? [];
  if (error || data?.error || models.length === 0) {
    const reason = data?.error || (error as Error | null)?.message || "the server lists no models.";
    return (
      <div className="space-y-1">
        <input
          id={ids?.controlId}
          aria-describedby={[ids?.describedBy, hintId].filter(Boolean).join(" ") || undefined}
          type="text"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          className={INPUT_CLASS}
        />
        <p id={hintId} className="text-xs text-neutral-400">
          Model list unavailable: {reason}
        </p>
      </div>
    );
  }

  const missing = value !== "" && !models.includes(value);
  const options = [
    ...(value === "" ? [{ value: "", label: "Select a model…" }] : []),
    ...(missing ? [{ value, label: `${value} (not offered by the server)` }] : []),
    ...models,
    { value: CUSTOM, label: "Other…" },
  ];

  return (
    <div className="space-y-2">
      <SelectField
        value={choseCustom ? CUSTOM : value}
        options={options}
        onChange={(next) => {
          if (next === CUSTOM) {
            // Keep the current name as the starting point.
            setChoseCustom(true);
            return;
          }
          setChoseCustom(false);
          onChange(next);
        }}
      />
      {choseCustom && (
        <input
          type="text"
          aria-label="Custom model name"
          value={value}
          placeholder="Model name as the server knows it"
          onChange={(e) => onChange(e.target.value)}
          className={INPUT_CLASS}
        />
      )}
    </div>
  );
}
