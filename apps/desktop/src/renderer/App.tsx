import { useEffect, useState } from "react";
import { AnimatePresence, motion } from "framer-motion";
import { AlertTriangle, Check, Copy, ExternalLink, ListOrdered, Monitor, Printer as PrinterIcon, RefreshCw, RotateCcw, Settings, Users, WifiOff, X, type LucideIcon } from "lucide-react";
import { uiScaleOptions, type UIScale, type ViewID } from "./app/types";
import { useAgentState } from "./app/useAgentState";
import { LoadingState } from "./components/Entity";
import { DevicesView } from "./features/access/DevicesView";
import { ComputersView } from "./features/computers/ComputersView";
import { PrintersView } from "./features/printers/PrintersView";
import { QueueView } from "./features/queue/QueueView";
import { SettingsView } from "./features/settings/SettingsView";
import { applyResolvedTheme, readThemePreference, themeStorageKey } from "./theme";
import type { DesktopBuildInfo } from "./types";
import type { QueueFilter } from "./view-model";

const navItems: Array<{ id: ViewID; label: string; icon: LucideIcon }> = [
  { id: "printers", label: "Printers", icon: PrinterIcon },
  { id: "computers", label: "Computers", icon: Monitor },
  { id: "queue", label: "Print queue", icon: ListOrdered },
  { id: "devices", label: "Printer access", icon: Users },
  { id: "settings", label: "Settings", icon: Settings },
];

function App() {
  const [view, setView] = useState<ViewID>("printers");
  const [uiScale, setUIScale] = useState<UIScale>(readUIScale);
  const [theme, setTheme] = useState(readThemePreference);
  const [queueFilter, setQueueFilter] = useState<QueueFilter>("active");
  const [desktopBuild, setDesktopBuild] = useState<DesktopBuildInfo | null>(null);
  const { state, loading, busy, error, toast, failedJob, cancellingJobId, runAction, cancelJob, refresh, dismissError, dismissFailedJob, reportError } = useAgentState();

  useEffect(() => {
    window.relayPrint?.rendererReady();
    let mounted = true;
    window.relayPrint?.getBuildInfo()
      .then((info) => { if (mounted) setDesktopBuild(info); })
      .catch(() => {});
    return () => { mounted = false; };
  }, []);

  useEffect(() => {
    try { window.localStorage.setItem("relayprint-ui-scale", String(uiScale)); } catch { /* Keep the validated in-memory preference. */ }
    const rootStyle = document.documentElement.style;
    const scalePixels = (value: number) => `${Math.round(value * uiScale * 100) / 100}px`;
    rootStyle.removeProperty("zoom");
    if (window.relayPrint) {
      for (const property of ["--font-caption", "--font-small", "--font-body", "--font-label", "--font-section", "--font-display", "--font-page", "--font-detail", "--control-height"]) rootStyle.removeProperty(property);
      window.relayPrint.setZoomFactor(uiScale).catch((zoomError: unknown) => {
        reportError(zoomError instanceof Error ? zoomError.message : "Could not apply interface scale");
      });
    } else {
      rootStyle.setProperty("--font-caption", scalePixels(12));
      rootStyle.setProperty("--font-small", scalePixels(13));
      rootStyle.setProperty("--font-body", scalePixels(14));
      rootStyle.setProperty("--font-label", scalePixels(14));
      rootStyle.setProperty("--font-section", scalePixels(17));
      rootStyle.setProperty("--font-display", scalePixels(19));
      rootStyle.setProperty("--font-page", scalePixels(26));
      rootStyle.setProperty("--font-detail", scalePixels(28));
      rootStyle.setProperty("--control-height", scalePixels(40));
    }
  }, [reportError, uiScale]);

  useEffect(() => {
    try { window.localStorage.setItem(themeStorageKey, theme); } catch { /* Keep the validated in-memory preference. */ }
    const query = window.matchMedia("(prefers-color-scheme: dark)");
    const apply = () => applyResolvedTheme(document.documentElement, theme, query.matches);
    apply();
    if (theme !== "system") return;
    query.addEventListener("change", apply);
    return () => query.removeEventListener("change", apply);
  }, [theme]);

  const activeJobs = state.jobs.filter((job) => ["held", "queued", "printing", "stopped", "cancelling"].includes(job.status)).length;
  const sharedPrinters = state.printers.filter((printer) => printer.source === "local" && printer.shared).length;
  const productVersion = desktopBuild?.version ?? state.build.version;

  return <div className="app-shell">
    <aside className="sidebar">
      <div className="brand-lockup"><div className="brand-mark" aria-hidden="true"><span /><span /></div><div><strong>RelayPrint</strong><small>Shared printing</small></div></div>
      <nav aria-label="Primary">{navItems.map((item) => {
        const Icon = item.icon;
        const count = item.id === "queue" ? activeJobs : undefined;
        return <button key={item.id} className={view === item.id ? "nav-item active" : "nav-item"} onClick={() => setView(item.id)} aria-current={view === item.id ? "page" : undefined}><Icon size={17} strokeWidth={1.8} /><span>{item.label}</span>{count !== undefined && count > 0 ? <em>{count}</em> : null}</button>;
      })}</nav>
      <div className="sidebar-spacer" />
      <div className="host-status"><strong>{state.self.hostname || "Starting…"}</strong><small>{sharedPrinters ? `${sharedPrinters} printer${sharedPrinters === 1 ? "" : "s"} shared` : "No printers shared"}</small></div>
      <PairingCode pin={state.self.pairingPin} onRotate={() => runAction({ path: "/v1/pairing/rotate", method: "POST" }, "Pairing code rotated")} />
      <button className="sidebar-version" onClick={() => setView("settings")} title="Open About RelayPrint">RelayPrint v{productVersion}</button>
    </aside>
    <main className="workspace">
      <WorkspaceHeader view={view} busy={busy} onRefresh={() => runAction({ path: "/v1/printers/refresh", method: "POST" }, "Printers refreshed")} onOpenPrinterSettings={() => runAction({ path: "/v1/system/printers/open-settings", method: "POST" }, "Printer settings opened")} />
      {error ? <div className="error-banner" role="alert"><WifiOff size={16} /><span>{error}</span><button onClick={() => { dismissError(); void refresh(); }} aria-label="Retry"><RotateCcw size={15} /></button></div> : null}
      {failedJob ? <div className="job-alert-banner" role="alert"><AlertTriangle size={17} /><span><strong>Print failed</strong><small>{failedJob.documentName} could not be printed on {failedJob.printerName}.</small></span><button className="text-button" onClick={() => { setQueueFilter("all"); setView("queue"); dismissFailedJob(); }}>View history</button><button className="icon-button" onClick={dismissFailedJob} aria-label="Dismiss print failure"><X size={15} /></button></div> : null}
      <AnimatePresence mode="wait"><motion.section key={view} className="view-stage" aria-label={navItems.find((item) => item.id === view)?.label} initial={{ opacity: 0, y: 7 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: 0.17, ease: "easeOut" }}>
        {loading ? <LoadingState /> : null}
        {!loading && view === "printers" ? <PrintersView state={state} busy={busy} runAction={runAction} /> : null}
        {!loading && view === "computers" ? <ComputersView state={state} busy={busy} runAction={runAction} /> : null}
        {!loading && view === "queue" ? <QueueView jobs={state.jobs} printers={state.printers} selfId={state.self.id} busy={busy} cancellingJobId={cancellingJobId} filter={queueFilter} setFilter={setQueueFilter} cancelJob={cancelJob} /> : null}
        {!loading && view === "devices" ? <DevicesView devices={state.devices} busy={busy} runAction={runAction} /> : null}
        {!loading && view === "settings" ? <SettingsView state={state} desktopBuild={desktopBuild} busy={busy} runAction={runAction} uiScale={uiScale} setUIScale={setUIScale} theme={theme} setTheme={setTheme} /> : null}
      </motion.section></AnimatePresence>
    </main>
    <AnimatePresence>{toast ? <motion.div className="toast" role="status" aria-live="polite" initial={{ opacity: 0, y: 12 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: 8 }}><Check size={16} /> {toast}</motion.div> : null}</AnimatePresence>
  </div>;
}

function WorkspaceHeader({ view, busy, onRefresh, onOpenPrinterSettings }: { view: ViewID; busy: boolean; onRefresh: () => void; onOpenPrinterSettings: () => void }) {
  const content: Record<ViewID, [string, string]> = {
    printers: ["Printers", "Share a printer here, or install one from another computer."],
    computers: ["Computers", "Find another computer and connect with its six-digit code."],
    queue: ["Print queue", "See what is printing now and what finished recently."],
    devices: ["Printer access", "Allow or block computers that can use printers shared here."],
    settings: ["Settings", "Preferences and troubleshooting."],
  };
  return <header className="workspace-header"><div><h1>{content[view][0]}</h1><p>{content[view][1]}</p></div>{view === "printers" ? <div className="header-actions"><button className="secondary-button" onClick={onOpenPrinterSettings} disabled={busy}><ExternalLink size={14} /> Printer settings</button><button className="secondary-button" onClick={onRefresh} disabled={busy}><RefreshCw className={busy ? "spin" : ""} size={15} /> Refresh</button></div> : null}</header>;
}

function PairingCode({ pin, onRotate }: { pin: string; onRotate: () => void }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    await navigator.clipboard.writeText(pin);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1_200);
  };
  return <div className="pairing-block"><div className="pairing-label"><span>Pairing code</span><button onClick={onRotate} aria-label="Rotate pairing code"><RefreshCw size={13} /></button></div><button className="pairing-code" onClick={copy} title="Copy pairing code" aria-label="Copy pairing code"><span>{pin.slice(0, 3)}</span><i /><span>{pin.slice(3)}</span>{copied ? <Check size={14} /> : <Copy size={14} />}</button></div>;
}

function readUIScale(): UIScale {
  try {
    const value = Number(window.localStorage.getItem("relayprint-ui-scale"));
    return uiScaleOptions.some((option) => option.value === value) ? value as UIScale : 1;
  } catch {
    return 1;
  }
}

export default App;
