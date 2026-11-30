/// <reference types="node" />
// The server's CSP (internal/httpapi/server.go) allows no inline script, so an
// inline <script> in index.html is blocked on every page: a console error on
// every screen, which the visual check's health gate reports as new on every
// new scene. This pins the theme bootstrap as an external, same-origin file.
import { describe, expect, it } from "vitest";
import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const web = join(dirname(fileURLToPath(import.meta.url)), "..");
const html = readFileSync(join(web, "index.html"), "utf8");
const scripts = [...html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/g)];

describe("index.html scripts under the CSP", () => {
  it("has no inline script: every <script> loads a file", () => {
    expect(scripts.length).toBeGreaterThan(0);
    for (const [, attrs, body] of scripts) {
      expect(attrs, `inline <script>${body.slice(0, 40)}…`).toMatch(/\bsrc=/);
      expect(body.trim()).toBe("");
    }
  });

  it("loads the theme bootstrap synchronously, before the app module", () => {
    const srcs = scripts.map(([, attrs]) => attrs);
    const theme = srcs.findIndex((a) => a.includes('src="/theme-init.js"'));
    const app = srcs.findIndex((a) => a.includes('type="module"'));
    expect(theme).toBeGreaterThanOrEqual(0);
    expect(srcs[theme]).not.toMatch(/\b(defer|async|type="module")/);
    expect(theme).toBeLessThan(app);
    expect(existsSync(join(web, "public", "theme-init.js"))).toBe(true);
  });
});
