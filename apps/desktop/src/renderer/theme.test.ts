import { describe, expect, it } from "vitest";
import { applyResolvedTheme, readThemePreference, resolveTheme, themeStorageKey } from "./theme";

describe("application theme", () => {
  it("defaults to the system preference and validates persisted values", () => {
    expect(readThemePreference({ getItem: () => null })).toBe("system");
    expect(readThemePreference({ getItem: (key) => key === themeStorageKey ? "light" : null })).toBe("light");
    expect(readThemePreference({ getItem: () => "unsupported" })).toBe("system");
  });

  it("resolves the system preference without overriding explicit choices", () => {
    expect(resolveTheme("system", true)).toBe("dark");
    expect(resolveTheme("system", false)).toBe("light");
    expect(resolveTheme("light", true)).toBe("light");
    expect(resolveTheme("dark", false)).toBe("dark");
  });

  it("applies both the theme attribute and native color scheme", () => {
    const root = { dataset: {}, style: { colorScheme: "" } } as unknown as HTMLElement;

    expect(applyResolvedTheme(root, "system", false)).toBe("light");
    expect(root.dataset.theme).toBe("light");
    expect(root.style.colorScheme).toBe("light");

    expect(applyResolvedTheme(root, "dark", false)).toBe("dark");
    expect(root.dataset.theme).toBe("dark");
    expect(root.style.colorScheme).toBe("dark");
  });
});
