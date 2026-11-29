/*
 * Apply the persisted color theme to <html data-theme> before React
 * mounts, so first paint already matches the user's choice and there
 * is no flash of the wrong theme. Runs synchronously, no external
 * dependencies. The branchdam.theme localStorage key is the same one
 * useTheme() writes; this script just does it earlier so the
 * initial stylesheet resolves with the right tokens.
 *
 * A separate same-origin file, not an inline script: the server's CSP
 * (default-src 'self', no script-src) blocks inline scripts, which kept
 * this from ever running in production.
 *
 * Anything that throws here (missing storage, opaque-origin iframe)
 * leaves the data-theme attribute unset and the :root default (dark)
 * applies -- matching what the app shipped before this commit.
 */
(function () {
  try {
    var raw = localStorage.getItem("branchdam.theme");
    var mode = raw ? JSON.parse(raw) : "system";
    var resolved = mode === "light" || mode === "dark"
      ? mode
      : (window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
    document.documentElement.setAttribute("data-theme", resolved);
    document.documentElement.style.colorScheme = resolved;
  } catch (e) {
    /* fall back to :root default */
  }
})();
