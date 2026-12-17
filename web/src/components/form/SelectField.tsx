import { SELECT_CLASS } from "./inputStyles";
import { useFieldIds } from "./fieldContext";

export interface SelectOption {
  value: string;
  label: string;
}

interface SelectFieldProps {
  value: string;
  // A plain string is both value and label. An object separates the wire
  // value from what a person reads (StorageHealthPage's sidecar mode, whose
  // labels carry a one-line explanation of each mode).
  options: Array<string | SelectOption>;
  onChange: (value: string) => void;
  disabled?: boolean;
}

export function SelectField({ value, options, onChange, disabled }: SelectFieldProps) {
  const ids = useFieldIds();
  return (
    <select
      id={ids?.controlId}
      aria-describedby={ids?.describedBy}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      disabled={disabled}
      className={SELECT_CLASS}
    >
      {options.map((opt) => {
        const { value: optionValue, label } = typeof opt === "string" ? { value: opt, label: opt } : opt;
        return (
          <option key={optionValue} value={optionValue}>
            {label}
          </option>
        );
      })}
    </select>
  );
}
