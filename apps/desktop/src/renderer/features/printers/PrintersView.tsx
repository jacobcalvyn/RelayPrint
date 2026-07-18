import { useMemo, useState } from "react";
import { motion } from "framer-motion";
import { ChevronRight, Download, Printer as PrinterIcon, Search, Trash2, X } from "lucide-react";
import type { ActionRunner } from "../../app/types";
import { CompactJob, EmptyState, StatusDot } from "../../components/Entity";
import { statusLabel } from "../../format";
import type { AgentState, Job, Printer } from "../../types";
import { isActiveJob, shouldShowOtherLocalPrinters } from "../../view-model";

export function PrintersView({ state, busy, runAction }: { state: AgentState; busy: boolean; runAction: ActionRunner }) {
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
    <motion.button layout key={printer.id} className={selected?.id === printer.id ? "entity-row selected" : "entity-row"} onClick={() => setSelectedID(printer.id)} aria-pressed={selected?.id === printer.id} initial={{ opacity: 0, x: -5 }} animate={{ opacity: 1, x: 0 }} transition={{ delay: Math.min(index * 0.035, 0.18) }}>
      <div className="printer-glyph"><PrinterIcon size={19} strokeWidth={1.6} /></div>
      <div className="entity-copy"><strong>{printer.displayName}</strong>{printer.source === "remote" ? <span>{printer.ownerName} · {printer.hostName || "Another computer"}</span> : null}</div>
      <div className="entity-state">
        {printer.source === "remote" && printer.systemName ? <span className="tag accent">Installed</span> : null}
        {(printer.source === "local" ? printer.shared && printer.status !== "offline" : printer.status !== "offline" && onlineHosts.has(printer.hostDeviceId)) ? <span className="share-availability-dot" role="img" aria-label="Available on the network" title="Available on the network" /> : null}
      </div>
      <ChevronRight size={15} className="row-chevron" />
    </motion.button>
  );

  if (state.printers.length === 0) return <EmptyState icon={PrinterIcon} title="No printers yet" body="Add a printer to this computer, or connect to another computer that shares one." />;
  return <div className="split-workspace">
    <div className="list-pane">
      <label className="search-field"><Search size={15} /><input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search printers" aria-label="Search printers" />{query ? <button onClick={() => setQuery("")} aria-label="Clear search"><X size={14} /></button> : null}</label>
      <div className="entity-list">
        {showSharedLocalSection ? <div className="section-label"><span>Shared from this computer</span><span>{sharedLocalPrinters.length}</span></div> : null}
        {sharedLocalPrinters.map(renderPrinter)}
        {otherLocalPrinters.length ? <button className="section-label collapsible-section-label" type="button" aria-expanded={showOtherLocalPrinters} onClick={() => setOtherLocalExpanded(!showOtherLocalPrinters)}><span>Other printers on this computer</span><span className="section-label-action">{otherLocalPrinters.length}<ChevronRight size={14} /></span></button> : null}
        {showOtherLocalPrinters ? otherLocalPrinters.map((printer, index) => renderPrinter(printer, sharedLocalPrinters.length + index)) : null}
        {remotePrinters.length ? <div className="section-label printer-group-label"><span>From other computers</span><span>{remotePrinters.length}</span></div> : null}
        {remotePrinters.map((printer, index) => renderPrinter(printer, sharedLocalPrinters.length + (showOtherLocalPrinters ? otherLocalPrinters.length : 0) + index))}
      </div>
    </div>
    <div className="detail-pane">{selected ? <PrinterDetail printer={selected} jobs={state.jobs.filter((job) => job.printerId === selected.id)} busy={busy} runAction={runAction} /> : <EmptyState icon={Search} title="No matches" body="Try another printer name, owner, or host." compact />}</div>
  </div>;
}

function PrinterDetail({ printer, jobs, busy, runAction }: { printer: Printer; jobs: Job[]; busy: boolean; runAction: ActionRunner }) {
  const activeJobs = jobs.filter(isActiveJob);
  return <motion.div key={printer.id} className="printer-detail" initial={{ opacity: 0, x: 8 }} animate={{ opacity: 1, x: 0 }} transition={{ duration: 0.18 }}>
    <div className="detail-title-row"><div className="large-printer-glyph"><PrinterIcon size={27} strokeWidth={1.45} /></div><div><div className="status-line"><StatusDot status={printer.status} /><span>{statusLabel(printer.status)}</span></div><h2>{printer.displayName}</h2><p>{printer.source === "local" ? "On this computer" : `${printer.ownerName} · ${printer.hostName || "Another computer"}`}</p></div></div>
    <div className="primary-actions">
      {printer.source === "local" ? <label className="share-control"><span><strong>Share on this network</strong><small>Only approved devices can print</small></span><input type="checkbox" aria-label={`Share ${printer.displayName} on this network`} checked={printer.shared} disabled={busy} onChange={(event) => void runAction({ path: `/v1/printers/${printer.id}/share`, method: "POST", body: { shared: event.target.checked } }, event.target.checked ? "Printer sharing enabled" : "Printer sharing disabled")} /><i /></label>
        : printer.systemName ? <button className="secondary-button danger-button" disabled={busy} onClick={() => void runAction({ path: `/v1/printers/${printer.id}/remove`, method: "POST" }, "Printer removed from this computer")}><Trash2 size={14} /> Remove from this computer</button>
          : <button className="primary-button" disabled={busy || !printer.canInstall} title={!printer.canInstall ? "Pair with this computer to install its printer" : undefined} onClick={() => void runAction({ path: `/v1/printers/${printer.id}/install`, method: "POST" }, "Printer installed on this computer")}><Download size={14} /> Install printer</button>}
    </div>
    <div className="detail-section technical-details"><details className="connection-details"><summary>Printer details</summary><dl><div><dt>Type</dt><dd>{printer.source === "local" ? "Local printer" : "Shared printer"}</dd></div><div><dt>Address</dt><dd>{printer.address || "Local spooler"}</dd></div><div><dt>Connection</dt><dd>{printer.source === "local" ? "System driver" : "RelayPrint LAN"}</dd></div></dl>{printer.capabilities.length ? <div className="capability-row">{printer.capabilities.map((capability) => <span className="tag" key={capability}>{capability}</span>)}</div> : null}</details></div>
    {activeJobs.length ? <div className="detail-section queue-preview"><div className="detail-section-heading"><h3>Current queue</h3><span>{activeJobs.length} active</span></div>{activeJobs.slice(0, 3).map((job) => <CompactJob key={job.id} job={job} />)}</div> : null}
  </motion.div>;
}
