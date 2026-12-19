// The "3D" pitch toggle every vector map offers (interactive maps only).
export default function VectorTiltButton({
  tilted,
  disabled,
  onToggle,
}: {
  tilted: boolean;
  disabled: boolean;
  onToggle: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onToggle}
      aria-pressed={tilted}
      disabled={disabled}
      className="absolute left-3 top-3 z-10 rounded border border-neutral-600 bg-neutral-900/90 px-2.5 py-1 text-xs font-medium text-neutral-100 hover:bg-neutral-800 disabled:opacity-50 aria-pressed:border-sky-500 aria-pressed:text-sky-300"
    >
      3D
    </button>
  );
}
