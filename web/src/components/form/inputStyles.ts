// The single shared input class string for every form primitive in this
// directory -- lifted verbatim from ManualLinkModal in
// web/src/pages/auditQueue/edgeReview.tsx, this codebase's only prior form, so
// a Settings field looks identical to the existing manual-link form rather
// than introducing a second style.
export const INPUT_CLASS =
  "w-full rounded border border-neutral-800 bg-neutral-950 px-3 py-2 text-neutral-100 focus:outline-none focus:ring-1 focus:ring-brand disabled:cursor-not-allowed disabled:opacity-50";

// A <select> ignores line-height in Chromium and renders 39px where the other
// single-line inputs render 42px (16px/24px text + py-2 + 1px border), so it
// pins that height in rem (2.5rem + 2px border) to keep tracking the inputs
// when the root font size changes.
export const SELECT_CLASS = `${INPUT_CLASS} h-[calc(2.5rem+2px)]`;

// Size of a Save / Revert button sitting beside an input. No text-size utility,
// so it inherits the same 16px/24px as INPUT_CLASS; with the same py-2 and 1px
// border it is as tall (42px) as a single-line input. Colours stay with the
// button; a filled button adds `border-transparent` so it keeps the border's
// height.
export const ACTION_BUTTON_SIZE_CLASS = "rounded border px-3 py-2";
