import { readFileSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { mkdtempSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { ensureDesktopPreferences, writeDesktopPreferences } from "./desktop-preferences";

describe("desktop preferences", () => {
  it("enables start at login by default for a new installation", () => {
    const filePath = join(mkdtempSync(join(tmpdir(), "relayprint-preferences-")), "desktop-settings.json");
    const loaded = ensureDesktopPreferences(filePath);

    expect(loaded.created).toBe(true);
    expect(loaded.preferences.startAtLogin).toBe(true);
    expect(JSON.parse(readFileSync(filePath, "utf8"))).toEqual({ startAtLogin: true });
  });

  it("preserves a disabled user preference", () => {
    const filePath = join(mkdtempSync(join(tmpdir(), "relayprint-preferences-")), "desktop-settings.json");
    writeDesktopPreferences(filePath, { startAtLogin: false });

    expect(ensureDesktopPreferences(filePath).preferences.startAtLogin).toBe(false);
  });
});
