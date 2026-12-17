// The single shared input class string for every form primitive in this
// directory -- lifted verbatim from ManualLinkModal (AuditQueuePage.tsx),
// this codebase's only prior form, so a Settings field looks identical to
// the existing manual-link form rather than introducing a second style.
export const INPUT_CLASS =
  "w-full rounded border border-neutral-800 bg-neutral-950 px-3 py-2 text-neutral-100 focus:outline-none focus:ring-1 focus:ring-brand disabled:cursor-not-allowed disabled:opacity-50";

// Size of a Save / Revert button sitting beside an input. Same vertical
// padding, text size and 1px border as INPUT_CLASS, so a button is exactly as
// tall as a single-line input. Colours stay with the button; a filled button
// adds `border-transparent` so it keeps the border's height.
export const ACTION_BUTTON_SIZE_CLASS = "rounded border px-3 py-2 text-sm";
