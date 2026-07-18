import { execFile } from "node:child_process";
import { basename, join } from "node:path";
import { promisify } from "node:util";
import { app, BrowserWindow, clipboard, dialog, ipcMain, Menu, nativeImage, powerMonitor, powerSaveBlocker, shell, Tray } from "electron";
import { AgentClient, type AgentRequest, type AgentRuntimeStatus } from "./agent-client.js";
import { ensureDesktopPreferences, writeDesktopPreferences, type DesktopPreferences } from "./desktop-preferences.js";
import { FileLogger } from "./logger.js";
import { WindowsPrintBridge } from "./windows-print-bridge.js";

app.setName("RelayPrint");
const userDataName = app.isPackaged ? "RelayPrint" : "RelayPrint Development";
const userDataPath = process.env.RELAYPRINT_USER_DATA_DIR?.trim() || join(app.getPath("appData"), userDataName);
app.setPath("userData", userDataPath);
if (process.platform === "win32") app.disableHardwareAcceleration();

const logDir = join(app.getPath("userData"), "logs");
const logger = new FileLogger(join(logDir, "desktop.log"));
const printBridge = new WindowsPrintBridge(logger, join(app.getPath("userData"), "agent", "spool"));
const agent = new AgentClient(logger, logDir, () => printBridge.environment(), setAgentRuntimeStatus);
const execFileAsync = promisify(execFile);
const relayPrintBundleId = "com.relayprint.desktop";
const desktopPreferencesPath = join(app.getPath("userData"), "desktop-settings.json");
const startupArguments = ["--background"];
let mainWindow: BrowserWindow | null = null;
type MainWindowReady = {
  browser: boolean;
  renderer: boolean;
  reloaded: boolean;
  recoveryAttempts: number;
  showWhenReady: boolean;
  timer?: NodeJS.Timeout;
  stableTimer?: NodeJS.Timeout;
};
let mainWindowReady: MainWindowReady | null = null;
let tray: Tray | null = null;
let isQuitting = false;
let trayHintShown = false;
let agentRuntimeStatus: AgentRuntimeStatus = "starting";
let sharedPrinterCount = 0;
let powerBlockerId: number | null = null;
let networkRecoveryTimer: NodeJS.Timeout | null = null;
let rendererRecoveryTimer: NodeJS.Timeout | null = null;
let unresponsiveTimer: NodeJS.Timeout | null = null;
let rendererRecoveryExhausted = false;
let desktopPreferences: DesktopPreferences = { startAtLogin: true };
let startHidden = process.argv.includes("--background");
let hiddenLaunchLogged = false;

logger.info("app_start", {
  appVersion: app.getVersion(),
  electronVersion: process.versions.electron,
  platform: process.platform,
  arch: process.arch,
  packaged: app.isPackaged,
  userDataPath,
  pid: process.pid,
});

function isTrustedSender(frameUrl: string): boolean {
  if (app.isPackaged) return frameUrl.startsWith("file:");
  return frameUrl.startsWith("http://127.0.0.1:5173");
}

function setAgentRuntimeStatus(status: AgentRuntimeStatus): void {
  agentRuntimeStatus = status;
  updateTrayMenu();
}

function showMainWindow(): void {
  startHidden = false;
  if (!mainWindow || mainWindow.isDestroyed()) {
    void createWindow();
    return;
  }
  if (mainWindowReady) mainWindowReady.showWhenReady = true;
  if (mainWindow.isMinimized()) mainWindow.restore();
  mainWindow.show();
  mainWindow.focus();
  logger.info("window_shown", { source: "system" });
}

type StartupSettings = {
  enabled: boolean;
  active: boolean;
  supported: boolean;
  status: "active" | "disabled" | "requires_approval" | "inactive" | "unavailable";
};

function startupIsSupported(): boolean {
  return app.isPackaged && (process.platform === "darwin" || process.platform === "win32");
}

function loginItemDetails(): Electron.LoginItemSettings | null {
  if (!startupIsSupported()) return null;
  return process.platform === "win32"
    ? app.getLoginItemSettings({ path: process.execPath, args: startupArguments })
    : app.getLoginItemSettings();
}

function applyStartupPreference(enabled: boolean): void {
  if (!startupIsSupported()) return;
  app.setLoginItemSettings(process.platform === "win32"
    ? { openAtLogin: enabled, path: process.execPath, args: startupArguments }
    : { openAtLogin: enabled });
}

function startupDelay(milliseconds: number): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, milliseconds);
    timer.unref();
  });
}

async function applyAndVerifyStartupPreference(enabled: boolean, source: "initialization" | "user" | "repair"): Promise<StartupSettings> {
  applyStartupPreference(enabled);
  let settings = currentStartupSettings();
  if (enabled && !settings.active && settings.status !== "requires_approval") {
    await startupDelay(350);
    applyStartupPreference(true);
    await startupDelay(350);
    settings = currentStartupSettings();
  }
  logger.info("startup_registration_verified", {
    source, requested: enabled, active: settings.active, status: settings.status,
    executable: basename(process.execPath), arguments: process.platform === "win32" ? startupArguments.join(" ") : "",
  });
  return settings;
}

function currentStartupSettings(): StartupSettings {
  const details = loginItemDetails();
  if (!details) {
    return { enabled: desktopPreferences.startAtLogin, active: false, supported: false, status: "unavailable" };
  }
  const active = process.platform === "win32" ? details.executableWillLaunchAtLogin : details.openAtLogin;
  const status = process.platform === "darwin" && details.status === "requires-approval"
    ? "requires_approval"
    : !desktopPreferences.startAtLogin
      ? "disabled"
      : active
        ? "active"
        : "inactive";
  return { enabled: desktopPreferences.startAtLogin, active, supported: true, status };
}

async function initializeStartupPreference(): Promise<void> {
  try {
    const loaded = ensureDesktopPreferences(desktopPreferencesPath);
    desktopPreferences = loaded.preferences;
    const settings = startupIsSupported()
      ? await applyAndVerifyStartupPreference(desktopPreferences.startAtLogin, "initialization")
      : currentStartupSettings();
    const details = loginItemDetails();
    if (process.platform === "darwin" && details?.wasOpenedAtLogin) startHidden = true;
    logger.info("startup_preference_initialized", {
      ...settings,
      created: loaded.created,
      recovered: loaded.recovered,
      startHidden,
    });
  } catch (error) {
    logger.error("startup_preference_initialization_failed", { error: errorMessage(error) });
  }
}

function createTray(): void {
  if (process.platform !== "win32" || tray) return;
  const iconPath = app.isPackaged
    ? join(process.resourcesPath, "tray-icon.png")
    : join(app.getAppPath(), "build", "icon.png");
  const icon = nativeImage.createFromPath(iconPath);
  if (icon.isEmpty()) {
    logger.error("tray_icon_unavailable", { iconPath });
    return;
  }
  tray = new Tray(icon.resize({ width: 20, height: 20 }));
  tray.on("click", showMainWindow);
  tray.on("balloon-click", showMainWindow);
  updateTrayMenu();
  logger.info("tray_ready");
}

function updateTrayMenu(): void {
  if (!tray) return;
  const statusLabel = agentRuntimeStatus === "online"
    ? sharedPrinterCount > 0
      ? `Ready · ${sharedPrinterCount} printer${sharedPrinterCount === 1 ? "" : "s"} shared`
      : "Ready · No printers shared"
    : agentRuntimeStatus === "starting"
      ? "Starting…"
      : "Service unavailable";
  tray.setToolTip(`RelayPrint — ${statusLabel}`);
  tray.setContextMenu(Menu.buildFromTemplate([
    { label: "Open RelayPrint", click: showMainWindow },
    { label: statusLabel, enabled: false },
    { type: "separator" },
    { label: "Quit RelayPrint", click: () => { isQuitting = true; app.quit(); } },
  ]));
}

function updateBackgroundHosting(payload: unknown): void {
  if (!payload || typeof payload !== "object" || !("printers" in payload) || !Array.isArray(payload.printers)) return;
  sharedPrinterCount = payload.printers.filter((printer) => (
    printer && typeof printer === "object" && "source" in printer && printer.source === "local" && "shared" in printer && printer.shared === true
  )).length;
  updateTrayMenu();

  if (sharedPrinterCount > 0 && powerBlockerId === null) {
    powerBlockerId = powerSaveBlocker.start("prevent-app-suspension");
    logger.info("background_hosting_started", { powerBlockerId, sharedPrinterCount, displayMaySleep: true });
  } else if (sharedPrinterCount === 0 && powerBlockerId !== null) {
    const stopped = powerSaveBlocker.stop(powerBlockerId);
    logger.info("background_hosting_stopped", { powerBlockerId, stopped });
    powerBlockerId = null;
  }
}

function scheduleNetworkRecovery(source: "resume" | "unlock"): void {
  if (networkRecoveryTimer) clearTimeout(networkRecoveryTimer);
  networkRecoveryTimer = setTimeout(async () => {
    networkRecoveryTimer = null;
    try {
      await agent.start();
      const checked = await agent.request({ path: "/v1/network/check", method: "POST" });
      updateBackgroundHosting(checked);
      await agent.request({ path: "/v1/network/discover", method: "POST" });
      logger.info("network_recovery_completed", { source });
    } catch (error) {
      logger.warn("network_recovery_failed", { source, error: errorMessage(error) });
    }
  }, 1_500);
  networkRecoveryTimer.unref();
}

function installPowerLifecycleHandlers(): void {
  powerMonitor.on("suspend", () => logger.warn("system_suspending", { sharedPrinterCount }));
  powerMonitor.on("resume", () => {
    logger.info("system_resumed", { sharedPrinterCount });
    scheduleNetworkRecovery("resume");
  });
  powerMonitor.on("lock-screen", () => logger.info("screen_locked", { sharedPrinterCount }));
  powerMonitor.on("unlock-screen", () => {
    logger.info("screen_unlocked", { sharedPrinterCount });
    scheduleNetworkRecovery("unlock");
  });
}

async function createWindow(showWhenReady = !startHidden, recoveryAttempts = 0): Promise<void> {
  if (mainWindow && !mainWindow.isDestroyed()) {
    showMainWindow();
    return;
  }
  await agent.start();
  const createdWindow = new BrowserWindow({
    width: 1360,
    height: 860,
    minWidth: 1024,
    minHeight: 680,
    show: false,
    backgroundColor: "#0f1115",
    title: "RelayPrint",
    webPreferences: {
      preload: join(__dirname, "preload.js"),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
    },
  });
  mainWindow = createdWindow;
  mainWindowReady = { browser: false, renderer: false, reloaded: false, recoveryAttempts, showWhenReady };

  createdWindow.webContents.setWindowOpenHandler(() => ({ action: "deny" }));
  createdWindow.webContents.on("will-navigate", (event, url) => {
    if (!isTrustedSender(url)) {
      logger.warn("navigation_rejected", { url });
      event.preventDefault();
    }
  });
  createdWindow.webContents.on("render-process-gone", (_event, details) => {
    logger.error("renderer_process_gone", { reason: details.reason, exitCode: details.exitCode });
    if (mainWindow === createdWindow) scheduleRendererRecovery("process-gone");
  });
  createdWindow.webContents.on("did-fail-load", (_event, errorCode, errorDescription, validatedURL, isMainFrame) => {
    logger.error("renderer_load_failed", { errorCode, errorDescription, validatedURL, isMainFrame });
    if (mainWindow === createdWindow && isMainFrame && errorCode !== -3) scheduleRendererRecovery("load-failed");
  });
  createdWindow.webContents.on("did-finish-load", () => {
    logger.info("renderer_load_finished");
    if (mainWindow === createdWindow && mainWindowReady) mainWindowReady.browser = true;
    if (mainWindow === createdWindow) revealMainWindow();
  });
  createdWindow.webContents.on("console-message", (details) => {
    if (details.level === "warning" || details.level === "error") {
      logger.warn("renderer_console", {
        level: details.level,
        message: details.message.slice(0, 500),
        lineNumber: details.lineNumber,
      });
    }
  });
  createdWindow.on("unresponsive", () => {
    logger.warn("window_unresponsive");
    if (unresponsiveTimer) clearTimeout(unresponsiveTimer);
    unresponsiveTimer = setTimeout(() => {
      if (mainWindow === createdWindow) scheduleRendererRecovery("unresponsive");
    }, 5_000);
    unresponsiveTimer.unref();
  });
  createdWindow.on("responsive", () => {
    if (unresponsiveTimer) clearTimeout(unresponsiveTimer);
    unresponsiveTimer = null;
    logger.info("window_responsive");
  });
  createdWindow.on("close", (event) => {
    if (process.platform !== "win32" || isQuitting || !tray) return;
    event.preventDefault();
    createdWindow.hide();
    logger.info("window_hidden_to_tray", { sharedPrinterCount });
    if (tray && !trayHintShown) {
      trayHintShown = true;
      tray.displayBalloon({
        title: "RelayPrint is still running",
        content: "Printer sharing stays available from the system tray.",
        iconType: "info",
      });
    }
  });
  createdWindow.on("closed", () => {
    if (mainWindow === createdWindow) {
      mainWindow = null;
      clearMainWindowReadyTimers();
      mainWindowReady = null;
    }
  });
  createdWindow.once("ready-to-show", () => {
    if (mainWindow === createdWindow && mainWindowReady) {
      mainWindowReady.browser = true;
      revealMainWindow();
    }
  });
  armRendererReadyTimeout();

  const devUrl = process.env.VITE_DEV_SERVER_URL;
  if (devUrl) {
    await createdWindow.loadURL(devUrl);
  } else {
    await createdWindow.loadFile(join(__dirname, "../renderer/index.html"));
  }
}

function clearMainWindowReadyTimers(): void {
  if (!mainWindowReady) return;
  if (mainWindowReady.timer) clearTimeout(mainWindowReady.timer);
  if (mainWindowReady.stableTimer) clearTimeout(mainWindowReady.stableTimer);
  mainWindowReady.timer = undefined;
  mainWindowReady.stableTimer = undefined;
}

function scheduleRendererRecovery(source: "process-gone" | "load-failed" | "ready-timeout" | "unresponsive"): void {
  if (isQuitting || rendererRecoveryTimer || !mainWindow || mainWindow.isDestroyed() || !mainWindowReady) return;
  const targetWindow = mainWindow;
  const showWhenReady = targetWindow.isVisible() || mainWindowReady.showWhenReady;
  const attempt = mainWindowReady.recoveryAttempts + 1;
  clearMainWindowReadyTimers();
  if (unresponsiveTimer) clearTimeout(unresponsiveTimer);
  unresponsiveTimer = null;

  if (attempt <= 2) {
    mainWindowReady = {
      browser: false,
      renderer: false,
      reloaded: true,
      recoveryAttempts: attempt,
      showWhenReady,
    };
    const delayMs = attempt * 500;
    logger.warn("renderer_recovery_scheduled", { source, attempt, action: "reload", delayMs });
    rendererRecoveryTimer = setTimeout(() => {
      rendererRecoveryTimer = null;
      if (mainWindow !== targetWindow || targetWindow.isDestroyed()) return;
      targetWindow.webContents.reload();
      armRendererReadyTimeout();
    }, delayMs);
    rendererRecoveryTimer.unref();
    return;
  }

  if (attempt > 3) {
    if (rendererRecoveryExhausted) return;
    rendererRecoveryExhausted = true;
    logger.error("renderer_recovery_exhausted", { source, attempt });
    void dialog.showMessageBox({
      type: "error",
      title: "RelayPrint could not open",
      message: "RelayPrint could not restore its window.",
      detail: "Restart the app to restore the printer sharing controls. Background sharing has been kept running.",
      buttons: ["Restart RelayPrint", "Keep running"],
      defaultId: 0,
      cancelId: 1,
    }).then(({ response }) => {
      if (response !== 0 || isQuitting) return;
      app.relaunch();
      app.quit();
    });
    return;
  }

  logger.error("renderer_recovery_scheduled", { source, attempt, action: "recreate_window" });
  mainWindow = null;
  mainWindowReady = null;
  targetWindow.destroy();
  rendererRecoveryTimer = setTimeout(() => {
    rendererRecoveryTimer = null;
    void createWindow(showWhenReady, attempt).catch((error) => {
      logger.error("renderer_window_recreate_failed", { error: errorMessage(error) });
    });
  }, 750);
  rendererRecoveryTimer.unref();
}

function revealMainWindow(): void {
  if (!mainWindow || !mainWindowReady || !mainWindowReady.browser || !mainWindowReady.renderer) return;
  if (mainWindowReady.timer) clearTimeout(mainWindowReady.timer);
  mainWindowReady.timer = undefined;
  if (!mainWindowReady.showWhenReady) {
    if (!hiddenLaunchLogged) {
      hiddenLaunchLogged = true;
      logger.info("window_started_hidden", { source: "login_item" });
    }
    return;
  }
  logger.info("window_ready");
  mainWindow.show();
}

function armRendererReadyTimeout(): void {
  if (!mainWindow || !mainWindowReady) return;
  if (mainWindowReady.timer) clearTimeout(mainWindowReady.timer);
  mainWindowReady.timer = setTimeout(() => {
    if (!mainWindow || !mainWindowReady || mainWindowReady.renderer) return;
    if (!mainWindowReady.reloaded) {
      mainWindowReady.reloaded = true;
      logger.warn("renderer_ready_timeout", { action: "reload" });
      mainWindow.webContents.reload();
      armRendererReadyTimeout();
      return;
    }
    logger.error("renderer_ready_timeout", { action: "recover" });
    scheduleRendererRecovery("ready-timeout");
  }, 10_000);
  mainWindowReady.timer.unref();
}

ipcMain.on("app:renderer-ready", (event) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url) || event.sender !== mainWindow?.webContents) {
    logger.warn("ipc_rejected", { channel: "app:renderer-ready" });
    return;
  }
  if (!mainWindowReady?.renderer) logger.info("renderer_ready");
  if (mainWindowReady) {
    mainWindowReady.renderer = true;
    if (mainWindowReady.stableTimer) clearTimeout(mainWindowReady.stableTimer);
    const readyState = mainWindowReady;
    readyState.stableTimer = setTimeout(() => {
      if (mainWindowReady === readyState) {
        readyState.recoveryAttempts = 0;
        rendererRecoveryExhausted = false;
      }
      readyState.stableTimer = undefined;
    }, 30_000);
    readyState.stableTimer.unref();
  }
  revealMainWindow();
});

ipcMain.on("app:renderer-error", (event, report: unknown) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url) || event.sender !== mainWindow?.webContents) {
    logger.warn("ipc_rejected", { channel: "app:renderer-error" });
    return;
  }
  if (!report || typeof report !== "object") return;
  const fields = report as Record<string, unknown>;
  logger.error("renderer_error", {
    message: typeof fields.message === "string" ? fields.message.slice(0, 1_000) : "Unknown renderer error",
    stack: typeof fields.stack === "string" ? fields.stack.slice(0, 2_000) : undefined,
    componentStack: typeof fields.componentStack === "string" ? fields.componentStack.slice(0, 2_000) : undefined,
  });
});

ipcMain.handle("agent:request", async (event, request: AgentRequest) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "agent:request" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  const response = await agent.request(request);
  updateBackgroundHosting(response);
  return response;
});

ipcMain.handle("app:open-logs", async (event) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:open-logs" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  logger.info("log_folder_open_requested");
  const error = await shell.openPath(logDir);
  if (error) {
    logger.error("log_folder_open_failed", { error });
    throw new Error(error);
  }
  return true;
});

ipcMain.handle("app:get-build-info", (event) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:get-build-info" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  return { version: app.getVersion(), platform: process.platform, arch: process.arch, packaged: app.isPackaged };
});

ipcMain.handle("app:copy-version-info", (event, value: unknown) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:copy-version-info" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  if (!value || typeof value !== "object") throw new Error("Invalid version information");
  const agent = value as Record<string, unknown>;
  const fields = ["version", "commit", "os", "arch"] as const;
  for (const field of fields) {
    if (typeof agent[field] !== "string" || agent[field].length < 1 || agent[field].length > 100 || /[\r\n]/.test(agent[field])) {
      throw new Error("Invalid version information");
    }
  }
  if (!Number.isInteger(agent.protocolVersion) || Number(agent.protocolVersion) < 1 || Number(agent.protocolVersion) > 1_000) {
    throw new Error("Invalid version information");
  }
  const summary = [
    `RelayPrint ${app.getVersion()}`,
    `Agent ${agent.version}`,
    `LAN protocol ${agent.protocolVersion}`,
    `Build ${agent.commit}`,
    `${process.platform} ${process.arch}`,
  ].join("\n");
  clipboard.writeText(summary);
  logger.info("version_information_copied");
  return true;
});

ipcMain.handle("app:get-startup-settings", (event) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:get-startup-settings" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  return currentStartupSettings();
});

ipcMain.handle("app:set-startup-settings", (event, enabled: unknown) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:set-startup-settings" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  if (typeof enabled !== "boolean") throw new Error("Invalid startup preference");
  if (!startupIsSupported()) throw new Error("Start at sign-in is available only in an installed Windows or macOS app");
  desktopPreferences = { ...desktopPreferences, startAtLogin: enabled };
  writeDesktopPreferences(desktopPreferencesPath, desktopPreferences);
  return applyAndVerifyStartupPreference(enabled, "user").then((settings) => {
    logger.info("startup_preference_changed", settings);
    return settings;
  });
});

ipcMain.handle("app:repair-startup-settings", async (event) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:repair-startup-settings" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  if (!startupIsSupported()) throw new Error("Start at sign-in is available only in an installed Windows or macOS app");
  if (!desktopPreferences.startAtLogin) throw new Error("Enable Start when I sign in before repairing it");
  return applyAndVerifyStartupPreference(true, "repair");
});

ipcMain.handle("app:set-zoom-factor", (event, factor: unknown) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:set-zoom-factor" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  if (typeof factor !== "number" || !Number.isFinite(factor) || factor < 1 || factor > 1.3) {
    throw new Error("Invalid interface scale");
  }
  event.sender.setZoomFactor(factor);
  logger.info("interface_scale_changed", { factor });
  return factor;
});

ipcMain.handle("app:reset-local-network-permission", async (event) => {
  if (!event.senderFrame || !isTrustedSender(event.senderFrame.url)) {
    logger.warn("ipc_rejected", { channel: "app:reset-local-network-permission" });
    throw new Error("Rejected IPC from untrusted sender");
  }
  if (process.platform !== "darwin" || !app.isPackaged) {
    throw new Error("Local Network permission reset is available only in the packaged macOS app");
  }
  if (!mainWindow) {
    throw new Error("RelayPrint window is unavailable");
  }

  const confirmation = await dialog.showMessageBox(mainWindow, {
    type: "warning",
    title: "Reset Local Network access?",
    message: "RelayPrint will restart and macOS should ask for Local Network access again.",
    detail: "This resets only RelayPrint's Local Network decision. It does not change Wi-Fi settings or permissions for other apps.",
    buttons: ["Reset and restart", "Cancel"],
    defaultId: 1,
    cancelId: 1,
    noLink: true,
  });
  if (confirmation.response !== 0) {
    logger.info("local_network_permission_reset_cancelled");
    return false;
  }

  logger.info("local_network_permission_reset_requested", { bundleId: relayPrintBundleId });
  try {
    await execFileAsync("/usr/bin/tccutil", ["reset", "LocalNetwork", relayPrintBundleId], { timeout: 5_000 });
  } catch (error) {
    logger.error("local_network_permission_reset_failed", { error: errorMessage(error) });
    throw new Error(`macOS could not reset RelayPrint Local Network access: ${errorMessage(error)}`);
  }

  logger.info("local_network_permission_reset_completed", { bundleId: relayPrintBundleId });
  const restartTimer = setTimeout(() => {
    app.relaunch();
    app.quit();
  }, 250);
  restartTimer.unref();
  return true;
});

const singleInstanceLock = app.requestSingleInstanceLock();
if (!singleInstanceLock) app.quit();

app.on("second-instance", () => {
  logger.info("second_instance_open_requested");
  showMainWindow();
});

if (singleInstanceLock) app.whenReady().then(async () => {
  logger.info("app_ready");
  await initializeStartupPreference();
  createTray();
  installPowerLifecycleHandlers();
  try {
    await printBridge.start();
  } catch (error) {
    logger.error("print_bridge_start_failed", { error: errorMessage(error) });
  }
  await createWindow();
  app.on("activate", showMainWindow);
}).catch((error) => {
  logger.error("app_start_failed", { error: errorMessage(error) });
  console.error(error);
  app.quit();
});

app.on("window-all-closed", () => {
  if (process.platform === "linux" || (process.platform === "win32" && !tray)) app.quit();
});

app.on("before-quit", () => {
  isQuitting = true;
  logger.info("app_shutdown");
  if (networkRecoveryTimer) clearTimeout(networkRecoveryTimer);
  if (rendererRecoveryTimer) clearTimeout(rendererRecoveryTimer);
  if (unresponsiveTimer) clearTimeout(unresponsiveTimer);
  clearMainWindowReadyTimers();
  if (powerBlockerId !== null) {
    const stopped = powerSaveBlocker.stop(powerBlockerId);
    logger.info("background_hosting_stopped", { powerBlockerId, stopped, reason: "app_quit" });
    powerBlockerId = null;
  }
  printBridge.stop();
  agent.stop();
});

app.on("will-quit", () => {
  tray?.destroy();
  tray = null;
});

app.on("child-process-gone", (_event, details) => {
  logger.error("child_process_gone", {
    type: details.type,
    reason: details.reason,
    exitCode: details.exitCode,
    serviceName: details.serviceName,
  });
});

app.on("gpu-info-update", () => logger.info("gpu_info_updated"));

process.on("uncaughtException", (error) => {
  logger.error("uncaught_exception", { error: error.message, stack: error.stack });
  console.error(error);
});

process.on("unhandledRejection", (reason) => {
  logger.error("unhandled_rejection", { error: errorMessage(reason) });
  console.error(reason);
});

function errorMessage(value: unknown): string {
  return value instanceof Error ? value.message : String(value);
}
