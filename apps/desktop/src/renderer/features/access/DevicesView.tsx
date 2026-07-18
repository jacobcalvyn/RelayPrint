import { Ban, ShieldCheck, Trash2, Users } from "lucide-react";
import type { ActionRunner } from "../../app/types";
import { Avatar, EmptyState, StatusDot } from "../../components/Entity";
import { formatRelativeTime } from "../../format";
import type { Device } from "../../types";

export function DevicesView({ devices, busy, runAction }: { devices: Device[]; busy: boolean; runAction: ActionRunner }) {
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

function DeviceAccessSection({ title, description, devices, busy, runAction }: { title: string; description: string; devices: Device[]; busy: boolean; runAction: ActionRunner }) {
  if (!devices.length) return null;
  return (
    <section className="device-section">
      <div className="section-heading"><div><h2>{title}</h2><p>{description}</p></div><span>{devices.length}</span></div>
      {devices.map((device) => <DevicePermissionRow key={device.id} device={device} busy={busy} runAction={runAction} />)}
    </section>
  );
}

function DevicePermissionRow({ device, busy, runAction }: { device: Device; busy: boolean; runAction: ActionRunner }) {
  return (
    <div className="permission-row">
      <Avatar label={device.ownerName} />
      <div className="entity-copy"><strong>{device.ownerName}</strong><span>{device.hostname}</span></div>
      <div className="device-presence"><StatusDot status={device.status} /><span>{device.status === "online" ? "Online now" : device.status === "reconnect_required" ? "Forget and pair again" : formatRelativeTime(device.lastSeen)}</span></div>
      <div className="permission-actions">
        <button className="secondary-button" disabled={busy} onClick={() => void runAction({ path: `/v1/devices/${device.id}/access`, method: "POST", body: { access: device.access === "blocked" ? "allowed" : "blocked" } }, device.access === "blocked" ? "Device restored" : "Device blocked")}>
          {device.access === "blocked" ? <ShieldCheck size={14} /> : <Ban size={14} />}{device.access === "blocked" ? "Allow" : "Block"}
        </button>
        <button className="secondary-button danger-button" disabled={busy} onClick={() => {
          const confirmed = window.confirm(`Forget ${device.ownerName}? Printers from this computer will be removed here, and this computer will lose access to printers you share. To disconnect both sides, forget this computer on the other device too.`);
          if (confirmed) void runAction({ path: `/v1/devices/${device.id}/forget`, method: "POST" }, "Device forgotten from this computer");
        }}><Trash2 size={14} /> Forget</button>
      </div>
    </div>
  );
}
