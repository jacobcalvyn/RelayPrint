import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const app = readFileSync(fileURLToPath(new URL("../src/renderer/App.tsx", import.meta.url)), "utf8");
const boundary = readFileSync(fileURLToPath(new URL("../src/renderer/ErrorBoundary.tsx", import.meta.url)), "utf8");
const main = readFileSync(fileURLToPath(new URL("../src/main/main.ts", import.meta.url)), "utf8");
const packageConfig = readFileSync(fileURLToPath(new URL("../package.json", import.meta.url)), "utf8");
const preload = readFileSync(fileURLToPath(new URL("../src/main/preload.ts", import.meta.url)), "utf8");
const agentClient = readFileSync(fileURLToPath(new URL("../src/main/agent-client.ts", import.meta.url)), "utf8");

describe("desktop lifecycle hardening", () => {
  it("keeps Windows sharing available after the main window is closed", () => {
    expect(main).toContain("new Tray(");
    expect(main).toContain('createdWindow.on("close"');
    expect(main).toContain("window_hidden_to_tray");
    expect(main).toContain("Printer sharing stays available from the system tray.");
    expect(main).toContain("requestSingleInstanceLock");
    expect(packageConfig).toContain('"to": "tray-icon.png"');
  });

  it("allows the display to turn off while keeping an active printer host awake", () => {
    expect(main).toContain('powerSaveBlocker.start("prevent-app-suspension")');
    expect(main).toContain("displayMaySleep: true");
    expect(main).toContain('powerMonitor.on("resume"');
    expect(main).toContain('path: "/v1/network/discover"');
  });

  it("enables a configurable background login item by default", () => {
    expect(main).toContain("initializeStartupPreference");
    expect(main).toContain("app.setLoginItemSettings");
    expect(main).toContain('startupArguments = ["--background"]');
    expect(main).toContain("window_started_hidden");
    expect(preload).toContain('getStartupSettings: () => ipcRenderer.invoke("app:get-startup-settings")');
    expect(preload).toContain('setStartupSettings: (enabled: boolean) => ipcRenderer.invoke("app:set-startup-settings", enabled)');
    expect(app).toContain("Start when I sign in");
  });

  it("isolates source builds from installed application data", () => {
    expect(main).toContain('app.isPackaged ? "RelayPrint" : "RelayPrint Development"');
    expect(main).toContain("process.env.RELAYPRINT_USER_DATA_DIR?.trim()");
    expect(main).toContain('app.setPath("userData", userDataPath)');
    expect(agentClient).toContain("if (!app.isPackaged)");
    expect(agentClient).toContain('args.push("--ipp-proxy-port=0")');
  });

  it("prevents malformed legacy state from becoming an unrecoverable blank window", () => {
    expect(boundary).toContain("RelayPrint needs to reload");
    expect(boundary).toContain("reportRendererError");
    expect(main).toContain('ipcMain.on("app:renderer-error"');
    expect(main).toContain('scheduleRendererRecovery("process-gone")');
    expect(main).toContain('scheduleRendererRecovery("load-failed")');
    expect(main).toContain('action: "recreate_window"');
    expect(main).toContain("renderer_recovery_exhausted");
  });

  it("restarts the background agent with bounded backoff after an unexpected exit", () => {
    expect(agentClient).toContain("agent_restart_scheduled");
    expect(agentClient).toContain("agent_restart_attempt");
    expect(agentClient).toContain("Math.min(1_000 * 2 ** Math.min(attempt - 1, 5), 30_000)");
    expect(agentClient).toContain("if (!wasStopping) this.scheduleRestart");
  });
});

describe("printer and computer list semantics", () => {
  it("shows availability only for shared local printers or reachable remote printers", () => {
    expect(app).toContain("share-availability-dot");
    expect(app).toContain("printer.shared && printer.status !== \"offline\"");
    expect(app).toContain("onlineHosts.has(printer.hostDeviceId)");
    expect(app).toContain(">Installed</span>");
    expect(app).not.toContain("Shared by ${printer.ownerName}");
  });

  it("separates this computer from printer hosts", () => {
    expect(app).toContain("<span>This computer</span>");
    expect(app).toContain("<span>Printer hosts</span>");
    expect(app).toContain("printerCountFor");
    expect(app).not.toContain("device.printerIds.length");
  });
});
