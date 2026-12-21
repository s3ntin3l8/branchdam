/// <reference types="node" />
import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, resolve } from "node:path";
import { createRequire } from "node:module";

/*
 * Static analysis of the theme CSS file. Verifies the dual-theme token
 * contract -- every key token used by Tailwind utilities in JSX must be
 * declared under BOTH `:root[data-theme="dark"]` and
 * `:root[data-theme="light"]`, with distinct values per theme.
 *
 * This is the closest equivalent to a contrast/per-pixel assertion we can
 * make from vitest (jsdom doesn't resolve CSS custom properties through
 * getComputedStyle), but it catches the same class of bug as the earlier
 * "missing light theme token = silent fallback to Tailwind default" issue.
 * Without this test, deleting one branch of theme.css -- or accidentally
 * making the two themes identical -- would not be caught by any unit test.
 *
 * The triple-slash reference at the top pulls in Node's typing for this
 * file only -- the project's tsconfig.app.json keeps the browser-shaped
 * lib set so production code doesn't accidentally pick up Node-only APIs.
 * (Vitest runs in Node, so `node:fs` / `node:url` / `node:path` are
 * available at runtime; we just need the types.)
 */

const here = dirname(fileURLToPath(import.meta.url));
const themeCssPath = resolve(here, "./theme.css");
const themeCss = readFileSync(themeCssPath, "utf8");

/*
 * Pull the body of each top-level `:root[...]` block. We do this with a
 * simple brace-counting scan rather than a regex so the selector can span
 * newlines (`:root,\n:root[data-theme="dark"]`) without tripping the
 * matcher. Comments are skipped so they can't accidentally close a block.
 */
function extractRootBlocks(css: string): Array<{ selector: string; body: string }> {
  const out: Array<{ selector: string; body: string }> = [];
  let i = 0;
  while (i < css.length) {
    // Find the next ":root" that isn't inside a comment or string.
    const idx = css.indexOf(":root", i);
    if (idx === -1) break;
    // Walk back to the start of the rule: skip preceding whitespace, but
    // bail out if we're inside a /* comment */.
    const before = css.slice(0, idx);
    const lastOpen = before.lastIndexOf("/*");
    const lastClose = before.lastIndexOf("*/");
    if (lastOpen > lastClose) {
      // We're inside a comment; skip past it and continue.
      const close = css.indexOf("*/", idx);
      if (close === -1) break;
      i = close + 2;
      continue;
    }
    // Walk forward to the opening brace.
    const openBrace = css.indexOf("{", idx);
    if (openBrace === -1) break;
    const selector = css.slice(idx, openBrace).trim();
    // Count braces to find the matching close.
    let depth = 1;
    let j = openBrace + 1;
    while (j < css.length && depth > 0) {
      const ch = css[j];
      if (ch === "{") depth++;
      else if (ch === "}") depth--;
      j++;
    }
    if (depth !== 0) break;
    const body = css.slice(openBrace + 1, j - 1);
    out.push({ selector, body });
    i = j;
  }
  return out;
}

function tokensIn(body: string): Map<string, string> {
  const out = new Map<string, string>();
  const re = /(--[a-z0-9-]+)\s*:\s*([^;]+);/gi;
  let m: RegExpExecArray | null;
  while ((m = re.exec(body)) !== null) {
    out.set(m[1].toLowerCase(), m[2].trim());
  }
  return out;
}

const blocks = extractRootBlocks(themeCss);

const darkBlocks = blocks.filter((b) => /\[data-theme="dark"\]|:root,/.test(b.selector));
const lightBlocks = blocks.filter((b) => /\[data-theme="light"\]/.test(b.selector));

const darkTokens = new Map<string, string>();
for (const b of darkBlocks) for (const [k, v] of tokensIn(b.body)) darkTokens.set(k, v);
const lightTokens = new Map<string, string>();
for (const b of lightBlocks) for (const [k, v] of tokensIn(b.body)) lightTokens.set(k, v);

describe("theme.css dual-theme contract", () => {
  it("declares at least one dark theme block", () => {
    expect(darkBlocks.length).toBeGreaterThan(0);
  });

  it("declares at least one light theme block", () => {
    expect(lightBlocks.length).toBeGreaterThan(0);
  });

  // The Tailwind utility classes used in JSX all resolve to these tokens.
  // If any token is missing from one theme, the corresponding utility
  // silently falls back to Tailwind's built-in default -- which would give
  // us the dark value in light mode (or vice versa).
  const requiredTokens = [
    "--color-neutral-50",
    "--color-neutral-100",
    "--color-neutral-200",
    "--color-neutral-300",
    "--color-neutral-400",
    "--color-neutral-500",
    "--color-neutral-600",
    "--color-neutral-700",
    "--color-neutral-800",
    "--color-neutral-900",
    "--color-neutral-950",
    "--color-indigo-500",
    "--color-indigo-600",
    "--color-amber-600",
    "--color-amber-700",
    "--color-amber-800",
    "--color-amber-900",
    "--color-amber-950",
    "--color-red-300",
    "--color-red-400",
    "--color-red-700",
    "--color-red-800",
    "--color-red-900",
    "--color-red-950",
    "--color-emerald-700",
    "--color-emerald-950",
    "--color-sky-500",
    "--color-sky-600",
    "--color-sky-700",
    "--color-sky-950",
    "--color-blue-400",
    "--color-blue-900",
    "--color-blue-950",
    "--color-brand",
    "--color-brand-dark",
    "--color-neutral-750",
    "--surface-canvas",
    "--surface-raised",
    "--border-subtle",
    "--surface-hover",
    "--text-primary",
    "--text-secondary",
    "--text-muted",
    "--graph-node-bg-root",
    "--graph-node-bg-raw",
    "--graph-node-bg-sidecar",
    "--graph-node-bg-export",
    "--graph-node-bg-neutral",
    "--graph-node-border-root",
    "--graph-node-border-raw",
    "--graph-node-border-sidecar",
    "--graph-node-border-export",
    "--graph-node-border-neutral",
    "--graph-edge-derived",
    "--graph-edge-final",
    "--graph-edge-proxy",
    "--graph-edge-sidecar",
    "--graph-edge-duplicate",
    "--graph-edge-frame",
    "--graph-edge-camera",
    "--graph-edge-default",
    "--graph-text",
  ];

  for (const token of requiredTokens) {
    it(`declares ${token} in dark theme`, () => {
      expect(darkTokens.has(token)).toBe(true);
    });
    it(`declares ${token} in light theme`, () => {
      expect(lightTokens.has(token)).toBe(true);
    });
  }

  // Per-theme invertibility contract: in light mode the neutral ladder
  // should resolve to a *light* value, while in dark mode it should resolve
  // to a *dark* value. This is the cheapest invariant that catches "I
  // accidentally pasted the same hex into both themes" regressions. The
  // semantic surface tokens (--surface-*, --text-*) are aliases of the
  // neutral ladder, so we only need to assert the source-of-truth stops.
  describe("light/dark token divergence", () => {
    const tokensThatMustDiffer = [
      "--color-neutral-950",
      "--color-neutral-900",
      "--color-neutral-100",
    ];

    for (const token of tokensThatMustDiffer) {
      it(`${token} resolves to different values per theme`, () => {
        const dark = darkTokens.get(token);
        const light = lightTokens.get(token);
        expect(dark, `missing ${token} in dark theme`).toBeDefined();
        expect(light, `missing ${token} in light theme`).toBeDefined();
        expect(dark).not.toBe(light);
      });
    }

    it("--color-neutral-950 in light mode is a near-white hex (page background)", () => {
      const light = lightTokens.get("--color-neutral-950");
      expect(light).toBeDefined();
      expect(light).toMatch(/^#[0-9a-fA-F]{3,6}$/);
      const r = parseInt(light!.slice(1, 3), 16);
      const g = parseInt(light!.slice(3, 5), 16);
      const b = parseInt(light!.slice(5, 7), 16);
      expect(r + g + b).toBeGreaterThan(600);
    });

    it("--color-neutral-100 in light mode is dark (primary text contrast on light page)", () => {
      const light = lightTokens.get("--color-neutral-100");
      expect(light).toMatch(/^#[0-9a-fA-F]{3,6}$/);
      const r = parseInt(light!.slice(1, 3), 16);
      const g = parseInt(light!.slice(3, 5), 16);
      const b = parseInt(light!.slice(5, 7), 16);
      expect(r + g + b).toBeLessThan(200);
    });
  });

  // Theme-invariant accent borders/edges (category identity colors) must
  // NOT differ between themes, otherwise the lineage graph's category
  // semantics shift between modes.
  const themeInvariantTokens = [
    "--graph-node-border-raw",
    "--graph-node-border-sidecar",
    "--graph-node-border-export",
    "--graph-edge-derived",
    "--graph-edge-final",
    "--graph-edge-proxy",
    "--graph-edge-sidecar",
    "--graph-edge-duplicate",
    "--graph-edge-frame",
    "--graph-edge-camera",
  ];

  for (const token of themeInvariantTokens) {
    it(`${token} stays constant across themes (category identity)`, () => {
      expect(darkTokens.get(token)).toBe(lightTokens.get(token));
    });
    // Equal strings say nothing about an undeclared var() target.
    it(`${token} resolves to a hex declared in theme.css`, () => {
      expect(() => resolveHex(darkTokens.get(token)!, darkTokens)).not.toThrow();
      expect(() => resolveHex(lightTokens.get(token)!, lightTokens)).not.toThrow();
    });
  }

  /*
   * Custom color names must be registered in an @theme block. Tailwind v4
   * generates utilities from the default theme's variables, so re-declaring
   * --color-neutral-* under :root is enough for palette names, but names
   * Tailwind never registered (brand, brand-dark, neutral-750) emit NO CSS
   * at all unless declared in @theme -- verified against a build: before
   * this registration, `bg-brand` appeared 0 times in the built CSS while
   * 13 CTAs depended on it (Hermes round-8 critical on PR #491). The
   * un-layered :root[data-theme] blocks override these layered values on
   * theme swap, so @theme and :root must BOTH carry every custom name.
   */
  describe("@theme registration of custom color names", () => {
    const CUSTOM_COLOR_TOKENS = ["--color-brand", "--color-brand-dark", "--color-neutral-750"];

    function extractThemeBlock(css: string): string {
      const idx = css.indexOf("@theme");
      if (idx === -1) throw new Error("no @theme block found in theme.css");
      const openBrace = css.indexOf("{", idx);
      let depth = 1;
      let j = openBrace + 1;
      while (j < css.length && depth > 0) {
        if (css[j] === "{") depth++;
        else if (css[j] === "}") depth--;
        j++;
      }
      if (depth !== 0) throw new Error("@theme block is unbalanced");
      return css.slice(openBrace + 1, j - 1);
    }

    const themeBlock = extractThemeBlock(themeCss);
    const themeTokens = tokensIn(themeBlock);

    for (const token of CUSTOM_COLOR_TOKENS) {
      it(`@theme declares ${token} so the Tailwind utility exists`, () => {
        expect(themeTokens.get(token)).toMatch(/^#[0-9a-fA-F]{3,8}$/);
      });
      it(`${token} is also re-declared per theme (override contract)`, () => {
        expect(darkTokens.has(token)).toBe(true);
        expect(lightTokens.has(token)).toBe(true);
      });
    }
  });

  /*
   * The app's `dark:` variant must key off the data-theme attribute, not
   * the OS prefers-color-scheme media query: useTheme can force light/dark
   * independent of the OS, and Tailwind v4's default dark: variant would
   * desync from the rendered palette (#493 S3). Registered in theme.css
   * via @custom-variant.
   */
  it("registers the dark: variant on data-theme", () => {
    const idx = themeCss.indexOf("@custom-variant dark");
    expect(idx).toBeGreaterThanOrEqual(0);
    const line = themeCss.slice(idx, themeCss.indexOf("\n", idx));
    expect(line).toContain('[data-theme="dark"]');
  });
/*
 * Follow a `var(--token)` chain through one theme's tokens down to a hex
 * colour. Throws on anything that is not a plain var() alias or a hex, so a
 * token rewritten to color-mix()/rgb() fails loudly instead of being skipped.
 */
function resolveHex(value: string, tokens: Map<string, string>): string {
  let v = value.trim();
  for (let hops = 0; hops < 10; hops++) {
    const alias = /^var\((--[a-z0-9-]+)\)$/i.exec(v);
    if (!alias) break;
    const next = tokens.get(alias[1].toLowerCase());
    if (next === undefined) throw new Error(`${alias[1]} is not declared in this theme`);
    v = next.trim();
  }
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(v);
  if (!hex) throw new Error(`"${value}" does not resolve to a hex colour (got "${v}")`);
  const h = hex[1].length === 3 ? [...hex[1]].map((c) => c + c).join("") : hex[1];
  return `#${h.toLowerCase()}`;
}

/** WCAG 2.x contrast ratio between two #rrggbb colours. */
function contrastRatio(a: string, b: string): number {
  const lum = (hex: string) => {
    const [r, g, bl] = [1, 3, 5].map((i) => {
      const c = parseInt(hex.slice(i, i + 2), 16) / 255;
      return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * bl;
  };
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

  /*
   * xyflow overrides (#571). xyflow reads `var(--xy-NAME, var(--xy-NAME-default))`
   * and declares the `-default` names on `.react-flow` itself, so a
   * `-default` override on :root is silently shadowed (edge labels and the
   * zoom controls rendered light-on-light in dark mode). Every --xy-* name
   * theme.css sets must be an un-suffixed name the installed xyflow
   * stylesheet actually consumes -- this also catches typos such as
   * `--xy-controls-button-border` vs `--xy-controls-button-border-color`.
   *
   * A dependency bump that renames an xyflow variable will deliberately fail
   * the "is a name xyflow reads" test below: update theme.css to the new name
   * rather than loosening the test.
   */
  describe("xyflow overrides", () => {
    const xyflowCss = readFileSync(
      createRequire(import.meta.url).resolve("@xyflow/react/dist/style.css"),
      "utf8"
    );
    const xyTokens = new Map<string, string>();
    for (const b of blocks) {
      for (const [k, v] of tokensIn(b.body)) if (k.startsWith("--xy-")) xyTokens.set(k, v);
    }

    it("declares xyflow overrides", () => {
      expect(xyTokens.size).toBeGreaterThan(0);
    });

    for (const token of [
      "--xy-edge-label-background-color",
      "--xy-edge-label-color",
      "--xy-controls-button-background-color",
      "--xy-controls-button-background-color-hover",
      "--xy-controls-button-color",
      "--xy-controls-button-border-color",
    ]) {
      it(`themes ${token}`, () => {
        expect(xyTokens.has(token)).toBe(true);
      });
    }

    // The #571 regression values themselves: a swap to a hard-coded colour
    // would pass the name checks below but break one of the two themes.
    it("edge labels use the canvas surface and graph text tokens", () => {
      expect(xyTokens.get("--xy-edge-label-background-color")).toBe("var(--surface-canvas)");
      expect(xyTokens.get("--xy-edge-label-color")).toBe("var(--graph-text)");
    });

    // Resolving through a theme token (below) says nothing about what it
    // resolves to; check legibility per theme for each foreground/background
    // pair xyflow draws together (WCAG AA for normal text).
    describe("legibility per theme", () => {
      const pairs: Array<[label: string, fg: string, bg: string]> = [
        ["edge label", "--xy-edge-label-color", "--xy-edge-label-background-color"],
        ["controls", "--xy-controls-button-color", "--xy-controls-button-background-color"],
        ["controls (hover)", "--xy-controls-button-color-hover", "--xy-controls-button-background-color-hover"],
      ];
      for (const [theme, tokens] of [["dark", darkTokens], ["light", lightTokens]] as const) {
        for (const [label, fg, bg] of pairs) {
          it(`${label} text is at least 4.5:1 on its background in ${theme}`, () => {
            const fgValue = xyTokens.get(fg);
            const bgValue = xyTokens.get(bg);
            expect(fgValue, `${fg} is not set`).toBeDefined();
            expect(bgValue, `${bg} is not set`).toBeDefined();
            const ratio = contrastRatio(resolveHex(fgValue!, tokens), resolveHex(bgValue!, tokens));
            expect(ratio, `${fg} on ${bg} in ${theme}: ${ratio.toFixed(2)}:1`).toBeGreaterThanOrEqual(4.5);
          });
        }
      }

      it("resolveHex follows alias chains and rejects non-hex values", () => {
        const t = new Map([["--a", "var(--b)"], ["--b", "#FFF"], ["--c", "color-mix(in srgb, red, blue)"]]);
        expect(resolveHex("var(--a)", t)).toBe("#ffffff");
        expect(() => resolveHex("var(--c)", t)).toThrow(/hex colour/);
        expect(() => resolveHex("var(--missing)", t)).toThrow(/not declared/);
      });

      it("contrastRatio matches the WCAG reference values", () => {
        expect(contrastRatio("#000000", "#ffffff")).toBeCloseTo(21, 5);
        expect(contrastRatio("#777777", "#777777")).toBeCloseTo(1, 5);
      });
    });

    for (const [token, value] of xyTokens) {
      it(`${token} resolves through a theme token`, () => {
        // Hard-coded colours would be identical in both themes.
        expect(value === "transparent" || value.includes("var(--")).toBe(true);
      });
    }

    for (const token of xyTokens.keys()) {
      it(`${token} is a name xyflow reads ahead of its own default`, () => {
        expect(token.endsWith("-default")).toBe(false);
        expect(xyflowCss).toContain(`var(${token},`);
      });
    }
  });
});
