import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const app = readFileSync(fileURLToPath(new URL("../src/renderer/App.tsx", import.meta.url)), "utf8");
const computers = readFileSync(fileURLToPath(new URL("../src/renderer/features/computers/ComputersView.tsx", import.meta.url)), "utf8");
const devices = readFileSync(fileURLToPath(new URL("../src/renderer/features/access/DevicesView.tsx", import.meta.url)), "utf8");
const renderer = [app, computers, devices].join("\n");
const types = readFileSync(fileURLToPath(new URL("../src/renderer/types.ts", import.meta.url)), "utf8");

describe("pairing state presentation", () => {
  it("does not present discovered peers as incoming approval requests", () => {
    expect(types).toContain('"discovered" | "allowed" | "blocked"');
    expect(renderer).not.toContain("Pairing requests");
    expect(renderer).not.toContain("Device approved");
    expect(renderer).not.toContain(">Approve<");
  });

  it("offers PIN pairing only for discovered peers", () => {
    expect(computers).toContain('device.access === "discovered"');
    expect(devices).toContain("No computers have access");
  });

  it("offers an explicit destructive forget action for paired devices", () => {
    expect(devices).toContain("Forget ${device.ownerName}?");
    expect(devices).toContain("/forget");
    expect(devices).toContain("<Trash2 size={14} /> Forget");
  });

  it("allows a discovery-only computer to be removed without pairing", () => {
    expect(computers).toContain("Remove ${device.ownerName}?");
    expect(computers).toContain("You can find this computer again when it is online.");
    expect(computers).toContain('className="text-button danger-text remove-discovered-device"');
  });
});
