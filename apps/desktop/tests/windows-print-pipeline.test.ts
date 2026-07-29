import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { buildWindowsPrintOptions, normalizePrintTicket } from "../src/main/print-ticket";

const main = readFileSync(fileURLToPath(new URL("../src/main/main.ts", import.meta.url)), "utf8");
const bridge = readFileSync(fileURLToPath(new URL("../src/main/windows-print-bridge.ts", import.meta.url)), "utf8");
const printTicket = readFileSync(fileURLToPath(new URL("../src/main/print-ticket.ts", import.meta.url)), "utf8");
const windowsPlatform = readFileSync(fileURLToPath(new URL("../../../services/agent/internal/platform/platform_windows.go", import.meta.url)), "utf8");
const winspool = readFileSync(fileURLToPath(new URL("../../../services/agent/internal/platform/winspool_windows.go", import.meta.url)), "utf8");

describe("Windows print pipeline", () => {
  it("renders PDF through the authenticated Electron bridge instead of shell PrintTo", () => {
    expect(windowsPlatform).not.toContain("-Verb PrintTo");
    expect(windowsPlatform).toContain("RELAYPRINT_WINDOWS_PRINT_BRIDGE_TOKEN");
    expect(bridge).toContain("timingSafeEqual");
    expect(bridge).toContain("realpath(this.spoolDir)");
    expect(bridge).toContain("printWindow.webContents.print");
    expect(bridge).toContain("capturePage(undefined");
    expect(bridge).toContain("frameLooksUniformlyDark");
    expect(bridge).toContain("uniformly dark frame");
    expect(bridge).toContain("paintWhenInitiallyHidden: true");
    expect(bridge).toContain('backgroundColor: "#ffffff"');
    expect(bridge).toContain("backgroundThrottling: false");
    expect(printTicket).not.toContain("usePrinterDefaultPageSize: true");
  });

  it("maps a validated RelayPrint ticket to native Windows print options", () => {
    const ticket = normalizePrintTicket({
      mediaName: "om_100x150mm_100x150mm",
      widthMicrons: 100_000,
      heightMicrons: 150_000,
      orientation: 4,
      sides: "two-sided-short-edge",
      colorMode: "monochrome",
      quality: 4,
      resolutionDpi: 203,
    });
    const options = buildWindowsPrintOptions({ printerName: "Zebra", copies: 1, ticket });
    expect(options).toMatchObject({
      deviceName: "Zebra",
      pageSize: { width: 100_000, height: 150_000 },
      landscape: true,
      printBackground: false,
    });
    expect(options).not.toHaveProperty("usePrinterDefaultPageSize");
    expect(options).not.toHaveProperty("duplexMode");
    expect(options).not.toHaveProperty("color");
    expect(options).not.toHaveProperty("dpi");
  });

  it("uses the physical printer default only when no page size is selected", () => {
    const options = buildWindowsPrintOptions({
      printerName: "Canon",
      copies: 1,
      ticket: normalizePrintTicket({ orientation: 3 }),
    });
    expect(options).toMatchObject({
      deviceName: "Canon",
      usePrinterDefaultPageSize: true,
      landscape: false,
    });
    expect(options).not.toHaveProperty("pageSize");
  });

  it("rejects malformed media dimensions before reaching Electron", () => {
    expect(() => normalizePrintTicket({ widthMicrons: 100_000 })).toThrow("Print media dimensions are invalid");
    expect(() => normalizePrintTicket({ mediaName: "bad media;option" })).toThrow("Print media name is invalid");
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
