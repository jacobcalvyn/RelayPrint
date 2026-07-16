import { mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";

export type DesktopPreferences = {
  startAtLogin: boolean;
};

export type DesktopPreferencesLoad = {
  preferences: DesktopPreferences;
  created: boolean;
  recovered: boolean;
};

const defaultPreferences: DesktopPreferences = {
  startAtLogin: true,
};

export function ensureDesktopPreferences(filePath: string): DesktopPreferencesLoad {
  try {
    const parsed = JSON.parse(readFileSync(filePath, "utf8")) as Partial<DesktopPreferences>;
    if (typeof parsed.startAtLogin === "boolean") {
      return { preferences: { startAtLogin: parsed.startAtLogin }, created: false, recovered: false };
    }
    writeDesktopPreferences(filePath, defaultPreferences);
    return { preferences: { ...defaultPreferences }, created: false, recovered: true };
  } catch (error) {
    const missing = error instanceof Error && "code" in error && error.code === "ENOENT";
    writeDesktopPreferences(filePath, defaultPreferences);
    return { preferences: { ...defaultPreferences }, created: missing, recovered: !missing };
  }
}

export function writeDesktopPreferences(filePath: string, preferences: DesktopPreferences): void {
  mkdirSync(dirname(filePath), { recursive: true });
  const temporaryPath = `${filePath}.${process.pid}.tmp`;
  writeFileSync(temporaryPath, `${JSON.stringify(preferences, null, 2)}\n`, { encoding: "utf8", mode: 0o600 });
  renameSync(temporaryPath, filePath);
}
