import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const main = readFileSync(fileURLToPath(new URL("../src/main/main.ts", import.meta.url)), "utf8");
const bridge = readFileSync(fileURLToPath(new URL("../src/main/windows-print-bridge.ts", import.meta.url)), "utf8");
const windowsPlatform = readFileSync(fileURLToPath(new URL("../../../services/agent/internal/platform/platform_windows.go", import.meta.url)), "utf8");
const winspool = readFileSync(fileURLToPath(new URL("../../../services/agent/internal/platform/winspool_windows.go", import.meta.url)), "utf8");

describe("Windows print pipeline", () => {
  it("renders PDF through the authenticated Electron bridge instead of shell PrintTo", () => {
    expect(windowsPlatform).not.toContain("-Verb PrintTo");
    expect(windowsPlatform).toContain("RELAYPRINT_WINDOWS_PRINT_BRIDGE_TOKEN");
    expect(bridge).toContain("timingSafeEqual");
    expect(bridge).toContain("realpath(this.spoolDir)");
    expect(bridge).toContain("printWindow.webContents.print");
  });

  it("tracks and cancels native jobs through Winspool", () => {
    expect(winspool).toContain('NewLazySystemDLL("winspool.drv")');
    expect(winspool).toContain('NewProc("EnumJobsW")');
    expect(winspool).toContain('NewProc("GetJobW")');
    expect(winspool).toContain('NewProc("SetJobW")');
    expect(winspool).toContain("jobControlCancel");
    expect(windowsPlatform).toContain("go detectNewWindowsPrintJob");
    expect(windowsPlatform).not.toContain("Win32_PrintJob");
  });

  it("uses software rendering and a renderer-ready handshake for the main window", () => {
    expect(main).toContain('if (process.platform === "win32") app.disableHardwareAcceleration()');
    expect(main).toContain('ipcMain.on("app:renderer-ready"');
    expect(main).toContain('logger.warn("renderer_ready_timeout", { action: "reload" })');
  });
});
