import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const app = readFileSync(fileURLToPath(new URL("../src/renderer/App.tsx", import.meta.url)), "utf8");
const printers = readFileSync(fileURLToPath(new URL("../src/renderer/features/printers/PrintersView.tsx", import.meta.url)), "utf8");
const computers = readFileSync(fileURLToPath(new URL("../src/renderer/features/computers/ComputersView.tsx", import.meta.url)), "utf8");
const settings = readFileSync(fileURLToPath(new URL("../src/renderer/features/settings/SettingsView.tsx", import.meta.url)), "utf8");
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
    expect(preload).toContain('repairStartupSettings: () => ipcRenderer.invoke("app:repair-startup-settings")');
    expect(settings).toContain("Start when I sign in");
    expect(settings).toContain("Repair startup");
    expect(main).toContain("applyAndVerifyStartupPreference");
    expect(main).toContain("startup_registration_verified");
  });

  it("exposes one product version with exact component identity for diagnostics", () => {
    expect(preload).toContain('getBuildInfo: () => ipcRenderer.invoke("app:get-build-info")');
    expect(preload).toContain("copyVersionInfo");
    expect(main).toContain('ipcMain.handle("app:get-build-info"');
    expect(main).toContain('ipcMain.handle("app:copy-version-info"');
    expect(settings).toContain("About RelayPrint");
    expect(settings).toContain("Background service");
    expect(settings).toContain("Technical details");
    expect(settings).toContain("LAN protocol");
    expect(settings).toContain("Copy version information");
    expect(agentClient).toContain("protocolVersion: this.ready.protocolVersion");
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
    expect(boundary).toContain("Reset display settings");
    expect(boundary).toContain("Open logs");
    expect(main).toContain('ipcMain.on("app:renderer-error"');
    expect(main).toContain('scheduleRendererRecovery("process-gone")');
    expect(main).toContain('scheduleRendererRecovery("load-failed")');
    expect(main).toContain('action: "recreate_window"');
    expect(main).toContain("renderer_recovery_exhausted");
  });

  it("restarts the background agent with bounded backoff after an unexpected exit", () => {
    expect(main).toContain('startAgentInBackground("app_ready")');
    expect(main).toContain("agent_background_start_failed");
    expect(agentClient).toContain("agent_restart_scheduled");
    expect(agentClient).toContain("agent_restart_attempt");
    expect(agentClient).toContain("Math.min(1_000 * 2 ** Math.min(attempt - 1, 5), 30_000)");
    expect(agentClient).toContain("if (!wasStopping) this.scheduleRestart");
  });
});

describe("printer and computer list semantics", () => {
  it("shows availability only for shared local printers or reachable remote printers", () => {
    expect(printers).toContain("share-availability-dot");
    expect(printers).toContain("printer.shared && printer.status !== \"offline\"");
    expect(printers).toContain("onlineHosts.has(printer.hostDeviceId)");
    expect(printers).toContain(">Installed</span>");
    expect(printers).not.toContain("Shared by ${printer.ownerName}");
  });

  it("separates this computer, paired hosts, and nearby discoveries", () => {
    expect(computers).toContain("<span>This computer</span>");
    expect(computers).toContain("<span>Connected computers</span>");
    expect(computers).toContain("<span>Nearby computers</span>");
    expect(computers).toContain("printerCountFor");
    expect(computers).not.toContain("device.printerIds.length");
  });
});
