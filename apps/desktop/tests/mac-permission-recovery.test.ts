import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const main = readFileSync(fileURLToPath(new URL("../src/main/main.ts", import.meta.url)), "utf8");
const preload = readFileSync(fileURLToPath(new URL("../src/main/preload.ts", import.meta.url)), "utf8");
const network = readFileSync(fileURLToPath(new URL("../src/renderer/features/network/NetworkReadiness.tsx", import.meta.url)), "utf8");
const darwinNetwork = readFileSync(fileURLToPath(new URL("../../../services/agent/internal/networkdiag/platform_darwin.go", import.meta.url)), "utf8");
const networkMonitor = readFileSync(fileURLToPath(new URL("../../../services/agent/internal/networkdiag/monitor.go", import.meta.url)), "utf8");

describe("macOS Local Network permission recovery", () => {
  it("does not expose an unsupported tccutil reset path", () => {
    expect(main).not.toContain("tccutil");
    expect(main).not.toContain("app:reset-local-network-permission");
    expect(preload).not.toContain("resetLocalNetworkPermission");
    expect(network).not.toContain("Reset access");
    expect(networkMonitor).not.toContain("Reset access");
  });

  it("routes recovery through the operating-system Local Network settings", () => {
    expect(network).toContain('window.relayPrint?.platform === "darwin"');
    expect(network).toContain("Open Local Network settings");
    expect(network).toContain('path: "/v1/system/network/open-settings"');
    expect(darwinNetwork).toContain("Privacy_LocalNetwork");
  });
});
