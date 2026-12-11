/** Light/dark theme: a stored preference, resolved against the OS setting. */
export type ThemePref = "system" | "light" | "dark";
export type Theme = "light" | "dark";

const KEY = "bloomery.theme";
const PREFS: readonly ThemePref[] = ["system", "light", "dark"];
const THEME_COLOR: Record<Theme, string> = { dark: "#0a0c10", light: "#f6f5f2" };

export function parsePref(v: string | null): ThemePref {
  return PREFS.includes(v as ThemePref) ? (v as ThemePref) : "system";
}

export function resolveTheme(pref: ThemePref, systemDark: boolean): Theme {
  if (pref === "system") return systemDark ? "dark" : "light";
  return pref;
}

const media = (): MediaQueryList => window.matchMedia("(prefers-color-scheme: dark)");

export function loadPref(): ThemePref {
  try {
    return parsePref(localStorage.getItem(KEY));
  } catch {
    return "system";
  }
}

/** applyTheme sets <html data-theme> and the browser chrome color, without animating the switch. */
export function applyTheme(pref: ThemePref): Theme {
  const theme = resolveTheme(pref, media().matches);
  const root = document.documentElement;
  root.classList.add("theme-switching");
  root.dataset.theme = theme;
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", THEME_COLOR[theme]);
  requestAnimationFrame(() => root.classList.remove("theme-switching"));
  return theme;
}

export function savePref(pref: ThemePref): void {
  try {
    if (pref === "system") localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, pref);
  } catch {
    // Storage can be off (private mode); the choice then lasts for this page only.
  }
  applyTheme(pref);
}

/** initTheme applies the stored preference and follows OS changes while it is "system". */
export function initTheme(): void {
  applyTheme(loadPref());
  media().addEventListener("change", () => {
    if (loadPref() === "system") applyTheme("system");
  });
}
