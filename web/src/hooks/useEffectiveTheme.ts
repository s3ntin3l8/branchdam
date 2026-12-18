import { useContext } from "react";
import { ThemeContext } from "./themeContext";
import type { ThemeResolved } from "./useTheme";

// The theme currently applied to <html>. Unlike useThemeContext it does not
// throw outside a ThemeProvider: a tree without one is the app's default
// dark theme.
export function useEffectiveTheme(): ThemeResolved {
  return useContext(ThemeContext)?.effective ?? "dark";
}
