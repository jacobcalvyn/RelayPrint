import { ExternalLink, LoaderCircle, RefreshCw, Search, Wifi, WifiOff } from "lucide-react";
import type { ActionRunner } from "../../app/types";
import type { NetworkStatus } from "../../types";

export function NetworkReadiness({ network, busy, runAction, compact = false }: { network: NetworkStatus; busy: boolean; runAction: ActionRunner; compact?: boolean }) {
  const attention = network.access === "needs_attention";
  const checking = network.access === "checking";
  const hostingBlocked = network.hostAccess === "blocked" && network.clientAccess === "available";
  const macPermissionBlocked = window.relayPrint?.platform === "darwin" && (network.permission === "needs_attention" || network.permission === "missing");
  const endpoint = network.listener === "missing"
    ? `Hosting unavailable on port ${network.lanPort}`
    : network.addresses.length
      ? network.addresses.map((address) => `${address.includes(":") ? `[${address}]` : address}:${network.lanPort}`).join(" · ")
      : "No private LAN address";
  const firewallLabel = network.firewall === "profile_mismatch" ? "Profile mismatch" : network.firewall;
  const readyTitle = hostingBlocked ? "Printer sharing is unavailable" : attention ? "Network access needs attention" : checking ? "Checking your network" : "Ready to find computers";
  let readyMessage = hostingBlocked ? network.message : attention ? "Check your network settings, then try again." : "RelayPrint can find other computers on this network.";
  if (network.permission === "needs_attention" || network.permission === "missing") {
    readyMessage = macPermissionBlocked
      ? "Open Local Network settings, allow RelayPrint, then check again."
      : "Allow RelayPrint to access your local network, then check again.";
  }
  const settingsLabel = macPermissionBlocked ? "Open Local Network settings" : "Network settings";
  return (
    <div className={compact ? "network-readiness compact" : "network-readiness"}>
      <div className={`network-state-mark ${network.access}`}>{attention ? <WifiOff size={17} /> : checking ? <LoaderCircle className="spin" size={17} /> : <Wifi size={17} />}</div>
      <div className="network-state-copy"><strong>{readyTitle}</strong><span>{compact ? network.message : readyMessage}</span>{compact ? <small>{endpoint}</small> : null}</div>
      {compact ? <div className="network-facts">
        <span className={network.hostAccess === "available" || network.hostAccess === "configured" ? "ok" : network.hostAccess === "checking" ? "" : "warn"}>Hosting {network.hostAccess}</span>
        <span className={network.clientAccess === "available" ? "ok" : network.clientAccess === "checking" ? "" : "warn"}>Client {network.clientAccess}</span>
        <span className={network.permission === "available" ? "ok" : network.permission === "checking" ? "" : "warn"}>Permission {network.permission}</span>
        <span className={network.discovery === "active" ? "ok" : "warn"}>Discovery {network.discovery}</span>
        <span className={network.listener === "bound" ? "ok" : network.listener === "checking" ? "" : "warn"}>Listener {network.listener}</span>
        {network.firewall !== "not_applicable" ? <span className={network.firewall === "allowed" ? "ok" : "warn"}>Firewall {firewallLabel}</span> : null}
        <span>{network.networkProfile}</span>
      </div> : null}
      <div className="network-actions">
        {network.settingsAction ? <button className="secondary-button" disabled={busy} onClick={() => void runAction({ path: "/v1/system/network/open-settings", method: "POST" }, "Network settings opened")}><ExternalLink size={13} /> {settingsLabel}</button> : null}
        <button className={compact ? "secondary-button" : "primary-button"} disabled={busy} onClick={() => void runAction({ path: "/v1/network/discover", method: "POST" }, "Looking for computers")}><Search size={13} /> Find computers</button>
        <button className="icon-button" disabled={busy} onClick={() => void runAction({ path: "/v1/network/check", method: "POST" }, "Network checked")} aria-label="Check network again" title="Check again"><RefreshCw className={busy ? "spin" : ""} size={14} /></button>
      </div>
    </div>
  );
}
