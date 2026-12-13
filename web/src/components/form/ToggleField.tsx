import { useFieldIds } from "./fieldContext";

interface ToggleFieldProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
}

export function ToggleField({ checked, onChange, disabled }: ToggleFieldProps) {
  const ids = useFieldIds();
  return (
    <button
      id={ids?.controlId}
      aria-labelledby={ids?.labelId}
      aria-describedby={ids?.describedBy}
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`relative h-6 w-11 shrink-0 rounded-full transition-colors ${
        checked ? "bg-indigo-500" : "bg-neutral-700"
      } ${disabled ? "cursor-not-allowed opacity-50" : ""}`}
    >
      <span
        className={`absolute top-0.5 left-0.5 h-5 w-5 rounded-full transition-transform ${
          checked ? "translate-x-5 bg-white" : "bg-neutral-100"
        }`}
      />
    </button>
  );
}
