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
// Parsed as HTML (not matched with a regex), so tag case and spacing cannot
// hide a script from the check.
const doc = new DOMParser().parseFromString(
  readFileSync(join(web, "index.html"), "utf8"),
  "text/html",
);
const scripts = [...doc.querySelectorAll("script")];

describe("index.html scripts under the CSP", () => {
  it("has no inline script: every <script> loads a file", () => {
    expect(scripts.length).toBeGreaterThan(0);
    for (const script of scripts) {
      const body = script.textContent ?? "";
      expect(
        script.getAttribute("src"),
        `inline <script>${body.slice(0, 40)}…`,
      ).toBeTruthy();
      expect(body.trim()).toBe("");
    }
  });

  it("loads the theme bootstrap synchronously, before the app module", () => {
    const theme = scripts.findIndex(
      (s) => s.getAttribute("src") === "/theme-init.js",
    );
    const app = scripts.findIndex((s) => s.getAttribute("type") === "module");
    expect(theme).toBeGreaterThanOrEqual(0);
    const el = scripts[theme];
    expect(el.hasAttribute("defer") || el.hasAttribute("async")).toBe(false);
    expect(el.getAttribute("type")).toBeNull();
    expect(theme).toBeLessThan(app);
    expect(existsSync(join(web, "public", "theme-init.js"))).toBe(true);
  });
});
