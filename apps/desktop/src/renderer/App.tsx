import { useCallback, useEffect, useMemo, useState } from "react";
import { AnimatePresence, motion } from "framer-motion";
import {
  Ban,
  Check,
  ChevronRight,
  Clipboard,
  Copy,
  Download,
  ExternalLink,
  FolderOpen,
  ListOrdered,
  LoaderCircle,
  Monitor,
  Network,
  Plus,
  Printer as PrinterIcon,
  RefreshCw,
  RotateCcw,
  Search,
  Settings,
  ShieldCheck,
  Sun,
  Trash2,
  Users,
  Wifi,
  WifiOff,
  X,
  Moon,
  type LucideIcon,
} from "lucide-react";
import { agentRequest } from "./api";
import { formatRelativeTime, initials, statusLabel, userFacingError } from "./format";
import { applyResolvedTheme, readThemePreference, themeOptions, themeStorageKey, type ThemePreference } from "./theme";
import type { AgentRequest, AgentState, Device, Job, NetworkStatus, Printer, StartupSettings } from "./types";
import { filterQueueJobs, isActiveJob, queueEmptyState, shouldShowOtherLocalPrinters, type QueueFilter } from "./view-model";

type ViewID = "printers" | "computers" | "queue" | "devices" | "settings";
type UIScale = 1 | 1.12 | 1.25;

const uiScaleOptions: Array<{ value: UIScale; label: string }> = [
  { value: 1, label: "Standard" },
  { value: 1.12, label: "Large" },
  { value: 1.25, label: "Extra large" },
];

const themeIcons: Record<ThemePreference, LucideIcon> = {
  system: Monitor,
  light: Sun,
  dark: Moon,
};

const navItems: Array<{ id: ViewID; label: string; icon: LucideIcon }> = [
  { id: "printers", label: "Printers", icon: PrinterIcon },
  { id: "computers", label: "Computers", icon: Monitor },
  { id: "queue", label: "Print queue", icon: ListOrdered },
  { id: "devices", label: "Printer access", icon: Users },
  { id: "settings", label: "Settings", icon: Settings },
];

const emptyState: AgentState = {
  self: { id: "", ownerName: "", hostname: "", fingerprint: "", pairingPin: "------" },
  printers: [],
  devices: [],
  jobs: [],
  network: {
    access: "checking",
    hostAccess: "checking",
    clientAccess: "checking",
    permission: "checking",
    discovery: "starting",
    listener: "checking",
    firewall: "unknown",
    networkProfile: "unknown",
    message: "Checking local network access.",
    serviceType: "_relayprint._tcp",
    lanPort: 53843,
    addresses: [],
    lastCheckedAt: "",
    settingsAction: false,
    permissionBasis: "runtime-probe",
  },
};

function App() {
  const [view, setView] = useState<ViewID>("printers");
  const [state, setState] = useState<AgentState>(emptyState);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [toast, setToast] = useState("");
  const [uiScale, setUIScale] = useState<UIScale>(readUIScale);
  const [theme, setTheme] = useState<ThemePreference>(readThemePreference);
  const [cancellingJobId, setCancellingJobId] = useState("");

  useEffect(() => {
    window.relayPrint?.rendererReady();
  }, []);

  const loadState = useCallback(async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const next = await agentRequest({ path: "/v1/state" });
      setState(next);
      setError("");
    } catch (requestError) {
      setError(userFacingError(requestError, "RelayPrint is not responding. Restart the app and try again."));
    } finally {
      if (!silent) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadState();
    const timer = window.setInterval(() => void loadState(true), 4_000);
    return () => window.clearInterval(timer);
  }, [loadState]);

  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(() => setToast(""), 2_400);
    return () => window.clearTimeout(timer);
  }, [toast]);

  useEffect(() => {
    window.localStorage.setItem("relayprint-ui-scale", String(uiScale));
    const rootStyle = document.documentElement.style;
    const scalePixels = (value: number) => `${Math.round(value * uiScale * 100) / 100}px`;
    rootStyle.removeProperty("zoom");
    if (window.relayPrint) {
      for (const property of ["--font-caption", "--font-small", "--font-body", "--font-label", "--font-section", "--font-display", "--font-page", "--font-detail", "--control-height"]) {
        rootStyle.removeProperty(property);
      }
      window.relayPrint.setZoomFactor(uiScale).catch((zoomError) => {
        setError(zoomError instanceof Error ? zoomError.message : "Could not apply interface scale");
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
  }, [uiScale]);

  useEffect(() => {
    window.localStorage.setItem(themeStorageKey, theme);
    const query = window.matchMedia("(prefers-color-scheme: dark)");
    const apply = () => applyResolvedTheme(document.documentElement, theme, query.matches);
    apply();
    if (theme !== "system") return;
    query.addEventListener("change", apply);
    return () => query.removeEventListener("change", apply);
  }, [theme]);

  const runAction = useCallback(async (request: AgentRequest, successMessage: string) => {
    setBusy(true);
    try {
      const next = await agentRequest(request);
      setState(next);
      setToast(successMessage);
      setError("");
    } catch (requestError) {
      setError(userFacingError(requestError, "That action could not be completed. Try again."));
    } finally {
      setBusy(false);
    }
  }, []);

  const cancelJob = useCallback(async (job: Job) => {
    setCancellingJobId(job.id);
    try {
      await agentRequest({ path: `/v1/printers/${job.printerId}/jobs/${job.id}/cancel`, method: "POST" });
      await loadState(true);
      setToast("Print job cancelled");
      setError("");
    } catch (requestError) {
      setError(userFacingError(requestError, "This print job could not be cancelled. Check the printer host and try again."));
      await loadState(true);
    } finally {
      setCancellingJobId("");
    }
  }, [loadState]);

  const activeJobs = state.jobs.filter(isActiveJob).length;
  const sharedPrinters = state.printers.filter((printer) => printer.source === "local" && printer.shared).length;

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <div className="brand-lockup">
          <div className="brand-mark" aria-hidden="true">
            <span />
            <span />
          </div>
          <div>
            <strong>RelayPrint</strong>
            <small>Shared printing</small>
          </div>
        </div>

        <nav aria-label="Primary">
          {navItems.map((item) => {
            const Icon = item.icon;
            const count = item.id === "queue" ? activeJobs : undefined;
            return (
              <button
                key={item.id}
                className={view === item.id ? "nav-item active" : "nav-item"}
                onClick={() => setView(item.id)}
                aria-current={view === item.id ? "page" : undefined}
              >
                <Icon size={17} strokeWidth={1.8} />
                <span>{item.label}</span>
                {count !== undefined && count > 0 ? <em>{count}</em> : null}
              </button>
            );
          })}
        </nav>

        <div className="sidebar-spacer" />
        <div className="host-status">
          <strong>{state.self.hostname || "Starting…"}</strong>
          <small>{sharedPrinters ? `${sharedPrinters} printer${sharedPrinters === 1 ? "" : "s"} shared` : "No printers shared"}</small>
        </div>
        <PairingCode pin={state.self.pairingPin} onRotate={() => runAction({ path: "/v1/pairing/rotate", method: "POST" }, "Pairing code rotated")} />
      </aside>

      <main className="workspace">
        <WorkspaceHeader
          view={view}
          busy={busy}
          onRefresh={() => runAction({ path: "/v1/printers/refresh", method: "POST" }, "Printers refreshed")}
          onOpenPrinterSettings={() => runAction({ path: "/v1/system/printers/open-settings", method: "POST" }, "Printer settings opened")}
        />

        {error ? (
          <div className="error-banner" role="alert">
            <WifiOff size={16} />
            <span>{error}</span>
            <button onClick={() => { setError(""); void loadState(); }} aria-label="Retry"><RotateCcw size={15} /></button>
          </div>
        ) : null}

        <AnimatePresence mode="wait">
          <motion.section
            key={view}
            className="view-stage"
            aria-label={navItems.find((item) => item.id === view)?.label}
            initial={{ opacity: 0, y: 7 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -4 }}
            transition={{ duration: 0.17, ease: "easeOut" }}
          >
            {loading ? <LoadingState /> : null}
            {!loading && view === "printers" ? <PrintersView state={state} busy={busy} runAction={runAction} /> : null}
            {!loading && view === "computers" ? <ComputersView state={state} busy={busy} runAction={runAction} /> : null}
            {!loading && view === "queue" ? <QueueView jobs={state.jobs} printers={state.printers} selfId={state.self.id} busy={busy} cancellingJobId={cancellingJobId} cancelJob={cancelJob} /> : null}
            {!loading && view === "devices" ? <DevicesView devices={state.devices} busy={busy} runAction={runAction} /> : null}
            {!loading && view === "settings" ? <SettingsView state={state} busy={busy} runAction={runAction} uiScale={uiScale} setUIScale={setUIScale} theme={theme} setTheme={setTheme} /> : null}
          </motion.section>
        </AnimatePresence>
      </main>

      <AnimatePresence>
        {toast ? (
          <motion.div className="toast" role="status" aria-live="polite" initial={{ opacity: 0, y: 12 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: 8 }}>
            <Check size={16} /> {toast}
          </motion.div>
        ) : null}
      </AnimatePresence>
    </div>
  );
}

function WorkspaceHeader({ view, busy, onRefresh, onOpenPrinterSettings }: { view: ViewID; busy: boolean; onRefresh: () => void; onOpenPrinterSettings: () => void }) {
  const content: Record<ViewID, [string, string]> = {
    printers: ["Printers", "Share a printer here, or install one from another computer."],
    computers: ["Computers", "Find another computer and connect with its six-digit code."],
    queue: ["Print queue", "See what is printing now and what finished recently."],
    devices: ["Printer access", "Allow or block computers that can use printers shared here."],
    settings: ["Settings", "Preferences and troubleshooting."],
  };
  return (
    <header className="workspace-header">
      <div>
        <h1>{content[view][0]}</h1>
        <p>{content[view][1]}</p>
      </div>
      {view === "printers" ? (
        <div className="header-actions">
          <button className="secondary-button" onClick={onOpenPrinterSettings} disabled={busy}><ExternalLink size={14} /> Printer settings</button>
          <button className="secondary-button" onClick={onRefresh} disabled={busy}><RefreshCw className={busy ? "spin" : ""} size={15} /> Refresh</button>
        </div>
      ) : null}
    </header>
  );
}

function PairingCode({ pin, onRotate }: { pin: string; onRotate: () => void }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    await navigator.clipboard.writeText(pin);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1_200);
  };
  return (
    <div className="pairing-block">
      <div className="pairing-label"><span>Pairing code</span><button onClick={onRotate} aria-label="Rotate pairing code"><RefreshCw size={13} /></button></div>
      <button className="pairing-code" onClick={copy} title="Copy pairing code" aria-label="Copy pairing code">
        <span>{pin.slice(0, 3)}</span><i /><span>{pin.slice(3)}</span>
        {copied ? <Check size={14} /> : <Copy size={14} />}
      </button>
    </div>
  );
}

function PrintersView({ state, busy, runAction }: { state: AgentState; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void> }) {
  const [query, setQuery] = useState("");
  const [otherLocalExpanded, setOtherLocalExpanded] = useState<boolean | null>(null);
  const visible = useMemo(() => state.printers.filter((printer) => `${printer.displayName} ${printer.hostName} ${printer.ownerName}`.toLowerCase().includes(query.toLowerCase())), [query, state.printers]);
  const onlineHosts = useMemo(() => new Set(state.devices.filter((device) => device.status === "online").map((device) => device.id)), [state.devices]);
  const [selectedID, setSelectedID] = useState("");
  const localPrinters = visible.filter((printer) => printer.source === "local");
  const sharedLocalPrinters = localPrinters.filter((printer) => printer.shared);
  const otherLocalPrinters = localPrinters.filter((printer) => !printer.shared);
  const remotePrinters = visible.filter((printer) => printer.source === "remote");
  const sharedLocalPrinterCount = state.printers.filter((printer) => printer.source === "local" && printer.shared).length;
  const showOtherLocalPrinters = shouldShowOtherLocalPrinters(query, sharedLocalPrinterCount, otherLocalExpanded);
  const showSharedLocalSection = sharedLocalPrinters.length > 0 || (query.trim().length === 0 && localPrinters.length > 0);
  const listedPrinters = [...sharedLocalPrinters, ...(showOtherLocalPrinters ? otherLocalPrinters : []), ...remotePrinters];
  const selected = listedPrinters.find((printer) => printer.id === selectedID) ?? listedPrinters[0];

  const renderPrinter = (printer: Printer, index: number) => (
    <motion.button
      layout
      key={printer.id}
      className={selected?.id === printer.id ? "entity-row selected" : "entity-row"}
      onClick={() => setSelectedID(printer.id)}
      aria-pressed={selected?.id === printer.id}
      initial={{ opacity: 0, x: -5 }}
      animate={{ opacity: 1, x: 0 }}
      transition={{ delay: Math.min(index * 0.035, 0.18) }}
    >
      <div className="printer-glyph"><PrinterIcon size={19} strokeWidth={1.6} /></div>
      <div className="entity-copy">
        <strong>{printer.displayName}</strong>
        {printer.source === "remote" ? <span>{printer.ownerName} · {printer.hostName || "Another computer"}</span> : null}
      </div>
      <div className="entity-state">
        {printer.source === "remote" && printer.systemName ? <span className="tag accent">Installed</span> : null}
        {(printer.source === "local"
          ? printer.shared && printer.status !== "offline"
          : printer.status !== "offline" && onlineHosts.has(printer.hostDeviceId))
          ? <span className="share-availability-dot" role="img" aria-label="Available on the network" title="Available on the network" />
          : null}
      </div>
      <ChevronRight size={15} className="row-chevron" />
    </motion.button>
  );

  if (state.printers.length === 0) {
    return <EmptyState icon={PrinterIcon} title="No printers yet" body="Add a printer to this computer, or connect to another computer that shares one." />;
  }

  return (
    <div className="split-workspace">
      <div className="list-pane">
        <label className="search-field">
          <Search size={15} />
          <input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search printers" aria-label="Search printers" />
          {query ? <button onClick={() => setQuery("")} aria-label="Clear search"><X size={14} /></button> : null}
        </label>
        <div className="entity-list">
          {showSharedLocalSection ? <div className="section-label"><span>Shared from this computer</span><span>{sharedLocalPrinters.length}</span></div> : null}
          {sharedLocalPrinters.map(renderPrinter)}
          {otherLocalPrinters.length ? (
            <button
              className="section-label collapsible-section-label"
              type="button"
              aria-expanded={showOtherLocalPrinters}
              onClick={() => setOtherLocalExpanded(!showOtherLocalPrinters)}
            >
              <span>Other printers on this computer</span>
              <span className="section-label-action">{otherLocalPrinters.length}<ChevronRight size={14} /></span>
            </button>
          ) : null}
          {showOtherLocalPrinters ? otherLocalPrinters.map((printer, index) => renderPrinter(printer, sharedLocalPrinters.length + index)) : null}
          {remotePrinters.length ? <div className="section-label printer-group-label"><span>From other computers</span><span>{remotePrinters.length}</span></div> : null}
          {remotePrinters.map((printer, index) => renderPrinter(printer, sharedLocalPrinters.length + (showOtherLocalPrinters ? otherLocalPrinters.length : 0) + index))}
        </div>
      </div>
      <div className="detail-pane">
        {selected ? <PrinterDetail printer={selected} jobs={state.jobs.filter((job) => job.printerId === selected.id)} busy={busy} runAction={runAction} /> : <EmptyState icon={Search} title="No matches" body="Try another printer name, owner, or host." compact />}
      </div>
    </div>
  );
}

function PrinterDetail({ printer, jobs, busy, runAction }: { printer: Printer; jobs: Job[]; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void> }) {
  const activeJobs = jobs.filter(isActiveJob);
  return (
    <motion.div key={printer.id} className="printer-detail" initial={{ opacity: 0, x: 8 }} animate={{ opacity: 1, x: 0 }} transition={{ duration: 0.18 }}>
      <div className="detail-title-row">
        <div className="large-printer-glyph"><PrinterIcon size={27} strokeWidth={1.45} /></div>
        <div>
          <div className="status-line"><StatusDot status={printer.status} /><span>{statusLabel(printer.status)}</span></div>
          <h2>{printer.displayName}</h2>
          <p>{printer.source === "local" ? "On this computer" : `${printer.ownerName} · ${printer.hostName || "Another computer"}`}</p>
        </div>
      </div>

      <div className="primary-actions">
        {printer.source === "local" ? (
          <label className="share-control">
            <span><strong>Share on this network</strong><small>Only approved devices can print</small></span>
            <input
              type="checkbox"
              aria-label={`Share ${printer.displayName} on this network`}
              checked={printer.shared}
              disabled={busy}
              onChange={(event) => void runAction({ path: `/v1/printers/${printer.id}/share`, method: "POST", body: { shared: event.target.checked } }, event.target.checked ? "Printer sharing enabled" : "Printer sharing disabled")}
            />
            <i />
          </label>
        ) : (
          printer.systemName ? (
            <button className="secondary-button danger-button" disabled={busy} onClick={() => void runAction({ path: `/v1/printers/${printer.id}/remove`, method: "POST" }, "Printer removed from this computer")}><Trash2 size={14} /> Remove from this computer</button>
          ) : (
            <button className="primary-button" disabled={busy || !printer.canInstall} title={!printer.canInstall ? "Pair with this computer to install its printer" : undefined} onClick={() => void runAction({ path: `/v1/printers/${printer.id}/install`, method: "POST" }, "Printer installed on this computer")}><Download size={14} /> Install printer</button>
          )
        )}
      </div>

      <div className="detail-section technical-details">
        <details className="connection-details">
          <summary>Printer details</summary>
          <dl>
            <div><dt>Type</dt><dd>{printer.source === "local" ? "Local printer" : "Shared printer"}</dd></div>
            <div><dt>Address</dt><dd>{printer.address || "Local spooler"}</dd></div>
            <div><dt>Connection</dt><dd>{printer.source === "local" ? "System driver" : "RelayPrint LAN"}</dd></div>
          </dl>
          {printer.capabilities.length ? <div className="capability-row">{printer.capabilities.map((capability) => <span className="tag" key={capability}>{capability}</span>)}</div> : null}
        </details>
      </div>

      {activeJobs.length ? <div className="detail-section queue-preview">
        <div className="detail-section-heading"><h3>Current queue</h3><span>{activeJobs.length} active</span></div>
        {activeJobs.slice(0, 3).map((job) => <CompactJob key={job.id} job={job} />)}
      </div> : null}
    </motion.div>
  );
}

function ComputersView({ state, busy, runAction }: { state: AgentState; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void> }) {
  const [pins, setPins] = useState<Record<string, string>>({});
  const [manualAddress, setManualAddress] = useState("");
  const local: Device = { id: state.self.id, ownerName: state.self.ownerName, hostname: state.self.hostname, ip: "Local", address: "", fingerprint: state.self.fingerprint, status: "online", access: "allowed", printerIds: state.printers.filter((p) => p.source === "local").map((p) => p.id), lastSeen: new Date().toISOString() };
  const onlineComputers = state.devices.filter((device) => device.status === "online").length;
  const printerCountFor = (device: Device) => device.id === state.self.id
    ? state.printers.filter((printer) => printer.source === "local").length
    : state.printers.filter((printer) => printer.source === "remote" && printer.hostDeviceId === device.id).length;
  const renderComputer = (device: Device) => {
    const printerCount = printerCountFor(device);
    const isSelf = device.id === state.self.id;
    return (
      <div className="computer-row" key={device.id}>
        <Avatar label={device.ownerName} />
        <div className="entity-copy"><strong>{device.ownerName}</strong><span>{device.hostname}</span></div>
        <div className="computer-meta"><span>{printerCount} printer{printerCount === 1 ? "" : "s"}</span></div>
        {isSelf ? <span aria-hidden="true" /> : <span className={`access-label ${device.access}`}>{statusLabel(device.access)}</span>}
        {!isSelf && device.access === "discovered" ? (
          <div className="pair-device-controls">
            <form
              className="pair-device-form"
              onSubmit={(event) => {
                event.preventDefault();
                const pin = (pins[device.id] ?? "").replace(/\D/g, "");
                if (pin.length === 6) void runAction({ path: `/v1/devices/${device.id}/pair`, method: "POST", body: { pin } }, `Paired with ${device.ownerName}`);
              }}
            >
              <input
                value={pins[device.id] ?? ""}
                onChange={(event) => setPins((current) => ({ ...current, [device.id]: event.target.value.replace(/\D/g, "").slice(0, 6) }))}
                inputMode="numeric"
                placeholder="Pairing code"
                aria-label={`Pairing code for ${device.ownerName}`}
              />
              <button className="secondary-button" disabled={busy || (pins[device.id] ?? "").length !== 6}>Pair</button>
            </form>
            <button
              className="text-button danger-text remove-discovered-device"
              disabled={busy}
              onClick={() => {
                const confirmed = window.confirm(`Remove ${device.ownerName}? You can find this computer again when it is online.`);
                if (confirmed) void runAction({ path: `/v1/devices/${device.id}/forget`, method: "POST" }, "Computer removed");
              }}
            ><Trash2 size={13} /> Remove</button>
          </div>
        ) : <span className="last-seen">{isSelf ? null : device.status === "online" ? "Online" : formatRelativeTime(device.lastSeen)}</span>}
      </div>
    );
  };
  return (
    <div className="content-column">
      {state.network.access !== "available" ? <NetworkReadiness network={state.network} busy={busy} runAction={runAction} /> : null}
      <div className="overview-line">
        <span><Wifi size={16} /> {onlineComputers} other computer{onlineComputers === 1 ? "" : "s"} online</span>
        <button className="text-button" disabled={busy} onClick={() => void runAction({ path: "/v1/network/discover", method: "POST" }, "Looking for computers")}><RefreshCw className={busy ? "spin" : ""} size={14} /> Scan now</button>
      </div>
      <div className="computer-section">
        <div className="section-label"><span>This computer</span></div>
        <div className="table-list">{renderComputer(local)}</div>
      </div>
      <div className="computer-section">
        <div className="section-label"><span>Printer hosts</span><span>{state.devices.length}</span></div>
        {state.devices.length > 0 ? <div className="table-list">{state.devices.map(renderComputer)}</div> : <div className="computer-section-empty">No printer hosts found yet.</div>}
      </div>
      <details className="manual-device-disclosure">
        <summary><span><strong>Can’t find a computer?</strong><small>Add it using its network address.</small></span><ChevronRight size={16} /></summary>
        <form
          className="manual-device-form"
          onSubmit={(event) => {
            event.preventDefault();
            const address = manualAddress.trim();
            if (address) void runAction({ path: "/v1/devices/probe", method: "POST", body: { address } }, "Computer found. Enter its pairing code.");
          }}
        >
          <div><strong>Network address</strong><small>Find this address in RelayPrint Settings on the other computer.</small></div>
          <label><Network size={14} /><input value={manualAddress} onChange={(event) => setManualAddress(event.target.value)} placeholder="192.168.1.44" aria-label="Private or IPv4 link-local address" /></label>
          <button className="secondary-button" disabled={busy || !manualAddress.trim()}><Plus size={14} /> Add</button>
        </form>
      </details>
    </div>
  );
}

function NetworkReadiness({ network, busy, runAction, compact = false }: { network: NetworkStatus; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void>; compact?: boolean }) {
  const [permissionResetting, setPermissionResetting] = useState(false);
  const [permissionResetError, setPermissionResetError] = useState("");
  const attention = network.access === "needs_attention";
  const checking = network.access === "checking";
  const hostingBlocked = network.hostAccess === "blocked" && network.clientAccess === "available";
  const endpoint = network.listener === "missing"
    ? `Hosting unavailable on port ${network.lanPort}`
    : network.addresses.length
      ? network.addresses.map((address) => `${address.includes(":") ? `[${address}]` : address}:${network.lanPort}`).join(" · ")
      : "No private LAN address";
  const firewallLabel = network.firewall === "profile_mismatch" ? "Profile mismatch" : network.firewall;
  const readyTitle = hostingBlocked ? "Printer sharing is unavailable" : attention ? "Network access needs attention" : checking ? "Checking your network" : "Ready to find computers";
  const readyMessage = network.permission === "needs_attention" || network.permission === "missing"
    ? "Allow RelayPrint to access your local network, then check again."
    : hostingBlocked
      ? network.message
      : attention
        ? "Check your network settings, then try again."
        : "RelayPrint can find other computers on this network.";
  const canResetMacPermission = window.relayPrint?.platform === "darwin" && network.permission === "needs_attention";
  const resetMacPermission = async () => {
    setPermissionResetting(true);
    setPermissionResetError("");
    try {
      if (!window.relayPrint) throw new Error("Permission recovery is available in the desktop app");
      const restarting = await window.relayPrint.resetLocalNetworkPermission();
      if (!restarting) setPermissionResetting(false);
    } catch (error) {
      setPermissionResetting(false);
      setPermissionResetError(error instanceof Error ? error.message : "Could not reset Local Network access");
    }
  };
  return (
    <div className={compact ? "network-readiness compact" : "network-readiness"}>
      <div className={`network-state-mark ${network.access}`}>{attention ? <WifiOff size={17} /> : checking ? <LoaderCircle className="spin" size={17} /> : <Wifi size={17} />}</div>
      <div className="network-state-copy">
        <strong>{readyTitle}</strong>
        <span>{compact ? network.message : readyMessage}</span>
        {compact ? <small>{endpoint}</small> : null}
      </div>
      {compact ? (
        <div className="network-facts">
          <span className={network.hostAccess === "available" || network.hostAccess === "configured" ? "ok" : network.hostAccess === "checking" ? "" : "warn"}>Hosting {network.hostAccess}</span>
          <span className={network.clientAccess === "available" ? "ok" : network.clientAccess === "checking" ? "" : "warn"}>Client {network.clientAccess}</span>
          <span className={network.permission === "available" ? "ok" : network.permission === "checking" ? "" : "warn"}>Permission {network.permission}</span>
          <span className={network.discovery === "active" ? "ok" : "warn"}>Discovery {network.discovery}</span>
          <span className={network.listener === "bound" ? "ok" : network.listener === "checking" ? "" : "warn"}>Listener {network.listener}</span>
          {network.firewall !== "not_applicable" ? <span className={network.firewall === "allowed" ? "ok" : "warn"}>Firewall {firewallLabel}</span> : null}
          <span>{network.networkProfile}</span>
        </div>
      ) : null}
      <div className="network-actions">
        {network.settingsAction ? <button className="secondary-button" disabled={busy} onClick={() => void runAction({ path: "/v1/system/network/open-settings", method: "POST" }, "Network settings opened")}><ExternalLink size={13} /> Network settings</button> : null}
        {canResetMacPermission ? <button className="secondary-button" disabled={busy || permissionResetting} onClick={() => void resetMacPermission()}><RotateCcw className={permissionResetting ? "spin" : ""} size={13} /> {permissionResetting ? "Restarting…" : "Reset access"}</button> : null}
        <button className={compact ? "secondary-button" : "primary-button"} disabled={busy} onClick={() => void runAction({ path: "/v1/network/discover", method: "POST" }, "Looking for computers")}><Search size={13} /> Find computers</button>
        <button className="icon-button" disabled={busy} onClick={() => void runAction({ path: "/v1/network/check", method: "POST" }, "Network checked")} aria-label="Check network again" title="Check again"><RefreshCw className={busy ? "spin" : ""} size={14} /></button>
        {permissionResetError ? <span className="diagnostics-error">{permissionResetError}</span> : null}
      </div>
    </div>
  );
}

function QueueView({ jobs, printers, selfId, busy, cancellingJobId, cancelJob }: { jobs: Job[]; printers: Printer[]; selfId: string; busy: boolean; cancellingJobId: string; cancelJob: (job: Job) => Promise<void> }) {
  const [filter, setFilter] = useState<QueueFilter>("active");
  const visible = filterQueueJobs(jobs, filter, selfId);
  const printerCount = new Set(visible.map((job) => job.printerId)).size;
  const empty = queueEmptyState(filter);
  return (
    <div className="content-column">
      <div className="toolbar-line">
        <div className="segmented-control">
          <button className={filter === "active" ? "active" : ""} aria-pressed={filter === "active"} onClick={() => setFilter("active")}>Current</button>
          <button className={filter === "mine" ? "active" : ""} aria-pressed={filter === "mine"} onClick={() => setFilter("mine")}>Sent by me</button>
          <button className={filter === "all" ? "active" : ""} aria-pressed={filter === "all"} onClick={() => setFilter("all")}>History</button>
        </div>
        {visible.length ? <span>{visible.length} job{visible.length === 1 ? "" : "s"} · {printerCount} printer{printerCount === 1 ? "" : "s"}</span> : null}
      </div>
      {visible.length === 0 ? <EmptyState icon={Clipboard} title={empty.title} body={empty.body} compact /> : (
        <div className="jobs-table">
          <div className="jobs-head"><span>Document</span><span>Printer</span><span>Sent by</span><span>Status</span><span>Added</span><span /></div>
          {visible.map((job) => (
            <div className="job-row" key={job.id}>
              <div className="document-cell"><Clipboard size={16} /><span><strong>{job.documentName}</strong><small>{job.position > 1 && isActiveJob(job) ? `${job.position - 1} ahead · ` : ""}{job.pages ? `${job.pages} pages` : isActiveJob(job) ? "Preparing" : "Page count unavailable"} · {job.copies === 1 ? "1 copy" : `${job.copies} copies`}</small>{job.error ? <em>{job.error}</em> : null}</span></div>
              <span>{job.printerName}</span>
              <span>{job.ownerName}</span>
              <span className={`job-status ${cancellingJobId === job.id ? "cancelling" : job.status}`}>{job.status === "printing" || cancellingJobId === job.id ? <LoaderCircle className="spin" size={13} /> : null}{cancellingJobId === job.id ? "Cancelling" : statusLabel(job.status)}</span>
              <span>{formatRelativeTime(job.submittedAt)}</span>
              <button
                className="icon-button"
                disabled={busy || cancellingJobId === job.id || !isActiveJob(job)}
                onClick={() => void cancelJob(job)}
                aria-label={`Cancel ${job.documentName}`}
                title={printers.find((printer) => printer.id === job.printerId)?.source === "remote" ? "Cancel this print job" : "Cancel job"}
              ><X size={15} /></button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function DevicesView({ devices, busy, runAction }: { devices: Device[]; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void> }) {
  const known = devices.filter((device) => device.access !== "discovered");
  const allowed = known.filter((device) => device.access === "allowed");
  const blocked = known.filter((device) => device.access === "blocked");
  return (
    <div className="content-column narrow-content">
      {known.length ? (
        <>
          <DeviceAccessSection title="Allowed" description="Can use printers shared by this computer." devices={allowed} busy={busy} runAction={runAction} />
          {blocked.length ? <DeviceAccessSection title="Blocked" description="Cannot use printers shared by this computer." devices={blocked} busy={busy} runAction={runAction} /> : null}
        </>
      ) : <EmptyState icon={Users} title="No computers have access" body="Connect another computer using the pairing code shown in the sidebar." compact />}
    </div>
  );
}

function DeviceAccessSection({ title, description, devices, busy, runAction }: { title: string; description: string; devices: Device[]; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void> }) {
  if (!devices.length) return null;
  return (
    <section className="device-section">
      <div className="section-heading"><div><h2>{title}</h2><p>{description}</p></div><span>{devices.length}</span></div>
      {devices.map((device) => <DevicePermissionRow key={device.id} device={device} busy={busy} runAction={runAction} />)}
    </section>
  );
}

function DevicePermissionRow({ device, busy, runAction }: { device: Device; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void> }) {
  return (
    <div className="permission-row">
      <Avatar label={device.ownerName} />
      <div className="entity-copy"><strong>{device.ownerName}</strong><span>{device.hostname}</span></div>
      <div className="device-presence"><StatusDot status={device.status} /><span>{device.status === "online" ? "Online now" : formatRelativeTime(device.lastSeen)}</span></div>
      <div className="permission-actions">
        <button className="secondary-button" disabled={busy} onClick={() => void runAction({ path: `/v1/devices/${device.id}/access`, method: "POST", body: { access: device.access === "blocked" ? "allowed" : "blocked" } }, device.access === "blocked" ? "Device restored" : "Device blocked")}>
          {device.access === "blocked" ? <ShieldCheck size={14} /> : <Ban size={14} />}{device.access === "blocked" ? "Allow" : "Block"}
        </button>
        <button
          className="secondary-button danger-button"
          disabled={busy}
          onClick={() => {
            const confirmed = window.confirm(`Forget ${device.ownerName}? Printers from this computer will be removed here, and this computer will lose access to printers you share. To disconnect both sides, forget this computer on the other device too.`);
            if (confirmed) void runAction({ path: `/v1/devices/${device.id}/forget`, method: "POST" }, "Device forgotten from this computer");
          }}
        >
          <Trash2 size={14} /> Forget
        </button>
      </div>
    </div>
  );
}

function SettingsView({ state, busy, runAction, uiScale, setUIScale, theme, setTheme }: { state: AgentState; busy: boolean; runAction: (request: AgentRequest, message: string) => Promise<void>; uiScale: UIScale; setUIScale: (scale: UIScale) => void; theme: ThemePreference; setTheme: (theme: ThemePreference) => void }) {
  const [owner, setOwner] = useState(state.self.ownerName);
  const [openingLogs, setOpeningLogs] = useState(false);
  const [logError, setLogError] = useState("");
  const [startupSettings, setStartupSettings] = useState<StartupSettings>({ enabled: true, active: false, supported: false, status: "unavailable" });
  const [startupSaving, setStartupSaving] = useState(false);
  const [startupError, setStartupError] = useState("");
  useEffect(() => setOwner(state.self.ownerName), [state.self.ownerName]);
  useEffect(() => {
    let mounted = true;
    if (!window.relayPrint) return;
    window.relayPrint.getStartupSettings()
      .then((settings) => { if (mounted) setStartupSettings(settings); })
      .catch((error) => { if (mounted) setStartupError(error instanceof Error ? error.message : "Could not read startup settings"); });
    return () => { mounted = false; };
  }, []);

  const updateStartupSettings = async (enabled: boolean) => {
    setStartupSaving(true);
    try {
      if (!window.relayPrint) throw new Error("Start at sign-in is available in the installed desktop app");
      const settings = await window.relayPrint.setStartupSettings(enabled);
      setStartupSettings(settings);
      setStartupError("");
    } catch (error) {
      setStartupError(error instanceof Error ? error.message : "Could not change startup settings");
    } finally {
      setStartupSaving(false);
    }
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

  return (
    <div className="content-column settings-column">
      <section className="settings-section">
        <div className="settings-copy"><h2>This computer</h2><p>How this computer appears to other RelayPrint users.</p></div>
        <div className="settings-form">
          <label><span>Owner name</span><input value={owner} maxLength={80} onChange={(event) => setOwner(event.target.value)} /></label>
          <label><span>Computer name</span><input value={state.self.hostname} disabled /></label>
          <button className="primary-button align-start" disabled={busy || owner.trim() === state.self.ownerName || !owner.trim()} onClick={() => void runAction({ path: "/v1/settings/owner", method: "POST", body: { ownerName: owner } }, "Owner name updated")}>Save changes</button>
        </div>
      </section>
      <section className="settings-section">
        <div className="settings-copy"><h2>Appearance</h2><p>Theme and interface size.</p></div>
        <div className="display-settings">
          <div>
            <span className="setting-group-label">Theme</span>
            <div className="preference-control theme-control" role="radiogroup" aria-label="Application theme">
              {themeOptions.map((option) => {
                const Icon = themeIcons[option.value];
                return (
                  <button key={option.value} className={theme === option.value ? "active" : ""} role="radio" aria-checked={theme === option.value} onClick={() => setTheme(option.value)}>
                    <Icon size={17} strokeWidth={1.8} />
                    <span><strong>{option.label}</strong><small>{option.description}</small></span>
                  </button>
                );
              })}
            </div>
          </div>
          <div>
            <span className="setting-group-label">Interface scale</span>
            <div className="scale-control" role="group" aria-label="Interface scale">
              {uiScaleOptions.map((option) => (
                <button key={option.value} className={uiScale === option.value ? "active" : ""} aria-pressed={uiScale === option.value} onClick={() => setUIScale(option.value)}>
                  <strong>{option.label}</strong><small>{Math.round(option.value * 100)}%</small>
                </button>
              ))}
            </div>
          </div>
        </div>
      </section>
      <section className="settings-section">
        <div className="settings-copy"><h2>Device identity</h2><p>Technical identity used to keep trusted computers paired when IP addresses change.</p></div>
        <div className="identity-details">
          <div><small>Device ID</small><strong>{state.self.id}</strong></div>
          <div><small>Device fingerprint</small><strong>{state.self.fingerprint}</strong></div>
        </div>
      </section>
      <section className="settings-section">
        <div className="settings-copy"><h2>Background service</h2><p>Closing the window keeps RelayPrint running in the Windows system tray or macOS Dock. Quit the app explicitly to stop sharing.</p></div>
        <div className="background-settings">
          <label className="startup-control">
            <span><strong>Start when I sign in</strong><small>Starts quietly in the background so shared printers stay available.</small></span>
            <input type="checkbox" checked={startupSettings.enabled} disabled={startupSaving || !startupSettings.supported} onChange={(event) => void updateStartupSettings(event.target.checked)} />
            <i />
          </label>
          <small className={`startup-status ${startupSettings.status}`}>
            {startupSettings.status === "active" ? "Enabled for the next sign-in."
              : startupSettings.status === "requires_approval" ? "Allow RelayPrint under macOS Login Items to finish enabling it."
                : startupSettings.status === "inactive" ? "Configured, but the operating system has not enabled it yet."
                  : startupSettings.status === "disabled" ? "RelayPrint will not start automatically."
                    : "Available after RelayPrint is installed."}
          </small>
          {startupError ? <span className="diagnostics-error">{startupError}</span> : null}
        </div>
      </section>
      <section className="settings-section">
        <div className="settings-copy"><h2>Local network access</h2><p>When a local printer is shared, RelayPrint keeps this computer available while the display may turn off. Forced sleep and closing a laptop lid still pause network printing until resume.</p></div>
        <NetworkReadiness network={state.network} busy={busy} runAction={runAction} compact />
      </section>
      <section className="settings-section">
        <div className="settings-copy"><h2>Diagnostics</h2><p>Persistent logs help diagnose printer, pairing, and network failures on another computer.</p></div>
        <div className="diagnostics-panel">
          <div className="log-files"><strong>desktop.log · agent.log</strong><small>Rotated automatically. Tokens, pairing codes, and document contents are not logged.</small></div>
          <button className="secondary-button" disabled={openingLogs || !window.relayPrint} onClick={() => void openLogs()}><FolderOpen size={14} />{openingLogs ? "Opening…" : "Open logs folder"}</button>
          {logError && <span className="diagnostics-error">{logError}</span>}
        </div>
      </section>
    </div>
  );
}

function CompactJob({ job }: { job: Job }) {
  return (
    <div className="compact-job">
      <Clipboard size={15} />
      <div><strong>{job.documentName}</strong><span>{job.ownerName} · {job.pages || "?"} pages</span></div>
      <span className={`job-status ${job.status}`}>{statusLabel(job.status)}</span>
    </div>
  );
}

function Avatar({ label }: { label: string }) {
  return <div className="avatar" aria-label={label}>{initials(label)}</div>;
}

function StatusDot({ status }: { status: string }) {
  return <span className={`status-dot ${status}`} role="img" aria-label={statusLabel(status)} title={statusLabel(status)} />;
}

function EmptyState({ icon: Icon, title, body, compact = false }: { icon: LucideIcon; title: string; body: string; compact?: boolean }) {
  return <div className={compact ? "empty-state compact" : "empty-state"}><Icon size={compact ? 22 : 28} /><h2>{title}</h2><p>{body}</p></div>;
}

function LoadingState() {
  return <div className="loading-state"><LoaderCircle className="spin" size={22} /><span>Starting RelayPrint…</span></div>;
}

export default App;

function readUIScale(): UIScale {
  const value = Number(window.localStorage.getItem("relayprint-ui-scale"));
  return uiScaleOptions.some((option) => option.value === value) ? value as UIScale : 1;
}
