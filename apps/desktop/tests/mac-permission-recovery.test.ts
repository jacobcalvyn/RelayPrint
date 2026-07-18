import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const main = readFileSync(fileURLToPath(new URL("../src/main/main.ts", import.meta.url)), "utf8");
const preload = readFileSync(fileURLToPath(new URL("../src/main/preload.ts", import.meta.url)), "utf8");
const network = readFileSync(fileURLToPath(new URL("../src/renderer/features/network/NetworkReadiness.tsx", import.meta.url)), "utf8");

describe("macOS Local Network permission recovery", () => {
  it("resets only RelayPrint's Local Network decision and relaunches", () => {
    expect(main).toContain('execFileAsync("/usr/bin/tccutil", ["reset", "LocalNetwork", relayPrintBundleId]');
    expect(main).toContain('const relayPrintBundleId = "com.relayprint.desktop"');
    expect(main).toContain("app.relaunch()");
    expect(main).toContain('logger.info("local_network_permission_reset_completed"');
  });

  it("exposes the recovery action only through the narrow preload bridge", () => {
    expect(preload).toContain('resetLocalNetworkPermission: () => ipcRenderer.invoke("app:reset-local-network-permission")');
    expect(network).toContain('window.relayPrint?.platform === "darwin"');
    expect(network).toContain('network.permission === "needs_attention"');
    expect(network).toContain("Reset access");
  });
});
