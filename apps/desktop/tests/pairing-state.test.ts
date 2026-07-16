import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const app = readFileSync(fileURLToPath(new URL("../src/renderer/App.tsx", import.meta.url)), "utf8");
const types = readFileSync(fileURLToPath(new URL("../src/renderer/types.ts", import.meta.url)), "utf8");

describe("pairing state presentation", () => {
  it("does not present discovered peers as incoming approval requests", () => {
    expect(types).toContain('"discovered" | "allowed" | "blocked"');
    expect(app).not.toContain("Pairing requests");
    expect(app).not.toContain("Device approved");
    expect(app).not.toContain(">Approve<");
  });

  it("offers PIN pairing only for discovered peers", () => {
    expect(app).toContain('device.access === "discovered"');
    expect(app).toContain("No computers have access");
  });

  it("offers an explicit destructive forget action for paired devices", () => {
    expect(app).toContain("Forget ${device.ownerName}?");
    expect(app).toContain("/forget");
    expect(app).toContain("<Trash2 size={14} /> Forget");
  });

  it("allows a discovery-only computer to be removed without pairing", () => {
    expect(app).toContain("Remove ${device.ownerName}?");
    expect(app).toContain("You can find this computer again when it is online.");
    expect(app).toContain('className="text-button danger-text remove-discovered-device"');
  });
});
