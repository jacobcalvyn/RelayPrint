import { useEffect, useState } from "react";
import { AlertTriangle, Check, ChevronRight, Copy, FolderOpen, Monitor, Moon, Sun, type LucideIcon } from "lucide-react";
import type { ActionRunner, UIScale } from "../../app/types";
import { uiScaleOptions } from "../../app/types";
import { themeOptions, type ThemePreference } from "../../theme";
import type { AgentState, DesktopBuildInfo, StartupSettings } from "../../types";
import { NetworkReadiness } from "../network/NetworkReadiness";

const themeIcons: Record<ThemePreference, LucideIcon> = { system: Monitor, light: Sun, dark: Moon };

export function SettingsView({ state, desktopBuild, busy, runAction, uiScale, setUIScale, theme, setTheme }: { state: AgentState; desktopBuild: DesktopBuildInfo | null; busy: boolean; runAction: ActionRunner; uiScale: UIScale; setUIScale: (scale: UIScale) => void; theme: ThemePreference; setTheme: (theme: ThemePreference) => void }) {
  const [owner, setOwner] = useState(state.self.ownerName);
  const [openingLogs, setOpeningLogs] = useState(false);
  const [logError, setLogError] = useState("");
  const [startupSettings, setStartupSettings] = useState<StartupSettings>({ enabled: true, active: false, supported: false, status: "unavailable" });
  const [startupSaving, setStartupSaving] = useState(false);
  const [startupError, setStartupError] = useState("");
  const [versionCopied, setVersionCopied] = useState(false);
  const [technicalDetailsOpen, setTechnicalDetailsOpen] = useState(false);
  useEffect(() => setOwner(state.self.ownerName), [state.self.ownerName]);
  useEffect(() => {
    let mounted = true;
    if (!window.relayPrint) return;
    window.relayPrint.getStartupSettings()
      .then((settings) => { if (mounted) setStartupSettings(settings); })
      .catch((error: unknown) => { if (mounted) setStartupError(error instanceof Error ? error.message : "Could not read startup settings"); });
    return () => { mounted = false; };
  }, []);

  const updateStartupSettings = async (enabled: boolean) => {
    setStartupSaving(true);
    try {
      if (!window.relayPrint) throw new Error("Start at sign-in is available in the installed desktop app");
      setStartupSettings(await window.relayPrint.setStartupSettings(enabled));
      setStartupError("");
    } catch (error) {
      setStartupError(error instanceof Error ? error.message : "Could not change startup settings");
    } finally {
      setStartupSaving(false);
    }
  };
  const repairStartupSettings = async () => {
    setStartupSaving(true);
    try {
      if (!window.relayPrint) throw new Error("Start at sign-in is available in the installed desktop app");
      setStartupSettings(await window.relayPrint.repairStartupSettings());
      setStartupError("");
    } catch (error) {
      setStartupError(error instanceof Error ? error.message : "Could not repair start at sign-in");
    } finally {
      setStartupSaving(false);
    }
  };
  const copyVersionInfo = async () => {
    if (!window.relayPrint) return;
    await window.relayPrint.copyVersionInfo(state.build);
    setVersionCopied(true);
    window.setTimeout(() => setVersionCopied(false), 2_000);
  };
  const openLogs = async () => {
    setOpeningLogs(true);
    try {
      if (!window.relayPrint) throw new Error("Log folder is available in the desktop app");
      await window.relayPrint.openLogs();
      setLogError("");
    } catch (error) {
      setLogError(error instanceof Error ? error.message : "Could not open the log folder");
    } finally {
      setOpeningLogs(false);
    }
  };
  const productVersion = desktopBuild?.version ?? state.build.version;
  const versionMismatch = Boolean(desktopBuild && state.build.version && desktopBuild.version !== state.build.version);

  return <div className="content-column settings-column">
    <section className="settings-section"><div className="settings-copy"><h2>This computer</h2><p>How this computer appears to other RelayPrint users.</p></div><div className="settings-form"><label><span>Owner name</span><input value={owner} maxLength={80} onChange={(event) => setOwner(event.target.value)} /></label><label><span>Computer name</span><input value={state.self.hostname} disabled /></label><button className="primary-button align-start" disabled={busy || owner.trim() === state.self.ownerName || !owner.trim()} onClick={() => void runAction({ path: "/v1/settings/owner", method: "POST", body: { ownerName: owner } }, "Owner name updated")}>Save changes</button></div></section>
    <section className="settings-section"><div className="settings-copy"><h2>Appearance</h2><p>Theme and interface size.</p></div><div className="display-settings"><div><span className="setting-group-label">Theme</span><div className="preference-control theme-control" role="radiogroup" aria-label="Application theme">{themeOptions.map((option) => { const Icon = themeIcons[option.value]; return <button key={option.value} className={theme === option.value ? "active" : ""} role="radio" aria-checked={theme === option.value} onClick={() => setTheme(option.value)}><Icon size={17} strokeWidth={1.8} /><span><strong>{option.label}</strong><small>{option.description}</small></span></button>; })}</div></div><div><span className="setting-group-label">Interface scale</span><div className="scale-control" role="group" aria-label="Interface scale">{uiScaleOptions.map((option) => <button key={option.value} className={uiScale === option.value ? "active" : ""} aria-pressed={uiScale === option.value} onClick={() => setUIScale(option.value)}><strong>{option.label}</strong><small>{Math.round(option.value * 100)}%</small></button>)}</div></div></div></section>
    <section className="settings-section"><div className="settings-copy"><h2>Device identity</h2><p>Technical identity used to keep trusted computers paired when IP addresses change.</p></div><div className="identity-details"><div><small>Device ID</small><strong>{state.self.id}</strong></div><div><small>Device fingerprint</small><strong>{state.self.fingerprint}</strong></div></div></section>
    <section className="settings-section"><div className="settings-copy"><h2>About RelayPrint</h2><p>Version and diagnostic details for this installation.</p></div><div className="version-panel"><div className="product-version-summary"><small>Version</small><strong>{productVersion}</strong></div>{versionMismatch ? <div className="version-mismatch" role="alert"><AlertTriangle size={17} /><span><strong>Update incomplete</strong><small>RelayPrint is {desktopBuild?.version}; its background service is {state.build.version}. Quit RelayPrint and reinstall the same build.</small></span></div> : null}<button className="technical-details-toggle" aria-expanded={technicalDetailsOpen} onClick={() => setTechnicalDetailsOpen((current) => !current)}><ChevronRight className={technicalDetailsOpen ? "expanded" : ""} size={16} />Technical details</button>{technicalDetailsOpen ? <dl className="technical-version-details"><div><dt>Background service</dt><dd>{state.build.version}</dd></div><div><dt>LAN protocol</dt><dd>{state.build.protocolVersion || "Unknown"}</dd></div><div><dt>Build</dt><dd>{state.build.commit}</dd></div><div><dt>Platform</dt><dd>{desktopBuild ? `${desktopBuild.platform} ${desktopBuild.arch}` : `${state.build.os} ${state.build.arch}`}</dd></div></dl> : null}<button className="secondary-button align-start-reset" disabled={!window.relayPrint} onClick={() => void copyVersionInfo()}>{versionCopied ? <Check size={14} /> : <Copy size={14} />}{versionCopied ? "Copied" : "Copy version information"}</button></div></section>
    <section className="settings-section"><div className="settings-copy"><h2>Background service</h2><p>Closing the window keeps RelayPrint running in the Windows system tray or macOS Dock. Quit the app explicitly to stop sharing.</p></div><div className="background-settings"><label className="startup-control"><span><strong>Start when I sign in</strong><small>Starts quietly in the background so shared printers stay available.</small></span><input type="checkbox" checked={startupSettings.enabled} disabled={startupSaving || !startupSettings.supported} onChange={(event) => void updateStartupSettings(event.target.checked)} /><i /></label><small className={`startup-status ${startupSettings.status}`}>{startupSettings.status === "active" ? "Enabled for the next sign-in." : startupSettings.status === "requires_approval" ? "Allow RelayPrint under macOS Login Items to finish enabling it." : startupSettings.status === "inactive" ? "Configured, but the operating system has not enabled it yet." : startupSettings.status === "disabled" ? "RelayPrint will not start automatically." : "Available after RelayPrint is installed."}</small>{startupSettings.status === "inactive" ? <button className="secondary-button align-start-reset" disabled={startupSaving} onClick={() => void repairStartupSettings()}>Repair startup</button> : null}{startupError ? <span className="diagnostics-error">{startupError}</span> : null}</div></section>
    <section className="settings-section"><div className="settings-copy"><h2>Local network access</h2><p>When a local printer is shared, RelayPrint keeps this computer available while the display may turn off. Forced sleep and closing a laptop lid still pause network printing until resume.</p></div><NetworkReadiness network={state.network} busy={busy} runAction={runAction} compact /></section>
    <section className="settings-section"><div className="settings-copy"><h2>Diagnostics</h2><p>Persistent logs help diagnose printer, pairing, and network failures on another computer.</p></div><div className="diagnostics-panel"><div className="log-files"><strong>desktop.log · agent.log</strong><small>Rotated automatically. Tokens, pairing codes, and document contents are not logged.</small></div><button className="secondary-button" disabled={openingLogs || !window.relayPrint} onClick={() => void openLogs()}><FolderOpen size={14} />{openingLogs ? "Opening…" : "Open logs folder"}</button>{logError && <span className="diagnostics-error">{logError}</span>}</div></section>
  </div>;
}
