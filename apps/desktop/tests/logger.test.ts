import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { FileLogger } from "../src/main/logger";

const tempDirectories: string[] = [];

afterEach(() => {
  for (const directory of tempDirectories.splice(0)) {
    rmSync(directory, { recursive: true, force: true });
  }
});

describe("FileLogger", () => {
  it("redacts sensitive fields and flattens log lines", () => {
    const path = temporaryLogPath();
    const logger = new FileLogger(path);

    logger.info("diagnostic", {
      deviceId: "device-1\nforged-line",
      token: "must-not-appear",
      pairingPin: "123456",
      body: "secret request",
    });

    const content = readFileSync(path, "utf8");
    expect(content).toContain("device-1 forged-line");
    expect(content).not.toContain("must-not-appear");
    expect(content).not.toContain("123456");
    expect(content).not.toContain("secret request");
    expect(content.trim().split("\n")).toHaveLength(1);
  });

  it("rotates bounded log backups", () => {
    const path = temporaryLogPath();
    const logger = new FileLogger(path, 170, 2);

    logger.info("first", { marker: "a".repeat(70) });
    logger.info("second", { marker: "b".repeat(70) });
    logger.info("third", { marker: "c".repeat(70) });

    expect(existsSync(path)).toBe(true);
    expect(existsSync(`${path}.1`)).toBe(true);
    expect(existsSync(`${path}.2`)).toBe(true);
  });
});

function temporaryLogPath(): string {
  const directory = mkdtempSync(join(tmpdir(), "relayprint-logger-"));
  tempDirectories.push(directory);
  return join(directory, "desktop.log");
}
