import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const installerPath = fileURLToPath(new URL("../build/installer.nsh", import.meta.url));
const firewallScriptPath = fileURLToPath(new URL("../build/configure-firewall.ps1", import.meta.url));

describe("Windows firewall installer", () => {
  it("delegates firewall changes to the logged PowerShell implementation", () => {
    const installer = readFileSync(installerPath, "utf8");

    expect(installer).toContain("configure-firewall.ps1");
    expect(installer).toContain('ExpandEnvStrings $R0 "%ProgramData%\\RelayPrint\\logs\\installer.log"');
    expect(installer).toContain("$INSTDIR\\resources\\bin\\relayprint-agent.exe");
    expect(installer).not.toContain("netsh advfirewall");
  });

  it("creates verifiable application rules limited to the local subnet on every Windows profile", () => {
    const script = readFileSync(firewallScriptPath, "utf8");

    expect(script).toContain("New-NetFirewallRule");
    expect(script).toContain("-Profile Any");
    expect(script).toContain("-RemoteAddress LocalSubnet");
    expect(script).toContain("-Program $resolvedProgramPath");
    expect(script).toContain('[string]$rule.Profile, "Any"');
    expect(script).toContain("-PolicyStore ActiveStore");
    expect(script).toContain('Name = "RelayPrint-Agent-TCP"');
    expect(script).toContain('Name = "RelayPrint-Agent-UDP"');
  });
});
