import { describe, expect, it } from "vitest";
import { normalizeAgentState } from "./api";

describe("agent state normalization", () => {
  it("converts legacy null collections into safe empty arrays", () => {
    const state = normalizeAgentState({
      self: { id: "self", ownerName: "Owner", hostname: "PC", fingerprint: "fp", pairingPin: "123456" },
      printers: [{
        id: "printer", systemName: "", displayName: "Canon", hostDeviceId: "self", hostName: "PC", ownerName: "Owner",
        address: "", canInstall: false, source: "local", status: "ready", shared: false, capabilities: null, updatedAt: "",
      }],
      devices: [{
        id: "peer", ownerName: "Peer", hostname: "PEER", ip: "192.168.1.2", address: "", fingerprint: "fp",
        status: "online", access: "allowed", printerIds: null, lastSeen: "",
      }],
      jobs: null,
      network: {
        access: "available", hostAccess: "available", clientAccess: "available", permission: "available", discovery: "active",
        listener: "bound", firewall: "allowed", networkProfile: "Private", message: "", serviceType: "_relayprint._tcp",
        lanPort: 53843, addresses: null, lastCheckedAt: "", settingsAction: false, permissionBasis: "runtime-probe",
      },
    });

    expect(state.printers[0].capabilities).toEqual([]);
    expect(state.devices[0].printerIds).toEqual([]);
    expect(state.jobs).toEqual([]);
    expect(state.network.addresses).toEqual([]);
  });
});
