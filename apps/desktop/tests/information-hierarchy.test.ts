import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const app = readFileSync(fileURLToPath(new URL("../src/renderer/App.tsx", import.meta.url)), "utf8");
const printers = readFileSync(fileURLToPath(new URL("../src/renderer/features/printers/PrintersView.tsx", import.meta.url)), "utf8");
const computers = readFileSync(fileURLToPath(new URL("../src/renderer/features/computers/ComputersView.tsx", import.meta.url)), "utf8");
const devices = readFileSync(fileURLToPath(new URL("../src/renderer/features/access/DevicesView.tsx", import.meta.url)), "utf8");
const settings = readFileSync(fileURLToPath(new URL("../src/renderer/features/settings/SettingsView.tsx", import.meta.url)), "utf8");
const renderer = [app, printers, computers, devices, settings].join("\n");
const styles = readFileSync(fileURLToPath(new URL("../src/renderer/styles.css", import.meta.url)), "utf8");

describe("desktop information hierarchy", () => {
  it("keeps printer origin and installation state in one primary location", () => {
    expect(renderer).not.toContain('className="remote-origin"');
    expect(renderer).not.toContain('className="installed-state"');
    expect(renderer).not.toContain("About this printer");
    expect(renderer).not.toContain("Nothing is waiting to print.");
    expect(printers).toContain("From other computers");
    expect(printers).toContain("Printer details");
  });

  it("prioritizes shared local printers without hiding the setup path", () => {
    expect(printers).toContain("Shared from this computer");
    expect(printers).toContain("Other printers on this computer");
    expect(printers).toContain("shouldShowOtherLocalPrinters(query, sharedLocalPrinterCount, otherLocalExpanded)");
    expect(printers).toContain("aria-expanded={showOtherLocalPrinters}");
    expect(styles).toContain('.collapsible-section-label[aria-expanded="true"]');
  });

  it("separates computer discovery from incoming printer access", () => {
    expect(app).toContain('label: "Printer access"');
    expect(renderer).not.toContain("Connected devices");
    expect(renderer).not.toContain("Who can print");
    expect(devices).toContain('title="Allowed"');
    expect(devices).toContain('title="Blocked"');
    expect(computers).toContain("Reconnection required");
    expect(devices).toContain("Forget and pair again");
  });

  it("keeps healthy network detail in settings and corrects identity feedback", () => {
    expect(computers).toContain('state.network.access !== "available"');
    expect(settings).toContain("Owner name updated");
    expect(renderer).not.toContain("Computer name updated");
    expect(renderer).not.toContain('className="agent-health"');
    expect(styles).not.toContain(".remote-origin");
    expect(styles).not.toContain(".installed-state");
  });

  it("keeps the pairing code visible as persistent sidebar context", () => {
    expect(app).toContain('<PairingCode pin={state.self.pairingPin}');
    expect(app).not.toContain('view === "computers" || view === "devices" ? <PairingCode');
  });

  it("presents one product version and keeps component identity diagnostic", () => {
    expect(app).toContain('className="sidebar-version"');
    expect(app).toContain("RelayPrint v{productVersion}");
    expect(settings).toContain('className="product-version-summary"');
    expect(settings).toContain("Technical details");
    expect(settings).toContain("Background service");
    expect(settings).toContain("Update incomplete");
    expect(settings).not.toContain("<dt>Application</dt>");
    expect(settings).not.toContain("<dt>Agent</dt>");
  });
});
