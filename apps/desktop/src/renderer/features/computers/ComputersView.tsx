import { useState } from "react";
import { ChevronRight, Network, Plus, RefreshCw, Wifi } from "lucide-react";
import type { ActionRunner } from "../../app/types";
import { Avatar } from "../../components/Entity";
import { formatRelativeTime, statusLabel } from "../../format";
import type { AgentState, Device } from "../../types";
import { NetworkReadiness } from "../network/NetworkReadiness";

export function ComputersView({ state, busy, runAction }: { state: AgentState; busy: boolean; runAction: ActionRunner }) {
  const [pins, setPins] = useState<Record<string, string>>({});
  const [manualAddress, setManualAddress] = useState("");
  const local: Device = { id: state.self.id, ownerName: state.self.ownerName, hostname: state.self.hostname, ip: "Local", address: "", fingerprint: state.self.fingerprint, status: "online", access: "allowed", printerIds: state.printers.filter((printer) => printer.source === "local").map((printer) => printer.id), lastSeen: new Date().toISOString() };
  const connectedDevices = state.devices.filter((device) => device.access === "allowed");
  const nearbyDevices = state.devices.filter((device) => device.access === "discovered");
  const onlineComputers = state.devices.filter((device) => device.status === "online").length;
  const printerCountFor = (device: Device) => device.id === state.self.id
    ? state.printers.filter((printer) => printer.source === "local").length
    : state.printers.filter((printer) => printer.source === "remote" && printer.hostDeviceId === device.id).length;
  const renderComputer = (device: Device) => {
    const printerCount = printerCountFor(device);
    const isSelf = device.id === state.self.id;
    return <div className="computer-row" key={device.id}>
      <Avatar label={device.ownerName} />
      <div className="entity-copy"><strong>{device.ownerName}</strong><span>{device.hostname}</span></div>
      <div className="computer-meta"><span>{printerCount} printer{printerCount === 1 ? "" : "s"}</span></div>
      {isSelf ? <span aria-hidden="true" /> : <span className={`access-label ${device.access}`}>{statusLabel(device.access)}</span>}
      {!isSelf && device.access === "discovered" ? <div className="pair-device-controls">
        <form className="pair-device-form" onSubmit={(event) => {
          event.preventDefault();
          const pin = (pins[device.id] ?? "").replace(/\D/g, "");
          if (pin.length === 6) void runAction({ path: `/v1/devices/${device.id}/pair`, method: "POST", body: { pin } }, `Paired with ${device.ownerName}`);
        }}>
          <input value={pins[device.id] ?? ""} onChange={(event) => setPins((current) => ({ ...current, [device.id]: event.target.value.replace(/\D/g, "").slice(0, 6) }))} inputMode="numeric" placeholder="Pairing code" aria-label={`Pairing code for ${device.ownerName}`} />
          <button className="secondary-button" disabled={busy || (pins[device.id] ?? "").length !== 6}>Pair</button>
        </form>
      </div> : <span className={`last-seen ${device.status === "reconnect_required" ? "warning-text" : ""}`}>{isSelf ? null : device.status === "online" ? "Online" : device.status === "reconnect_required" ? "Reconnection required" : formatRelativeTime(device.lastSeen)}</span>}
    </div>;
  };
  return <div className="content-column">
    {state.network.access !== "available" ? <NetworkReadiness network={state.network} busy={busy} runAction={runAction} /> : null}
    <div className="overview-line">
      <span><Wifi size={16} /> {onlineComputers} other computer{onlineComputers === 1 ? "" : "s"} online</span>
      <button className="text-button" disabled={busy} onClick={() => void runAction({ path: "/v1/network/discover", method: "POST" }, "Looking for computers")}><RefreshCw className={busy ? "spin" : ""} size={14} /> Scan now</button>
    </div>
    <div className="computer-section"><div className="section-label"><span>This computer</span></div><div className="table-list">{renderComputer(local)}</div></div>
    <div className="computer-section"><div className="section-label"><span>Connected computers</span><span>{connectedDevices.length}</span></div>{connectedDevices.length > 0 ? <div className="table-list">{connectedDevices.map(renderComputer)}</div> : <div className="computer-section-empty">No computers are connected yet.</div>}</div>
    <div className="computer-section"><div className="section-label"><span>Nearby computers</span><span>{nearbyDevices.length}</span></div>{nearbyDevices.length > 0 ? <div className="table-list">{nearbyDevices.map(renderComputer)}</div> : <div className="computer-section-empty">No nearby computers found.</div>}</div>
    <details className="manual-device-disclosure">
      <summary><span><strong>Can’t find a computer?</strong><small>Add it using its network address.</small></span><ChevronRight size={16} /></summary>
      <form className="manual-device-form" onSubmit={(event) => { event.preventDefault(); const address = manualAddress.trim(); if (address) void runAction({ path: "/v1/devices/probe", method: "POST", body: { address } }, "Computer found. Enter its pairing code."); }}>
        <div><strong>Network address</strong><small>Find this address in RelayPrint Settings on the other computer.</small></div>
        <label><Network size={14} /><input value={manualAddress} onChange={(event) => setManualAddress(event.target.value)} placeholder="192.168.1.44" aria-label="Private or IPv4 link-local address" /></label>
        <button className="secondary-button" disabled={busy || !manualAddress.trim()}><Plus size={14} /> Add</button>
      </form>
    </details>
  </div>;
}
