/*
 * Apply the persisted color theme to <html data-theme> before React mounts,
 * so first paint already matches the user's choice and there is no flash of
 * the wrong theme. Loaded by index.html as a classic, synchronous,
 * same-origin <script src> (not inline): the server's CSP is
 * `default-src 'self'` with no 'unsafe-inline' for scripts, which blocks an
 * inline script and logs a console error on every page. The
 * branchdam.theme localStorage key is the same one useTheme() writes; this
 * just reads it earlier so the initial stylesheet resolves with the right
 * tokens.
 *
 * Anything that throws here (missing storage, opaque-origin iframe) leaves
 * the data-theme attribute unset and the :root default (dark) applies.
 */
(function () {
  try {
    var raw = localStorage.getItem("branchdam.theme");
    var mode = raw ? JSON.parse(raw) : "system";
    var resolved =
      mode === "light" || mode === "dark"
        ? mode
        : window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches
          ? "dark"
          : "light";
    document.documentElement.setAttribute("data-theme", resolved);
    document.documentElement.style.colorScheme = resolved;
  } catch (e) {
    /* fall back to :root default */
  }
})();
