export type ThemePreference = "system" | "light" | "dark";
export type ResolvedTheme = Exclude<ThemePreference, "system">;

export const themeStorageKey = "relayprint-theme";

export const themeOptions: Array<{ value: ThemePreference; label: string; description: string }> = [
  { value: "system", label: "System", description: "Follow Windows or macOS" },
  { value: "light", label: "Light", description: "Use a light background" },
  { value: "dark", label: "Dark", description: "Use a dark background" },
];

export function readThemePreference(storage: Pick<Storage, "getItem"> = window.localStorage): ThemePreference {
  try {
    const value = storage.getItem(themeStorageKey);
    return value === "light" || value === "dark" || value === "system" ? value : "system";
  } catch {
    return "system";
  }
}

export function resolveTheme(preference: ThemePreference, systemPrefersDark: boolean): ResolvedTheme {
  return preference === "system" ? (systemPrefersDark ? "dark" : "light") : preference;
}

export function applyResolvedTheme(root: HTMLElement, preference: ThemePreference, systemPrefersDark: boolean): ResolvedTheme {
  const resolved = resolveTheme(preference, systemPrefersDark);
  root.dataset.theme = resolved;
  root.style.colorScheme = resolved;
  return resolved;
}

export function bootstrapTheme(): ThemePreference {
  const preference = readThemePreference();
  applyResolvedTheme(document.documentElement, preference, window.matchMedia("(prefers-color-scheme: dark)").matches);
  return preference;
}
