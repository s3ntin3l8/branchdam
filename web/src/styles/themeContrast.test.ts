/// <reference types="node" />
// WCAG AA (4.5:1) for the palette stops the app uses as text, measured on the
// surfaces they sit on, in BOTH themes. theme.css is the only place these
// colours are defined, so a later edit to a stop that drops one under the floor
// fails here instead of surfacing as new axe `color-contrast` nodes on every
// visual scene (#691).
import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const css = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), "theme.css"),
  "utf8",
);

/** The `--color-*` declarations of the first block opened by `selector`. */
function themeBlock(selector: string): Record<string, string> {
  // The selector also appears in comments: anchor on the rule itself, at the
  // start of a line and followed by its opening brace.
  const start = css.search(
    new RegExp(`^${selector.replace(/[[\]"]/g, "\\$&")}\\s*\\{`, "m"),
  );
  if (start < 0) throw new Error(`theme.css has no ${selector} block`);
  const body = css.slice(
    css.indexOf("{", start) + 1,
    css.indexOf("\n}", start),
  );
  const vars: Record<string, string> = {};
  for (const m of body.matchAll(
    /--color-([a-z]+-\d+):\s*(#[0-9a-fA-F]{6})\s*;/g,
  )) {
    vars[m[1]] = m[2].toLowerCase();
  }
  return vars;
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map(
    (i) => parseInt(hex.slice(i, i + 2), 16) / 255,
  );
  const lin = (c: number) =>
    c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

const THEMES = {
  dark: themeBlock(':root[data-theme="dark"]'),
  light: themeBlock(':root[data-theme="light"]'),
};
// The page (950), card (900) and raised-panel (800) surfaces muted text is
// drawn on. Not neutral-750, the input/hover surface: no muted text sits on it
// today, and neutral-500 there is under 4.5:1 in dark mode.
const SURFACES = ["neutral-950", "neutral-900", "neutral-800"];

describe("theme.css text contrast (WCAG AA 4.5:1)", () => {
  for (const [name, vars] of Object.entries(THEMES)) {
    it(`${name}: muted text (neutral-500, and the brighter 400) is readable on every surface`, () => {
      for (const text of ["neutral-500", "neutral-400"]) {
        for (const surface of SURFACES) {
          const ratio = contrast(vars[text], vars[surface]);
          expect(ratio, `${name} ${text} on ${surface}`).toBeGreaterThanOrEqual(
            4.5,
          );
        }
      }
    });

    it(`${name}: the amber text stops (300, 400) are readable on the page, cards and amber chips`, () => {
      for (const text of ["amber-300", "amber-400"]) {
        for (const surface of ["neutral-950", "neutral-900", "amber-950"]) {
          const ratio = contrast(vars[text], vars[surface]);
          expect(ratio, `${name} ${text} on ${surface}`).toBeGreaterThanOrEqual(
            4.5,
          );
        }
      }
    });

    it(`${name}: white text is readable on the solid amber button (700) and its hover (800)`, () => {
      expect(contrast("#ffffff", vars["amber-700"])).toBeGreaterThanOrEqual(
        4.5,
      );
      expect(contrast("#ffffff", vars["amber-800"])).toBeGreaterThanOrEqual(
        4.5,
      );
    });
  }

  it("parses both theme blocks", () => {
    for (const vars of Object.values(THEMES)) {
      for (const stop of [
        ...SURFACES,
        "neutral-400",
        "neutral-500",
        "amber-300",
        "amber-400",
        "amber-700",
        "amber-800",
        "amber-950",
      ]) {
        expect(vars[stop], stop).toMatch(/^#[0-9a-f]{6}$/);
      }
    }
  });
});
