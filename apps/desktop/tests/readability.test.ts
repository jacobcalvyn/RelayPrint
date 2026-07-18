import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const styles = readFileSync(fileURLToPath(new URL("../src/renderer/styles.css", import.meta.url)), "utf8");
const app = readFileSync(fileURLToPath(new URL("../src/renderer/App.tsx", import.meta.url)), "utf8");
const appTypes = readFileSync(fileURLToPath(new URL("../src/renderer/app/types.ts", import.meta.url)), "utf8");
const settings = readFileSync(fileURLToPath(new URL("../src/renderer/features/settings/SettingsView.tsx", import.meta.url)), "utf8");
const network = readFileSync(fileURLToPath(new URL("../src/renderer/features/network/NetworkReadiness.tsx", import.meta.url)), "utf8");
const printers = readFileSync(fileURLToPath(new URL("../src/renderer/features/printers/PrintersView.tsx", import.meta.url)), "utf8");
const renderer = [app, appTypes, settings, network, printers].join("\n");
const main = readFileSync(fileURLToPath(new URL("../src/main/main.ts", import.meta.url)), "utf8");
const rendererMain = readFileSync(fileURLToPath(new URL("../src/renderer/main.tsx", import.meta.url)), "utf8");

describe("desktop readability", () => {
  it("does not use text smaller than the 11px caption token", () => {
    const fontTokens = [...styles.matchAll(/--font-[\w-]+:\s*(\d+)px/g)].map((match) => Number(match[1]));
    const literalSizes = [...styles.matchAll(/font-size:\s*(\d+)px/g)].map((match) => Number(match[1]));

    expect(fontTokens.length).toBeGreaterThan(0);
    expect(Math.min(...fontTokens, ...literalSizes)).toBeGreaterThanOrEqual(11);
    expect(styles).toContain("--font-body: 14px");
    expect(styles).toContain("--control-height: 40px");
    expect(styles).toContain("min-height: 44px");
    expect(styles).toContain("grid-template-rows: minmax(0, 1fr)");
    expect(styles).toContain(".workspace { min-width: 0; min-height: 0;");
  });

  it("offers persistent interface scaling and visible accessibility semantics", () => {
    expect(renderer).toContain('label: "Large"');
    expect(renderer).toContain('label: "Extra large"');
    expect(app).toContain('aria-live="polite"');
    expect(app).toContain('aria-current={view === item.id ? "page" : undefined}');
    expect(renderer).toContain('aria-pressed={uiScale === option.value}');
    expect(renderer).not.toContain('style.setProperty("zoom"');
    expect(app).toContain('rootStyle.setProperty("--font-body"');
    expect(main).toContain('ipcMain.handle("app:set-zoom-factor"');
  });

  it("offers persistent system, light, and dark themes without a startup flash", () => {
    expect(renderer).toContain('role="radiogroup"');
    expect(renderer).toContain('aria-checked={theme === option.value}');
    expect(app).toContain('window.localStorage.setItem(themeStorageKey, theme)');
    expect(app).toContain('query.addEventListener("change", apply)');
    expect(rendererMain).toContain("bootstrapTheme();");
    expect(styles).toContain(':root[data-theme="light"]');
    expect(styles).toContain("color-scheme: light");
    expect(styles).toContain("--surface-input:");
  });

  it("keeps technical diagnostics out of the main work surfaces", () => {
    expect(renderer).not.toContain("LAN print workspace");
    expect(renderer).not.toContain("Discover a RelayPrint host automatically");
    expect(renderer).not.toContain("Automatic discovery: mDNS");
    expect(renderer).not.toContain("Agent online");
    expect(renderer).toContain("Ready to find computers");
    expect(renderer).toContain("Printer details");
    expect(renderer).toContain("Local network access");
    expect(styles).not.toContain("radial-gradient");
  });
});
